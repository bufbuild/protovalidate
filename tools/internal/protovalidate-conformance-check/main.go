// Copyright 2023-2026 Buf Technologies, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// protovalidate-conformance-check verifies that every annotated conformance
// test case is well formed and agrees with the in-repo CEL oracle: each
// valid case produces zero violations, and each violations case produces
// exactly the declared set.
//
// This catches mistakes in test annotations (missing or duplicate names,
// wrong rule_id, wrong field_path, missing or extra violations) in this
// repo, before they fan out to five downstream conformance runs.
package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/bufbuild/protovalidate/tools/internal/annotated"
	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	// Blank imports register descriptors for every annotated cases package.
	// Mirrors the list in tools/protovalidate-conformance/internal/cases/annotated.go.
	_ "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	_ "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/annotated"
	_ "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/custom_rules"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
	"github.com/bufbuild/protovalidate/tools/internal/validateschema"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// testingProtoRoot is the testing module, relative to tools/, where the
// Makefile runs this tool.
const testingProtoRoot = "../proto/protovalidate-testing"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	schema, err := validateschema.ResolveFromFiles(protoregistry.GlobalFiles)
	if err != nil {
		return fmt.Errorf("schema resolve: %w", err)
	}
	oracleInstance, err := oracle.New(schema)
	if err != nil {
		return fmt.Errorf("oracle init: %w", err)
	}
	declaredCases, loadProblems := annotated.Load()

	problems := make([]string, 0, len(loadProblems))
	for _, problem := range loadProblems {
		problems = append(problems, problem.Error())
	}
	unregistered, err := annotated.UnregisteredFiles(testingProtoRoot)
	if err != nil {
		return err
	}
	for _, path := range unregistered {
		problems = append(problems, fmt.Sprintf(
			"%s declares test cases, but its Go package isn't imported here, so they aren't checked", path))
	}
	suiteNames := map[string]bool{}
	for _, declaredCase := range declaredCases {
		suiteNames[declaredCase.Suite] = true
		problems = append(problems, checkCase(oracleInstance, declaredCase)...)
	}

	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, p)
		}
		return fmt.Errorf("%d problem(s) in annotated test cases", len(problems))
	}
	fmt.Printf("ok: %d annotated case(s) in %d suite(s)\n", len(declaredCases), len(suiteNames))
	return nil
}

// checkCase compares one declared case with the oracle.
func checkCase(oracleInstance *oracle.Oracle, declaredCase *annotated.Case) []string {
	location := declaredCase.Location()
	switch expected := declaredCase.Spec.GetExpected().(type) {
	case *conformancepb.Case_Valid:
		got, err := declaredCase.Violations(oracleInstance)
		if err != nil {
			return []string{fmt.Sprintf("%s: oracle walk: %v", location, err)}
		}
		if len(got) > 0 {
			return []string{fmt.Sprintf("%s: declared valid but oracle fired: %s", location, formatViolations(got))}
		}
	case *conformancepb.Case_Violations:
		got, err := declaredCase.Violations(oracleInstance)
		if err != nil {
			return []string{fmt.Sprintf("%s: oracle walk: %v", location, err)}
		}
		return diffBad(location, expected.Violations.GetViolations(), got)
	case *conformancepb.Case_CompilationError:
		return checkError(oracleInstance, declaredCase, oracle.ErrCompilation)
	case *conformancepb.Case_RuntimeError:
		return checkError(oracleInstance, declaredCase, oracle.ErrRuntime)
	}
	return nil
}

// violationKey is the (rule_id, field_path) tuple lint compares on. The
// walker emits richer Violation structs, but identity is by these two fields.
type violationKey struct {
	RuleID    string
	FieldPath string
}

func keyFor(violation oracle.Violation) violationKey {
	return violationKey{RuleID: violation.RuleID, FieldPath: violation.FieldPath}
}

// diffBad compares the declared violations for one case with the oracle's,
// as lists whose order does not matter. Reports unknown rule_ids (typos),
// missing and extra violations, explicit message, rule_path, or for_key
// values that disagree with the oracle, and alternate messages that are
// empty, repeated, or the derived message.
func diffBad(location string, declared []*conformancepb.ExpectedViolation, got []oracle.Violation) []string {
	matches, unmatched := annotated.MatchViolations(declared, got)
	problems := make([]string, 0, len(declared)+len(unmatched))
	for index, violation := range declared {
		key := violationKey{RuleID: violation.GetRuleId(), FieldPath: violation.GetFieldPath()}
		discovered := matches[index]
		if discovered == nil {
			problems = append(problems, fmt.Sprintf(
				"%s: declared violation %s not produced by oracle (typo, wrong field_path, "+
					"declared more times than produced, or value doesn't actually trip this rule)",
				location, formatKey(key)))
			continue
		}
		if violation.Message != nil && violation.GetMessage() != discovered.Message {
			problems = append(problems, fmt.Sprintf("%s: declared violation %s has message %q, oracle derived %q",
				location, formatKey(key), violation.GetMessage(), discovered.Message))
		}
		problems = append(problems,
			checkAlternateMessages(location, key, violation.GetAlternateMessages(), discovered.Message)...)
		if violation.RulePath != nil && violation.GetRulePath() != discovered.RulePath {
			problems = append(problems, fmt.Sprintf("%s: declared violation %s has rule_path %q, oracle derived %q",
				location, formatKey(key), violation.GetRulePath(), discovered.RulePath))
		}
		if violation.ForKey != nil && violation.GetForKey() != discovered.ForKey {
			problems = append(problems, fmt.Sprintf("%s: declared violation %s has for_key %t, oracle derived %t",
				location, formatKey(key), violation.GetForKey(), discovered.ForKey))
		}
	}
	for _, extra := range unmatched {
		problems = append(problems, fmt.Sprintf(
			"%s: oracle fired %s but case did not declare it",
			location, formatKey(keyFor(extra))))
	}
	return problems
}

// checkAlternateMessages reports alternate messages that add nothing to the
// messages the harness already accepts.
func checkAlternateMessages(location string, key violationKey, alternateMessages []string, derivedMessage string) []string {
	var problems []string
	seen := make(map[string]bool, len(alternateMessages))
	for _, alternateMessage := range alternateMessages {
		switch {
		case alternateMessage == "":
			problems = append(problems, fmt.Sprintf("%s: declared violation %s has an empty alternate message",
				location, formatKey(key)))
		case alternateMessage == derivedMessage:
			problems = append(problems, fmt.Sprintf(
				"%s: declared violation %s has alternate message %q, which is the message the oracle derived",
				location, formatKey(key), alternateMessage))
		case seen[alternateMessage]:
			problems = append(problems, fmt.Sprintf("%s: declared violation %s repeats alternate message %q",
				location, formatKey(key), alternateMessage))
		}
		seen[alternateMessage] = true
	}
	return problems
}

func formatKey(key violationKey) string {
	if key.FieldPath == "" {
		return fmt.Sprintf("rule_id=%q (message-level)", key.RuleID)
	}
	return fmt.Sprintf("rule_id=%q field_path=%q", key.RuleID, key.FieldPath)
}

func formatViolations(violations []oracle.Violation) string {
	parts := make([]string, len(violations))
	for index, violation := range violations {
		parts[index] = formatKey(keyFor(violation))
	}
	return strings.Join(parts, ", ")
}

// checkError reports a case declared to fail with an error of the given kind
// that the oracle does not fail with that kind of error.
func checkError(oracleInstance *oracle.Oracle, declaredCase *annotated.Case, kind error) []string {
	_, err := declaredCase.Violations(oracleInstance)
	switch {
	case err == nil:
		return []string{fmt.Sprintf("%s: declared a %v but the oracle validated the value without error",
			declaredCase.Location(), kind)}
	case !errors.Is(err, kind):
		return []string{fmt.Sprintf("%s: declared a %v but the oracle returned: %v",
			declaredCase.Location(), kind, err)}
	}
	return nil
}

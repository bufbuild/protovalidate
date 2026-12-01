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
	"fmt"
	"os"
	"strings"

	"github.com/bufbuild/protovalidate/tools/internal/annotated"
	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	// Blank imports register descriptors for every annotated cases package.
	// Mirrors the list in tools/protovalidate-conformance/internal/cases/annotated.go.
	_ "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	_ "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/annotated"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
	"github.com/bufbuild/protovalidate/tools/internal/validateschema"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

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
	orcl, err := oracle.New(schema)
	if err != nil {
		return fmt.Errorf("oracle init: %w", err)
	}
	exempt := buildExemptRuleIDs(schema)
	declaredCases, loadProblems := annotated.Load()

	problems := make([]string, 0, len(loadProblems))
	for _, problem := range loadProblems {
		problems = append(problems, problem.Error())
	}
	suiteNames := map[string]bool{}
	for _, declaredCase := range declaredCases {
		suiteNames[declaredCase.Suite] = true
		problems = append(problems, checkCase(orcl, declaredCase, exempt)...)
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

// checkCase compares one declared case with the oracle. Compilation-error and
// runtime-error cases are not checked yet: the oracle can't predict them.
func checkCase(orcl *oracle.Oracle, declaredCase *annotated.Case, exempt map[string]bool) []string {
	location := declaredCase.Location()
	switch expected := declaredCase.Spec.GetExpected().(type) {
	case *conformancepb.Case_Valid:
		got, err := declaredCase.Violations(orcl)
		if err != nil {
			return []string{fmt.Sprintf("%s: oracle walk: %v", location, err)}
		}
		if len(got) > 0 {
			return []string{fmt.Sprintf("%s: declared valid but oracle fired: %s", location, formatViolations(got))}
		}
	case *conformancepb.Case_Violations:
		got, err := declaredCase.Violations(orcl)
		if err != nil {
			return []string{fmt.Sprintf("%s: oracle walk: %v", location, err)}
		}
		declared := expected.Violations.GetViolations()
		if len(declared) == 0 {
			// Empty-declaration mode: the loader takes the oracle output
			// as-is, so the value only has to produce some violations.
			if len(got) == 0 {
				return []string{fmt.Sprintf(
					"%s: no declared violations and oracle fired none (value is not actually bad; either fix the value or declare violations for rules without CEL)",
					location)}
			}
			return nil
		}
		return diffBad(location, declared, got, exempt)
	}
	return nil
}

// violationKey is the (rule_id, field_path) tuple lint compares on. The
// walker emits richer Violation structs, but identity is by these two fields.
type violationKey struct {
	RuleID    string
	FieldPath string
}

func keyFor(v oracle.Violation) violationKey {
	return violationKey{RuleID: v.RuleID, FieldPath: v.FieldPath}
}

// diffBad compares the declared violation set for one case to what the
// oracle produced. Reports unknown rule_ids (typos), missing and extra
// violations, and explicit rule_path or for_key values that disagree with
// the oracle.
func diffBad(location string, declared []*conformancepb.ExpectedViolation, got []oracle.Violation, exempt map[string]bool) []string {
	gotByKey := make(map[violationKey]oracle.Violation, len(got))
	for _, v := range got {
		gotByKey[keyFor(v)] = v
	}
	declaredSet := make(map[violationKey]bool, len(declared))
	problems := make([]string, 0, len(declared)+len(got))
	for _, violation := range declared {
		key := violationKey{RuleID: violation.GetRuleId(), FieldPath: violation.GetFieldPath()}
		declaredSet[key] = true
		discovered, found := gotByKey[key]
		if !found {
			if !exempt[violation.GetRuleId()] {
				problems = append(problems, fmt.Sprintf(
					"%s: declared violation %s not produced by oracle (typo, wrong field_path, or value doesn't actually trip this rule)",
					location, formatKey(key)))
			}
			continue
		}
		if violation.RulePath != nil && violation.GetRulePath() != discovered.RulePath {
			problems = append(problems, fmt.Sprintf("%s: declared violation %s has rule_path %q, oracle derived %q",
				location, formatKey(key), violation.GetRulePath(), discovered.RulePath))
		}
		if violation.ForKey != nil && violation.GetForKey() != discovered.ForKey {
			problems = append(problems, fmt.Sprintf("%s: declared violation %s has for_key %t, oracle derived %t",
				location, formatKey(key), violation.GetForKey(), discovered.ForKey))
		}
	}
	for key := range gotByKey {
		if declaredSet[key] {
			continue
		}
		problems = append(problems, fmt.Sprintf(
			"%s: oracle fired %s but case did not declare it",
			location, formatKey(key)))
	}
	return problems
}

// buildExemptRuleIDs returns the set of conformance rule_ids whose semantics
// aren't expressible in CEL and therefore can never appear in oracle output.
//
// Most entries come from validateschema.NoCEL (rule fields validated by
// runtimes directly), transformed from `buf.validate.<TypeName>Rules.<field>`
// into the conformance `<typeOneofName>.<field>` form. We exclude container
// traversal fields (RepeatedRules.items, MapRules.keys, MapRules.values) —
// they're sub-FieldRules entry points, not user-visible rule_ids.
//
// "required" is added as a literal because it lives directly on FieldRules,
// not inside any *Rules message, so it has no NoCEL entry.
func buildExemptRuleIDs(schema *validateschema.Schema) map[string]bool {
	exempt := map[string]bool{"required": true}
	for _, field := range schema.RuleFields {
		if !field.NoCEL {
			continue
		}
		if field.Desc.Kind() == protoreflect.MessageKind &&
			field.Desc.Message().FullName() == "buf.validate.FieldRules" {
			continue
		}
		ruleID := string(field.Parent.Parent.Name()) + "." + string(field.Desc.Name())
		exempt[ruleID] = true
	}
	return exempt
}

func formatKey(v violationKey) string {
	if v.FieldPath == "" {
		return fmt.Sprintf("rule_id=%q (message-level)", v.RuleID)
	}
	return fmt.Sprintf("rule_id=%q field_path=%q", v.RuleID, v.FieldPath)
}

func formatViolations(vs []oracle.Violation) string {
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = formatKey(keyFor(v))
	}
	return strings.Join(parts, ", ")
}

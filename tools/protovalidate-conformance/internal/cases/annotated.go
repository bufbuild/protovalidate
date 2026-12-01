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

package cases

import (
	"fmt"
	"time"

	"github.com/bufbuild/protovalidate/tools/internal/annotated"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	// Blank imports register the generated descriptors of every annotated
	// cases package with protoregistry.GlobalFiles, so the loader can find
	// them. Add a new line for each new annotated package.
	_ "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	_ "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/annotated"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
	"github.com/bufbuild/protovalidate/tools/internal/validateschema"
	"github.com/bufbuild/protovalidate/tools/protovalidate-conformance/internal/results"
	"github.com/bufbuild/protovalidate/tools/protovalidate-conformance/internal/suites"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoregistry"
)

const (
	// annotatedLoadErrorSuite holds cases that report annotations the loader
	// could not use. The protovalidate-conformance-check lint rejects such
	// annotations, so this suite is normally absent.
	annotatedLoadErrorSuite = "annotated_load_errors"
	// annotatedCaseNamePrefix is added to every annotated case name while
	// cases are migrated, so a migrated case runs beside the hand-written Go
	// case of the same name. Set it to "" once the Go cases are deleted.
	annotatedCaseNamePrefix = "annotated/"
)

// annotatedSuites builds conformance suites from every test case declared
// with the buf.validate.conformance.test_cases option, keyed by each case's
// suite name. Case names get annotatedCaseNamePrefix.
//
// Violation messages are derived from each rule's (predefined).cel
// annotation (or the host's user-defined CEL) by an oracle that evaluates
// the rule against the value, mirroring what runtimes emit. Annotations only
// need to set ExpectedViolation.message for rules without CEL.
func annotatedSuites() suites.Suites {
	out := suites.Suites{}
	declaredCases, problems := annotated.Load()
	for index, problem := range problems {
		addAnnotatedCase(out, annotatedLoadErrorSuite, fmt.Sprintf("load_error/%d", index), errorCase(problem))
	}
	schema, err := validateschema.ResolveFromFiles(protoregistry.GlobalFiles)
	if err != nil {
		addAnnotatedCase(out, annotatedLoadErrorSuite, "schema_resolve", errorCase(fmt.Errorf("schema resolve: %w", err)))
		return out
	}
	oracleInstance, err := oracle.New(schema)
	if err != nil {
		addAnnotatedCase(out, annotatedLoadErrorSuite, "oracle_init", errorCase(fmt.Errorf("oracle init: %w", err)))
		return out
	}
	now := time.Now()
	for _, declaredCase := range declaredCases {
		caseName := annotatedCaseNamePrefix + declaredCase.Spec.GetName()
		addAnnotatedCase(out, declaredCase.Suite, caseName, buildCase(declaredCase, oracleInstance, now))
	}
	return out
}

// mergeSuites adds every annotated case to the hand-written suites. A case
// whose name is already taken in its suite is reported as an error case
// instead, so neither definition silently wins.
func mergeSuites(globalSuites suites.Suites, annotatedSuites suites.Suites) {
	for suiteName, suite := range annotatedSuites {
		existing, ok := globalSuites[suiteName]
		if !ok {
			globalSuites[suiteName] = suite
			continue
		}
		for caseName, testCase := range suite {
			if _, taken := existing[caseName]; taken {
				existing[caseName+" (annotated duplicate)"] = errorCase(fmt.Errorf(
					"case %q in suite %q is declared both in Go and with the test_cases option", caseName, suiteName))
				continue
			}
			existing[caseName] = testCase
		}
	}
}

func addAnnotatedCase(out suites.Suites, suiteName, caseName string, testCase suites.Case) {
	if out[suiteName] == nil {
		out[suiteName] = suites.Suite{}
	}
	out[suiteName][caseName] = testCase
}

// buildCase converts one declared case into a harness case. now is the
// current time used for cases with relative_to_now set.
func buildCase(declaredCase *annotated.Case, oracleInstance *oracle.Oracle, now time.Time) suites.Case {
	value := declaredCase.ValueAt(now)
	switch expected := declaredCase.Spec.GetExpected().(type) {
	case *conformancepb.Case_Valid:
		return suites.Case{Message: value, Expected: results.Success(true)}
	case *conformancepb.Case_CompilationError:
		return suites.Case{Message: value, Expected: results.CompilationError(expected.CompilationError)}
	case *conformancepb.Case_RuntimeError:
		return suites.Case{Message: value, Expected: results.RuntimeError(expected.RuntimeError)}
	case *conformancepb.Case_Violations:
		violations, err := buildViolations(declaredCase, expected.Violations.GetViolations(), oracleInstance)
		if err != nil {
			return errorCase(fmt.Errorf("%s: %w", declaredCase.Location(), err))
		}
		return suites.Case{Message: value, Expected: results.Violations(violations...)}
	default:
		return errorCase(fmt.Errorf("%s: no expected result", declaredCase.Location()))
	}
}

// buildViolations supports two authoring modes:
//
//  1. No declared violations: the oracle's output is the expected set. Use
//     this when every violation the value produces has CEL.
//  2. Declared violations: the declared list is the expected set. The oracle
//     fills in rule_path, message, and for_key for entries it matches, and a
//     declared entry the oracle can't match must carry a literal message (a
//     rule without CEL).
func buildViolations(
	declaredCase *annotated.Case,
	declared []*conformancepb.ExpectedViolation,
	oracleInstance *oracle.Oracle,
) ([]*validate.Violation, error) {
	discoveredViolations, err := declaredCase.Violations(oracleInstance)
	if err != nil {
		return nil, fmt.Errorf("oracle walk: %w", err)
	}
	if len(declared) == 0 {
		violations := make([]*validate.Violation, 0, len(discoveredViolations))
		for _, discovered := range discoveredViolations {
			violations = append(violations, walkerToViolation(discovered))
		}
		return violations, nil
	}
	indexed := indexByKey(discoveredViolations)
	violations := make([]*validate.Violation, 0, len(declared))
	for index, expected := range declared {
		violation, err := expectedToViolation(indexed, expected)
		if err != nil {
			return nil, fmt.Errorf("violations[%d] (rule %q): %w", index, expected.GetRuleId(), err)
		}
		violations = append(violations, violation)
	}
	return violations, nil
}

// violationKey is the (rule_id, field_path) tuple used to match a declared
// ExpectedViolation against the walker's emissions for the same value.
type violationKey struct {
	RuleID    string
	FieldPath string
}

// indexByKey groups oracle walker emissions by (rule_id, field_path). The
// value is a slice so multiple emissions with the same key (e.g. two user
// (field).cel rules sharing an `id`) are preserved — expectedToViolation
// pops one entry per lookup, so duplicates surface as "no walker match" on
// the second use rather than silently collapsing.
func indexByKey(violations []oracle.Violation) map[violationKey][]oracle.Violation {
	out := make(map[violationKey][]oracle.Violation, len(violations))
	for _, v := range violations {
		key := violationKey{RuleID: v.RuleID, FieldPath: v.FieldPath}
		out[key] = append(out[key], v)
	}
	return out
}

// walkerToViolation converts an oracle walker emission into the runtime
// Violation shape, for the case where the contributor declared no
// violations and the walker output is taken as-is.
func walkerToViolation(walked oracle.Violation) *validate.Violation {
	out := &validate.Violation{
		RuleId:  proto.String(walked.RuleID),
		Message: proto.String(walked.Message),
	}
	if walked.FieldPath != "" {
		out.Field = results.FieldPath(walked.FieldPath)
		rulePath := walked.RuleID
		if walked.RulePath != "" {
			rulePath = walked.RulePath
		}
		out.Rule = results.FieldPath(rulePath)
	}
	if walked.ForKey {
		out.ForKey = proto.Bool(true)
	}
	return out
}

// expectedToViolation builds a runtime Violation from a declared
// ExpectedViolation. Explicit rule_path and for_key values win; otherwise
// the walker's output (indexed by violationKey) supplies them, along with
// the message. If a declared violation isn't in the walker's output (a rule
// without CEL), the contributor must supply the message, and a field-level
// violation uses its rule_id as the rule path.
func expectedToViolation(discoveredViolations map[violationKey][]oracle.Violation, expected *conformancepb.ExpectedViolation) (*validate.Violation, error) {
	out := &validate.Violation{
		RuleId: proto.String(expected.GetRuleId()),
	}
	key := violationKey{
		RuleID:    expected.GetRuleId(),
		FieldPath: expected.GetFieldPath(),
	}
	var discoveredViolation oracle.Violation
	foundViolation := false
	if violationsForKey := discoveredViolations[key]; len(violationsForKey) > 0 {
		discoveredViolation = violationsForKey[0]
		discoveredViolations[key] = violationsForKey[1:]
		foundViolation = true
	}

	if path := expected.GetFieldPath(); path != "" {
		out.Field = results.FieldPath(path)
	}
	var rulePath string
	switch {
	case expected.RulePath != nil:
		rulePath = expected.GetRulePath()
	case foundViolation && discoveredViolation.RulePath != "":
		rulePath = discoveredViolation.RulePath
	case expected.GetFieldPath() != "":
		// Message-level rules (custom message CEL, message.oneof, etc.) have
		// no rule path, matching the pattern in cases_message.go.
		rulePath = expected.GetRuleId()
	}
	if rulePath != "" {
		out.Rule = results.FieldPath(rulePath)
	}
	forKey := foundViolation && discoveredViolation.ForKey
	if expected.ForKey != nil {
		forKey = expected.GetForKey()
	}
	if forKey {
		out.ForKey = proto.Bool(true)
	}

	switch {
	case expected.Message != nil:
		out.Message = proto.String(expected.GetMessage())
	case foundViolation:
		out.Message = proto.String(discoveredViolation.Message)
	default:
		return nil, fmt.Errorf(
			"%w (supply ExpectedViolation.message for rules without CEL)",
			oracle.ErrNotDerivable)
	}
	return out, nil
}

// errorCase produces a sentinel case that reports a load-time error at
// suite-execution time. The harness builds an FDS from the case's Message,
// so we use the conformancepb.TestCases descriptor as a placeholder — its
// type isn't a valid host but it's a real, registered message, which keeps
// the FDS builder happy.
func errorCase(err error) suites.Case {
	return suites.Case{
		Message:  &conformancepb.TestCases{},
		Expected: results.UnexpectedError("annotated case load: %s", err.Error()),
	}
}

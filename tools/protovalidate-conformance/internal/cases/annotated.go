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
	_ "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/custom_rules"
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
// Violation messages, rule paths, and for_key are derived by an oracle that
// evaluates the host's rules against the value, mirroring what runtimes
// emit, so annotations don't need to set them.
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
		return suites.Case{Message: value, Expected: results.ViolationsWithAlternates(violations...)}
	default:
		return errorCase(fmt.Errorf("%s: no expected result", declaredCase.Location()))
	}
}

// buildViolations returns the declared violations as the expected set, each
// with its alternate messages. The oracle fills in rule_path, message, and
// for_key for entries it matches, and a declared entry the oracle can't match
// must carry a literal message.
func buildViolations(
	declaredCase *annotated.Case,
	declared []*conformancepb.ExpectedViolation,
	oracleInstance *oracle.Oracle,
) ([]results.ExpectedViolation, error) {
	discoveredViolations, err := declaredCase.Violations(oracleInstance)
	if err != nil {
		return nil, fmt.Errorf("oracle walk: %w", err)
	}
	matches, _ := annotated.MatchViolations(declared, discoveredViolations)
	violations := make([]results.ExpectedViolation, 0, len(declared))
	for index, expected := range declared {
		violation, err := expectedToViolation(expected, matches[index])
		if err != nil {
			return nil, fmt.Errorf("violations[%d] (rule %q): %w", index, expected.GetRuleId(), err)
		}
		violations = append(violations, results.ExpectedViolation{
			Violation:         violation,
			AlternateMessages: expected.GetAlternateMessages(),
		})
	}
	return violations, nil
}

// expectedToViolation builds a runtime Violation from a declared
// ExpectedViolation. Explicit rule_path and for_key values win; otherwise
// discovered, the oracle violation matched to it, supplies them, along with
// the message. Without a match the contributor must supply the message, and
// for a field-level violation the rule path.
func expectedToViolation(
	expected *conformancepb.ExpectedViolation,
	discovered *oracle.Violation,
) (*validate.Violation, error) {
	out := &validate.Violation{
		RuleId: proto.String(expected.GetRuleId()),
	}
	if path := expected.GetFieldPath(); path != "" {
		out.Field = results.FieldPath(path)
	}
	var rulePath string
	switch {
	case expected.RulePath != nil:
		rulePath = expected.GetRulePath()
	case discovered != nil:
		// An empty oracle rule path is meaningful: a oneof's required rule
		// has none.
		rulePath = discovered.RulePath
	case expected.GetFieldPath() != "":
		// The rule_id can't stand in for the rule path, which may carry a
		// prefix such as repeated.items. or be cel[0].
		return nil, fmt.Errorf(
			"%w (the oracle did not produce this violation; set rule_path, or check rule_id and field_path)",
			oracle.ErrNotDerivable)
	}
	if rulePath != "" {
		out.Rule = results.FieldPath(rulePath)
	}
	forKey := discovered != nil && discovered.ForKey
	if expected.ForKey != nil {
		forKey = expected.GetForKey()
	}
	if forKey {
		out.ForKey = proto.Bool(true)
	}

	switch {
	case expected.Message != nil:
		out.Message = proto.String(expected.GetMessage())
	case discovered != nil:
		out.Message = proto.String(discovered.Message)
	default:
		return nil, fmt.Errorf(
			"%w (the oracle did not produce this violation; check rule_id and field_path)",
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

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

package results

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/harness"
	"github.com/bufbuild/protovalidate/tools/protovalidate-conformance/internal/fieldpath"
)

type Result interface {
	fmt.Stringer
	IsSuccessWith(other Result, options *harness.ResultOptions) bool
	ToProto() *harness.TestResult
}

func FromProto(res *harness.TestResult) Result {
	wrapped := wrapResult(res)
	switch res.GetResult().(type) {
	case *harness.TestResult_Success:
		return successResult{wrapper: wrapped}
	case *harness.TestResult_ValidationError:
		SortViolations(res.GetValidationError().GetViolations())
		return violationsResult{wrapper: wrapped}
	case *harness.TestResult_CompilationError:
		return compilationErrorResult{wrapper: wrapped}
	case *harness.TestResult_RuntimeError:
		return runtimeErrorResult{wrapper: wrapped}
	case *harness.TestResult_UnexpectedError:
		return unexpectedErrorResult{wrapper: wrapped}
	default:
		return UnexpectedError("unknown test result type %T",
			res.GetResult())
	}
}

type wrapper struct {
	inner *harness.TestResult
}

func wrapResult(res *harness.TestResult) wrapper {
	return wrapper{inner: res}
}

func (rw wrapper) ToProto() *harness.TestResult {
	return rw.inner
}

type successResult struct {
	wrapper
}

func Success(valid bool) Result {
	return successResult{
		wrapper: wrapResult(
			&harness.TestResult{Result: &harness.TestResult_Success{Success: valid}},
		),
	}
}

func (s successResult) String() string {
	if s.inner.GetSuccess() {
		return "valid"
	}
	return "invalid (no further details provided)"
}

func (s successResult) IsSuccessWith(other Result, _ *harness.ResultOptions) bool {
	switch res := other.(type) {
	case successResult:
		return s.inner.GetSuccess() == res.inner.GetSuccess()
	default:
		return false
	}
}

// ExpectedViolation is a violation a test case expects, with the other
// messages an implementation may report in place of the violation's message.
type ExpectedViolation struct {
	Violation         *validate.Violation
	AlternateMessages []string
}

type violationsResult struct {
	wrapper
	// alternateMessages holds the alternate messages of each violation, in
	// the violations' order. It is nil when no violation has any.
	alternateMessages [][]string
}

func Violations(violations ...*validate.Violation) Result {
	SortViolations(violations)
	return newViolationsResult(violations, nil)
}

// ViolationsWithAlternates is Violations for violations that may also be
// reported with an alternate message.
func ViolationsWithAlternates(expected ...ExpectedViolation) Result {
	sorted := slices.Clone(expected)
	slices.SortStableFunc(sorted, func(a, b ExpectedViolation) int {
		return compareViolations(a.Violation, b.Violation)
	})
	violations := make([]*validate.Violation, len(sorted))
	var alternateMessages [][]string
	for index, expectedViolation := range sorted {
		violations[index] = expectedViolation.Violation
		if len(expectedViolation.AlternateMessages) == 0 {
			continue
		}
		if alternateMessages == nil {
			alternateMessages = make([][]string, len(sorted))
		}
		alternateMessages[index] = slices.Clone(expectedViolation.AlternateMessages)
	}
	return newViolationsResult(violations, alternateMessages)
}

func newViolationsResult(violations []*validate.Violation, alternateMessages [][]string) violationsResult {
	wrapper := wrapResult(&harness.TestResult{
		Result: &harness.TestResult_ValidationError{
			ValidationError: &validate.Violations{Violations: violations},
		},
	})
	return violationsResult{wrapper: wrapper, alternateMessages: alternateMessages}
}

func (v violationsResult) String() string {
	bldr := &strings.Builder{}
	violations := v.inner.GetValidationError().GetViolations()
	if len(violations) == 1 {
		_, _ = fmt.Fprintf(bldr, "validation error (%d violation)", len(violations))
	} else {
		_, _ = fmt.Fprintf(bldr, "validation error (%d violations)", len(violations))
	}
	for i, violation := range violations {
		_, _ = fmt.Fprintf(bldr, "\n%s  %2d. rule_id: ", resultPadding, i+1)
		if violation.RuleId == nil {
			bldr.WriteString("<nil>")
		} else {
			_, _ = fmt.Fprintf(bldr, "%#v", violation.GetRuleId())
		}
		if violation.Message != nil {
			_, _ = fmt.Fprintf(bldr, "\n%s      message: %#v", resultPadding, violation.GetMessage())
		}
		for _, alternateMessage := range v.alternateMessagesAt(i) {
			_, _ = fmt.Fprintf(bldr, "\n%s      alternate message: %#v", resultPadding, alternateMessage)
		}
		//nolint:protogetter
		if violation.Field != nil {
			_, _ = fmt.Fprintf(bldr, "\n%s      field: %#v %s", resultPadding, fieldpath.Marshal(violation.GetField()), violation.GetField())
		}
		if violation.ForKey != nil {
			_, _ = fmt.Fprintf(bldr, "\n%s      for_key: %v", resultPadding, violation.GetForKey())
		}
		//nolint:protogetter
		if violation.Rule != nil {
			_, _ = fmt.Fprintf(bldr, "\n%s      rule: %#v %s", resultPadding, fieldpath.Marshal(violation.GetRule()), violation.GetRule())
		}
	}
	return bldr.String()
}

func (v violationsResult) IsSuccessWith(other Result, options *harness.ResultOptions) bool {
	switch res := other.(type) {
	case successResult:
		return res.IsSuccessWith(v, options)
	case violationsResult:
		got := res.inner.GetValidationError().GetViolations()
		want := v.inner.GetValidationError().GetViolations()
		if len(want) != len(got) {
			return false
		}
		for i := range want {
			matchingField := proto.Equal(want[i].GetField(), got[i].GetField()) &&
				want[i].GetForKey() == got[i].GetForKey()
			matchingRule := proto.Equal(want[i].GetRule(), got[i].GetRule())
			matchingRuleID := want[i].GetRuleId() == got[i].GetRuleId()
			if !matchingField || !matchingRule || !matchingRuleID {
				return false
			}
			if options.GetStrictMessage() && len(want[i].GetMessage()) > 0 &&
				want[i].GetMessage() != got[i].GetMessage() &&
				!slices.Contains(v.alternateMessagesAt(i), got[i].GetMessage()) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (v violationsResult) alternateMessagesAt(index int) []string {
	if index >= len(v.alternateMessages) {
		return nil
	}
	return v.alternateMessages[index]
}

type compilationErrorResult struct {
	wrapper
}

func CompilationError(err string) Result {
	wrapper := wrapResult(&harness.TestResult{
		Result: &harness.TestResult_CompilationError{CompilationError: err},
	})
	return compilationErrorResult{wrapper: wrapper}
}

func (c compilationErrorResult) String() string {
	return "compilation err: " + c.inner.GetCompilationError()
}

func (c compilationErrorResult) IsSuccessWith(other Result, options *harness.ResultOptions) bool {
	switch res := other.(type) {
	case successResult:
		return res.IsSuccessWith(c, options)
	case compilationErrorResult:
		return true
	case runtimeErrorResult:
		return !options.GetStrictError()
	default:
		return false
	}
}

type runtimeErrorResult struct {
	wrapper
}

func RuntimeError(err string) Result {
	wrapper := wrapResult(&harness.TestResult{
		Result: &harness.TestResult_RuntimeError{RuntimeError: err},
	})
	return runtimeErrorResult{wrapper: wrapper}
}

func (r runtimeErrorResult) String() string {
	return "runtime error: " + r.inner.GetRuntimeError()
}

func (r runtimeErrorResult) IsSuccessWith(other Result, options *harness.ResultOptions) bool {
	switch res := other.(type) {
	case successResult:
		return res.IsSuccessWith(r, options)
	case runtimeErrorResult:
		return true
	default:
		return false
	}
}

type unexpectedErrorResult struct {
	wrapper
}

func UnexpectedError(format string, args ...any) Result {
	msg := fmt.Sprintf(format, args...)
	wrapper := wrapResult(&harness.TestResult{
		Result: &harness.TestResult_UnexpectedError{UnexpectedError: msg},
	})
	return unexpectedErrorResult{wrapper: wrapper}
}

func (u unexpectedErrorResult) String() string {
	return "unexpected error: " + u.inner.GetUnexpectedError()
}

func (u unexpectedErrorResult) IsSuccessWith(_ Result, _ *harness.ResultOptions) bool {
	return false
}

// SortViolations sorts violations into a canonical order, so that lists with
// the same violations in any order compare equal element by element.
func SortViolations(violations []*validate.Violation) {
	// Stable, so wanted violations keep the order their alternate messages
	// were recorded in when a case result is sorted again for printing.
	slices.SortStableFunc(violations, compareViolations)
}

// WantedAlternateMessages returns the alternate messages of an expected
// result's violations, as CaseResult.wanted_alternate_messages holds them.
// It returns nil when no violation has any.
func WantedAlternateMessages(result Result) []*harness.AlternateMessages {
	violations, ok := result.(violationsResult)
	if !ok || violations.alternateMessages == nil {
		return nil
	}
	out := make([]*harness.AlternateMessages, len(violations.alternateMessages))
	for index, alternateMessages := range violations.alternateMessages {
		out[index] = &harness.AlternateMessages{Messages: slices.Clone(alternateMessages)}
	}
	return out
}

// wantedResult returns a case result's expected result, with the alternate
// messages of its violations.
func wantedResult(caseResult *harness.CaseResult) Result {
	wanted := FromProto(caseResult.GetWanted())
	violations, ok := wanted.(violationsResult)
	if !ok || len(caseResult.GetWantedAlternateMessages()) == 0 {
		return wanted
	}
	violations.alternateMessages = make([][]string, len(caseResult.GetWantedAlternateMessages()))
	for index, alternateMessages := range caseResult.GetWantedAlternateMessages() {
		violations.alternateMessages[index] = alternateMessages.GetMessages()
	}
	return violations
}

func compareViolations(a, b *validate.Violation) int {
	return cmp.Or(
		cmp.Compare(a.GetRuleId(), b.GetRuleId()),
		cmp.Compare(fieldpath.Marshal(a.GetField()), fieldpath.Marshal(b.GetField())),
		compareBool(a.GetForKey(), b.GetForKey()),
		cmp.Compare(fieldpath.Marshal(a.GetRule()), fieldpath.Marshal(b.GetRule())),
	)
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// FieldPath returns a placeholder field path. It will be expanded automatically
// when processing the results.
func FieldPath(fieldPath string) *validate.FieldPath {
	return &validate.FieldPath{
		Elements: []*validate.FieldPathElement{{FieldName: &fieldPath}},
	}
}

// HydrateFieldPaths expands placeholder field paths in the violations messages.
func HydrateFieldPaths(
	descriptor protoreflect.MessageDescriptor,
	result Result,
) error {
	switch result := result.(type) {
	case violationsResult:
		violations := result.inner.GetValidationError()
		if violations == nil {
			break
		}
		for _, violation := range violations.GetViolations() {
			if path := violation.GetField(); path != nil && len(path.GetElements()) > 0 {
				var err error
				violation.Field, err = fieldpath.Unmarshal(
					descriptor,
					path.GetElements()[0].GetFieldName(),
				)
				if err != nil {
					return fmt.Errorf("hydrating field path: %w", err)
				}
			}
			if path := violation.GetRule(); path != nil && len(path.GetElements()) > 0 {
				var err error
				rules := validate.FieldRules{}
				violation.Rule, err = fieldpath.Unmarshal(
					rules.ProtoReflect().Descriptor(),
					path.GetElements()[0].GetFieldName(),
				)
				if err != nil {
					return fmt.Errorf("hydrating rule path: %w", err)
				}
			}
		}
	}
	return nil
}

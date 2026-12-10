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
	"testing"
	"time"

	"github.com/bufbuild/protovalidate/tools/internal/annotated"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	casespb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/harness"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
	"github.com/bufbuild/protovalidate/tools/protovalidate-conformance/internal/results"
	"github.com/bufbuild/protovalidate/tools/protovalidate-conformance/internal/suites"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestExpectedToViolationRulePathAndForKey(t *testing.T) {
	t.Parallel()
	discovered := []oracle.Violation{
		{RuleID: "int32.gt", FieldPath: "val[0]", RulePath: "repeated.items.int32.gt", Message: "must be greater than 0"},
		{RuleID: "required", FieldPath: "o", Message: "exactly one field is required in oneof"},
	}
	tests := []struct {
		name         string
		expected     *conformancepb.ExpectedViolation
		wantRulePath string // "" means no rule path
		wantForKey   bool
		wantErr      bool
	}{
		{
			name:         "oracle rule path when unset",
			expected:     &conformancepb.ExpectedViolation{RuleId: "int32.gt", FieldPath: proto.String("val[0]")},
			wantRulePath: "repeated.items.int32.gt",
		},
		{
			name: "explicit rule path wins",
			expected: &conformancepb.ExpectedViolation{
				RuleId: "int32.gt", FieldPath: proto.String("val[0]"), RulePath: proto.String("custom.path"),
			},
			wantRulePath: "custom.path",
		},
		{
			name: "empty rule path means none",
			expected: &conformancepb.ExpectedViolation{
				RuleId: "required", FieldPath: proto.String("o"), RulePath: proto.String(""),
				Message: proto.String("exactly one field is required in oneof"),
			},
			wantRulePath: "",
		},
		{
			name:         "no rule path when the oracle reports none",
			expected:     &conformancepb.ExpectedViolation{RuleId: "required", FieldPath: proto.String("o")},
			wantRulePath: "",
		},
		{
			name: "unmatched field-level rule needs an explicit rule path",
			expected: &conformancepb.ExpectedViolation{
				RuleId: "string.min_len", FieldPath: proto.String("val[0]"), Message: proto.String("must be at least 1 characters"),
			},
			wantErr: true,
		},
		{
			name: "unmatched field-level rule with an explicit rule path",
			expected: &conformancepb.ExpectedViolation{
				RuleId: "string.min_len", FieldPath: proto.String("val[0]"), Message: proto.String("must be at least 1 characters"),
				RulePath: proto.String("repeated.items.string.min_len"),
			},
			wantRulePath: "repeated.items.string.min_len",
		},
		{
			name: "explicit for_key",
			expected: &conformancepb.ExpectedViolation{
				RuleId: "enum.defined_only", FieldPath: proto.String("val[1]"), ForKey: proto.Bool(true),
				RulePath: proto.String("map.keys.enum.defined_only"),
				Message:  proto.String("value must be one of the defined enum values"),
			},
			wantRulePath: "map.keys.enum.defined_only",
			wantForKey:   true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			matches, _ := annotated.MatchViolations([]*conformancepb.ExpectedViolation{tc.expected}, discovered)
			violation, err := expectedToViolation(tc.expected, matches[0])
			if tc.wantErr {
				require.ErrorIs(t, err, oracle.ErrNotDerivable)
				return
			}
			require.NoError(t, err)
			if tc.wantRulePath == "" {
				require.Nil(t, violation.GetRule())
			} else {
				require.Equal(t, tc.wantRulePath, violation.GetRule().GetElements()[0].GetFieldName())
			}
			require.Equal(t, tc.wantForKey, violation.GetForKey())
		})
	}
}

func TestMergeSuitesReportsDuplicateNames(t *testing.T) {
	t.Parallel()
	goCase := suites.Case{Message: &conformancepb.TestCases{}, Expected: results.Success(true)}
	annotatedCase := suites.Case{Message: &conformancepb.Case{}, Expected: results.Success(true)}
	globalSuites := suites.Suites{"standard_rules/string": suites.Suite{"const/valid": goCase}}

	mergeSuites(globalSuites, suites.Suites{
		"standard_rules/string": suites.Suite{"const/valid": annotatedCase, "const/new": annotatedCase},
		"new_suite":             suites.Suite{"case": annotatedCase},
	})

	stringSuite := globalSuites["standard_rules/string"]
	require.Same(t, goCase.Message, stringSuite["const/valid"].Message, "the Go case is kept")
	require.Contains(t, stringSuite, "const/valid (annotated duplicate)")
	require.Contains(t, stringSuite, "const/new")
	require.Contains(t, globalSuites, "new_suite")
}

func TestGlobalSuitesRunsRelativeToNowCasesBesideGoCases(t *testing.T) {
	t.Parallel()
	before := time.Now()
	timestampCases := GlobalSuites()["standard_rules/well_known_types/timestamp"]
	require.NotNil(t, timestampCases)
	names := []string{"within/valid", "within/invalid/above", "lt_now/within/valid", "lt_now/within/invalid/lt"}
	for _, name := range names {
		require.Contains(t, timestampCases, name, "the Go case must still run")
		require.Contains(t, timestampCases, annotatedCaseNamePrefix+name)
	}

	above := timestampCases[annotatedCaseNamePrefix+"within/invalid/above"]
	value, ok := above.Message.(*casespb.TimestampWithin)
	require.True(t, ok)
	require.WithinDuration(t, before.Add(2*time.Hour), value.GetVal().AsTime(), time.Minute)
	violations := above.Expected.ToProto().GetValidationError().GetViolations()
	require.Len(t, violations, 1)
	require.NotEmpty(t, violations[0].GetMessage())
	violations[0].Message = nil
	want := &validate.Violation{
		Field:  results.FieldPath("val"),
		Rule:   results.FieldPath("timestamp.within"),
		RuleId: proto.String("timestamp.within"),
	}
	require.True(t, proto.Equal(want, violations[0]), "got %v", violations[0])
}

func TestGlobalSuitesCarriesAlternateMessages(t *testing.T) {
	t.Parallel()
	annotatedCases := GlobalSuites()["annotated"]
	require.NotNil(t, annotatedCases)
	floatBounds, ok := annotatedCases[annotatedCaseNamePrefix+"FloatBounds/bad/0"]
	require.True(t, ok)
	violations := floatBounds.Expected.ToProto().GetValidationError().GetViolations()
	require.Len(t, violations, 2)
	require.Equal(t, "float.in", violations[1].GetRuleId())
	derivedMessage := violations[1].GetMessage()
	require.Contains(t, derivedMessage, "2147483648", "the derived message stays preferred")
	got := func(floatMessage string) results.Result {
		gotViolations := []*validate.Violation{proto.CloneOf(violations[0]), proto.CloneOf(violations[1])}
		gotViolations[1].Message = proto.String(floatMessage)
		return results.FromProto(&harness.TestResult{Result: &harness.TestResult_ValidationError{
			ValidationError: &validate.Violations{Violations: gotViolations},
		}})
	}
	strict := &harness.ResultOptions{StrictMessage: true}
	alternateMessage := "must be in list [5, NaN, Infinity, -Infinity, 10, 0.1, 0.5, 1.1, 2.14748e+09]"
	require.True(t, floatBounds.Expected.IsSuccessWith(got(derivedMessage), strict), "the derived message")
	require.True(t, floatBounds.Expected.IsSuccessWith(got(alternateMessage), strict), "the declared alternate")
	require.False(t, floatBounds.Expected.IsSuccessWith(got("must be in list [5]"), strict), "an undeclared message")
}

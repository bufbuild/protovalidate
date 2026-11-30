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

package annotated

import (
	"testing"

	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	annotatedpb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/annotated"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

func TestLoadShippedCases(t *testing.T) {
	t.Parallel()
	cases, problems := Load()
	require.Empty(t, problems)
	require.NotEmpty(t, cases)
	for _, loadedCase := range cases {
		require.Equal(t, "annotated", loadedCase.Suite, loadedCase.Location())
	}
}

func TestLoadHostSuite(t *testing.T) {
	t.Parallel()
	host := (&annotatedpb.StringConst{}).ProtoReflect().Descriptor()
	validCase := &conformancepb.Case{
		Name:     "const/valid",
		Value:    newAny(t, &annotatedpb.StringConst{Val: "foo"}),
		Expected: &conformancepb.Case_Valid{Valid: true},
	}

	cases, problems := loadHost(host, &conformancepb.TestCases{Cases: []*conformancepb.Case{validCase}}, "file/suite", map[string]bool{})
	require.Empty(t, problems)
	require.Len(t, cases, 1)
	require.Equal(t, "file/suite", cases[0].Suite)

	cases, problems = loadHost(host, &conformancepb.TestCases{Suite: "message/suite", Cases: []*conformancepb.Case{validCase}}, "file/suite", map[string]bool{})
	require.Empty(t, problems)
	require.Len(t, cases, 1)
	require.Equal(t, "message/suite", cases[0].Suite)

	_, problems = loadHost(host, &conformancepb.TestCases{Cases: []*conformancepb.Case{validCase}}, "", map[string]bool{})
	require.Len(t, problems, 1)
	require.ErrorContains(t, problems[0], "no suite")
}

func TestLoadHostRejectsInvalidCases(t *testing.T) {
	t.Parallel()
	host := (&annotatedpb.StringConst{}).ProtoReflect().Descriptor()
	goodValue := newAny(t, &annotatedpb.StringConst{Val: "foo"})
	tests := []struct {
		name    string
		spec    *conformancepb.Case
		wantErr string
	}{
		{
			name:    "empty name",
			spec:    &conformancepb.Case{Value: goodValue, Expected: &conformancepb.Case_Valid{Valid: true}},
			wantErr: "name must not be empty",
		},
		{
			name:    "no expected result",
			spec:    &conformancepb.Case{Name: "case", Value: goodValue},
			wantErr: "one of valid, violations, compilation_error, or runtime_error must be set",
		},
		{
			name:    "valid set to false",
			spec:    &conformancepb.Case{Name: "case", Value: goodValue, Expected: &conformancepb.Case_Valid{}},
			wantErr: "valid must be true",
		},
		{
			name: "violation without a rule_id",
			spec: &conformancepb.Case{
				Name:  "case",
				Value: goodValue,
				Expected: &conformancepb.Case_Violations{Violations: &conformancepb.ExpectedViolations{
					Violations: []*conformancepb.ExpectedViolation{{FieldPath: proto.String("val")}},
				}},
			},
			wantErr: "violations[0]: rule_id must not be empty",
		},
		{
			name:    "no value",
			spec:    &conformancepb.Case{Name: "case", Expected: &conformancepb.Case_Valid{Valid: true}},
			wantErr: "value must be set",
		},
		{
			name: "value of another message type",
			spec: &conformancepb.Case{
				Name:     "case",
				Value:    newAny(t, &annotatedpb.StringNone{}),
				Expected: &conformancepb.Case_Valid{Valid: true},
			},
			wantErr: "does not match the host message",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			testCases := &conformancepb.TestCases{Cases: []*conformancepb.Case{tc.spec}}
			cases, problems := loadHost(host, testCases, "suite", map[string]bool{})
			require.Empty(t, cases)
			require.Len(t, problems, 1)
			require.ErrorContains(t, problems[0], tc.wantErr)
		})
	}
}

func TestLoadHostRejectsDuplicateNames(t *testing.T) {
	t.Parallel()
	host := (&annotatedpb.StringConst{}).ProtoReflect().Descriptor()
	newCase := func() *conformancepb.Case {
		return &conformancepb.Case{
			Name:     "const/valid",
			Value:    newAny(t, &annotatedpb.StringConst{Val: "foo"}),
			Expected: &conformancepb.Case_Valid{Valid: true},
		}
	}
	seen := map[string]bool{}

	cases, problems := loadHost(host, &conformancepb.TestCases{Cases: []*conformancepb.Case{newCase(), newCase()}}, "suite", seen)
	require.Len(t, cases, 1)
	require.Len(t, problems, 1)
	require.ErrorContains(t, problems[0], `duplicate case name in suite "suite"`)

	// The same name in the same suite is caught across hosts too.
	_, problems = loadHost(host, &conformancepb.TestCases{Cases: []*conformancepb.Case{newCase()}}, "suite", seen)
	require.Len(t, problems, 1)

	// The same name in another suite is fine.
	cases, problems = loadHost(host, &conformancepb.TestCases{Cases: []*conformancepb.Case{newCase()}}, "other", seen)
	require.Empty(t, problems)
	require.Len(t, cases, 1)
}

func newAny(t *testing.T, msg proto.Message) *anypb.Any {
	t.Helper()
	anyValue, err := anypb.New(msg)
	require.NoError(t, err)
	return anyValue
}

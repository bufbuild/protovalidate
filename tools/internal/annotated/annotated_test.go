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
	"os"
	"path/filepath"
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
		require.NotEmpty(t, loadedCase.Suite, loadedCase.Location())
	}
}

func TestLoadHostSuite(t *testing.T) {
	t.Parallel()
	host := (&annotatedpb.StringConst{}).ProtoReflect().Descriptor()
	validCase := &conformancepb.Case{
		Name:     "const/valid",
		Input:    anyInput(t, &annotatedpb.StringConst{Val: "foo"}),
		Expected: &conformancepb.Case_Valid{Valid: true},
	}

	cases, problems := loadHost(
		host, &conformancepb.TestCases{Cases: []*conformancepb.Case{validCase}}, "file/suite", map[string]bool{},
	)
	require.Empty(t, problems)
	require.Len(t, cases, 1)
	require.Equal(t, "file/suite", cases[0].Suite)

	cases, problems = loadHost(
		host,
		&conformancepb.TestCases{Suite: "message/suite", Cases: []*conformancepb.Case{validCase}},
		"file/suite",
		map[string]bool{},
	)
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
	goodValue := anyInput(t, &annotatedpb.StringConst{Val: "foo"})
	tests := []struct {
		name    string
		spec    *conformancepb.Case
		wantErr string
	}{
		{
			name:    "empty name",
			spec:    &conformancepb.Case{Input: goodValue, Expected: &conformancepb.Case_Valid{Valid: true}},
			wantErr: "name must not be empty",
		},
		{
			name:    "no expected result",
			spec:    &conformancepb.Case{Name: "case", Input: goodValue},
			wantErr: "one of valid, violations, compilation_error, or runtime_error must be set",
		},
		{
			name:    "valid set to false",
			spec:    &conformancepb.Case{Name: "case", Input: goodValue, Expected: &conformancepb.Case_Valid{}},
			wantErr: "valid must be true",
		},
		{
			name: "no violations declared",
			spec: &conformancepb.Case{
				Name:     "case",
				Input:    goodValue,
				Expected: &conformancepb.Case_Violations{Violations: &conformancepb.ExpectedViolations{}},
			},
			wantErr: "violations must list at least one violation",
		},
		{
			name: "violation without a rule_id",
			spec: &conformancepb.Case{
				Name:  "case",
				Input: goodValue,
				Expected: &conformancepb.Case_Violations{Violations: &conformancepb.ExpectedViolations{
					Violations: []*conformancepb.ExpectedViolation{{FieldPath: proto.String("val")}},
				}},
			},
			wantErr: "violations[0]: rule_id must not be empty",
		},
		{
			name:    "no value",
			spec:    &conformancepb.Case{Name: "case", Expected: &conformancepb.Case_Valid{Valid: true}},
			wantErr: "one of text or value must be set",
		},
		{
			name: "value of another message type",
			spec: &conformancepb.Case{
				Name:     "case",
				Input:    anyInput(t, &annotatedpb.StringNone{}),
				Expected: &conformancepb.Case_Valid{Valid: true},
			},
			wantErr: "does not match the host message",
		},
		{
			name: "text that does not parse as the host message",
			spec: &conformancepb.Case{
				Name:     "case",
				Input:    &conformancepb.Case_Text{Text: `nope: "foo"`},
				Expected: &conformancepb.Case_Valid{Valid: true},
			},
			wantErr: "parse text",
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

func TestLoadHostParsesText(t *testing.T) {
	t.Parallel()
	host := (&annotatedpb.StringConst{}).ProtoReflect().Descriptor()
	tests := []struct {
		name string
		text string
		want proto.Message
	}{
		{name: "fields", text: `val: "foo"`, want: &annotatedpb.StringConst{Val: "foo"}},
		{name: "empty message", text: "", want: &annotatedpb.StringConst{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := &conformancepb.Case{
				Name:     "case",
				Input:    &conformancepb.Case_Text{Text: tc.text},
				Expected: &conformancepb.Case_Valid{Valid: true},
			}
			testCases := &conformancepb.TestCases{Cases: []*conformancepb.Case{spec}}
			cases, problems := loadHost(host, testCases, "suite", map[string]bool{})
			require.Empty(t, problems)
			require.Len(t, cases, 1)
			require.IsType(t, tc.want, cases[0].Value)
			require.True(t, proto.Equal(tc.want, cases[0].Value))
		})
	}
}

func TestLoadHostRejectsDuplicateNames(t *testing.T) {
	t.Parallel()
	host := (&annotatedpb.StringConst{}).ProtoReflect().Descriptor()
	newCase := func() *conformancepb.Case {
		return &conformancepb.Case{
			Name:     "const/valid",
			Input:    anyInput(t, &annotatedpb.StringConst{Val: "foo"}),
			Expected: &conformancepb.Case_Valid{Valid: true},
		}
	}
	seen := map[string]bool{}

	cases, problems := loadHost(
		host, &conformancepb.TestCases{Cases: []*conformancepb.Case{newCase(), newCase()}}, "suite", seen,
	)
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

func anyInput(t *testing.T, msg proto.Message) *conformancepb.Case_Value {
	t.Helper()
	anyValue, err := anypb.New(msg)
	require.NoError(t, err)
	return &conformancepb.Case_Value{Value: anyValue}
}

func TestUnregisteredFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		fullPath := filepath.Join(root, filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(fullPath), 0o755))
		require.NoError(t, os.WriteFile(fullPath, []byte(content), 0o600))
	}
	declaration := "option (buf.validate.conformance.test_cases) = {};"
	// Registered, because this test imports the annotated cases package.
	write("buf/validate/conformance/cases/annotated/strings.proto", declaration)
	write("unlinked/declares_cases.proto", declaration)
	write("unlinked/no_cases.proto", "message NoCases {}")
	write("unlinked/not_proto.txt", declaration)

	unregistered, err := UnregisteredFiles(root)
	require.NoError(t, err)
	require.Equal(t, []string{"unlinked/declares_cases.proto"}, unregistered)
}

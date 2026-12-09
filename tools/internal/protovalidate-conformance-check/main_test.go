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

package main

import (
	"strings"
	"testing"

	"github.com/bufbuild/protovalidate/tools/internal/annotated"
	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/custom_rules"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
	"github.com/bufbuild/protovalidate/tools/internal/validateschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// TestCheckAllAnnotatedCases drives the full path — loading, Any unmarshal,
// oracle walker, diffBad — against every annotated case registered in the
// global file registry. It is the integration counterpart to
// TestDiffBadDetectsTypoAndMissing, which only tests diffBad in isolation
// against synthetic violation slices.
//
// All cases shipped in proto/protovalidate-testing/buf/validate/conformance/
// cases/annotated/ are expected to be self-consistent, so a passing run
// means: every case is well formed; every valid case produces zero
// violations; every violations case produces exactly the listed violations.
// A failure here indicates either a regression in the oracle/check pipeline
// or drift between an annotated host's rules and its declared cases.
func TestCheckAllAnnotatedCases(t *testing.T) {
	t.Parallel()
	schema, err := validateschema.ResolveFromFiles(protoregistry.GlobalFiles)
	if err != nil {
		t.Fatalf("schema resolve: %v", err)
	}
	oracleInstance, err := oracle.New(schema)
	if err != nil {
		t.Fatalf("oracle init: %v", err)
	}

	declaredCases, loadProblems := annotated.Load()
	for _, problem := range loadProblems {
		t.Errorf("load: %v", problem)
	}
	if len(declaredCases) == 0 {
		t.Fatal("expected at least one annotated case to be registered; " +
			"blank-import of generated annotated package may be missing")
	}
	for _, declaredCase := range declaredCases {
		problems := checkCase(oracleInstance, declaredCase)
		if len(problems) > 0 {
			t.Errorf("%s reported %d problem(s):\n  %s",
				declaredCase.Location(), len(problems), strings.Join(problems, "\n  "))
		}
	}
}

func TestDiffBadDetectsTypoAndMissing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		declared []*conformancepb.ExpectedViolation
		got      []oracle.Violation
		wantSubs []string // every substring must appear among the reported problems
	}{
		{
			name: "matching declared and oracle: no problems",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: ("string.email"), FieldPath: proto.String("val")},
			},
			got: []oracle.Violation{
				{RuleID: "string.email", FieldPath: "val"},
			},
			wantSubs: nil,
		},
		{
			name: "typo in rule_id reported",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: ("string.emial"), FieldPath: proto.String("val")},
			},
			got: []oracle.Violation{
				{RuleID: "string.email", FieldPath: "val"},
			},
			wantSubs: []string{
				`declared violation rule_id="string.emial"`,
				`oracle fired rule_id="string.email"`,
			},
		},
		{
			name: "missing declared violation reported",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: ("string.email"), FieldPath: proto.String("val")},
			},
			got: []oracle.Violation{
				{RuleID: "string.email", FieldPath: "val"},
				{RuleID: "string.max_len", FieldPath: "val"},
			},
			wantSubs: []string{
				`oracle fired rule_id="string.max_len"`,
			},
		},
		{
			name: "extra declared violation reported",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: ("string.email"), FieldPath: proto.String("val")},
				{RuleId: ("string.max_len"), FieldPath: proto.String("val")},
			},
			got: []oracle.Violation{
				{RuleID: "string.email", FieldPath: "val"},
			},
			wantSubs: []string{
				`declared violation rule_id="string.max_len"`,
			},
		},
		{
			name: "rule without CEL must match the oracle",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: ("required"), FieldPath: proto.String("token")},
			},
			got: nil,
			wantSubs: []string{
				`declared violation rule_id="required" field_path="token" not produced by oracle`,
			},
		},
		{
			name: "wrong field_path treated as missing+extra",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: ("string.email"), FieldPath: proto.String("vall")},
			},
			got: []oracle.Violation{
				{RuleID: "string.email", FieldPath: "val"},
			},
			wantSubs: []string{
				`field_path="vall"`,
				`field_path="val"`,
			},
		},
		{
			name: "matching explicit rule_path and for_key: no problems",
			declared: []*conformancepb.ExpectedViolation{
				{
					RuleId:    "string.min_len",
					FieldPath: proto.String(`stock[""]`),
					RulePath:  proto.String("map.keys.string.min_len"),
					ForKey:    proto.Bool(true),
				},
			},
			got: []oracle.Violation{
				{RuleID: "string.min_len", FieldPath: `stock[""]`, RulePath: "map.keys.string.min_len", ForKey: true},
			},
			wantSubs: nil,
		},
		{
			name: "rule_path that disagrees with the oracle reported",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: "int32.gt", FieldPath: proto.String("val[0]"), RulePath: proto.String("int32.gt")},
			},
			got: []oracle.Violation{
				{RuleID: "int32.gt", FieldPath: "val[0]", RulePath: "repeated.items.int32.gt"},
			},
			wantSubs: []string{
				`has rule_path "int32.gt", oracle derived "repeated.items.int32.gt"`,
			},
		},
		{
			name: "message that disagrees with the oracle reported",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: "required", FieldPath: proto.String("val"), Message: proto.String("must be set")},
			},
			got: []oracle.Violation{
				{RuleID: "required", FieldPath: "val", RulePath: "required", Message: "value is required"},
			},
			wantSubs: []string{
				`has message "must be set", oracle derived "value is required"`,
			},
		},
		{
			name: "alternate messages that differ from the derived message: no problems",
			declared: []*conformancepb.ExpectedViolation{
				{
					RuleId:            "float.const",
					FieldPath:         proto.String("val"),
					AlternateMessages: []string{"must equal 1.23", "must equal 1.230000"},
				},
			},
			got: []oracle.Violation{
				{RuleID: "float.const", FieldPath: "val", Message: "must equal 1.2300000190734863"},
			},
			wantSubs: nil,
		},
		{
			name: "alternate messages that are empty, repeated, or the derived message reported",
			declared: []*conformancepb.ExpectedViolation{
				{
					RuleId:    "float.const",
					FieldPath: proto.String("val"),
					AlternateMessages: []string{
						"", "must equal 1.2300000190734863", "must equal 1.23", "must equal 1.23",
					},
				},
			},
			got: []oracle.Violation{
				{RuleID: "float.const", FieldPath: "val", Message: "must equal 1.2300000190734863"},
			},
			wantSubs: []string{
				`has an empty alternate message`,
				`has alternate message "must equal 1.2300000190734863", which is the message the oracle derived`,
				`repeats alternate message "must equal 1.23"`,
			},
		},
		{
			name: "violation the oracle produces twice but declared once reported as extra",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: "string.min_len", FieldPath: proto.String(`stock[""]`), ForKey: proto.Bool(true)},
			},
			got: []oracle.Violation{
				{RuleID: "string.min_len", FieldPath: `stock[""]`, RulePath: "map.keys.string.min_len", ForKey: true},
				{RuleID: "string.min_len", FieldPath: `stock[""]`, RulePath: "map.values.string.min_len"},
			},
			wantSubs: []string{
				`oracle fired rule_id="string.min_len" field_path="stock[\"\"]" but case did not declare it`,
			},
		},
		{
			name: "violation declared twice but produced once reported as missing",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: "string.email", FieldPath: proto.String("val")},
				{RuleId: "string.email", FieldPath: proto.String("val")},
			},
			got: []oracle.Violation{
				{RuleID: "string.email", FieldPath: "val"},
			},
			wantSubs: []string{
				`declared violation rule_id="string.email" field_path="val" not produced by oracle`,
			},
		},
		{
			name: "map key and value failing the same rule match in any order",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: "string.min_len", FieldPath: proto.String(`stock[""]`)},
				{RuleId: "string.min_len", FieldPath: proto.String(`stock[""]`), ForKey: proto.Bool(true)},
			},
			got: []oracle.Violation{
				{RuleID: "string.min_len", FieldPath: `stock[""]`, RulePath: "map.keys.string.min_len", ForKey: true},
				{RuleID: "string.min_len", FieldPath: `stock[""]`, RulePath: "map.values.string.min_len"},
			},
			wantSubs: nil,
		},
		{
			name: "for_key that disagrees with the oracle reported",
			declared: []*conformancepb.ExpectedViolation{
				{RuleId: "int32.gte", FieldPath: proto.String(`stock["x"]`), ForKey: proto.Bool(true)},
			},
			got: []oracle.Violation{
				{RuleID: "int32.gte", FieldPath: `stock["x"]`, RulePath: "map.values.int32.gte"},
			},
			wantSubs: []string{
				`has for_key true, oracle derived false`,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			problems := diffBad("Host cases[0]", tc.declared, tc.got)
			joined := strings.Join(problems, "\n")
			if len(tc.wantSubs) == 0 {
				if len(problems) != 0 {
					t.Fatalf("expected no problems, got:\n%s", joined)
				}
				return
			}
			for _, sub := range tc.wantSubs {
				if !strings.Contains(joined, sub) {
					t.Errorf("expected problem containing %q in:\n%s", sub, joined)
				}
			}
		})
	}
}

func TestCheckCaseErrors(t *testing.T) {
	t.Parallel()
	schema, err := validateschema.ResolveFromFiles(protoregistry.GlobalFiles)
	require.NoError(t, err)
	oracleInstance, err := oracle.New(schema)
	require.NoError(t, err)
	compilationError := &conformancepb.Case{Expected: &conformancepb.Case_CompilationError{CompilationError: "wrong type"}}
	runtimeError := &conformancepb.Case{Expected: &conformancepb.Case_RuntimeError{RuntimeError: "dyn type"}}
	tests := []struct {
		name         string
		spec         *conformancepb.Case
		value        proto.Message
		wantProblems bool
	}{
		{name: "compilation error the oracle reports", spec: compilationError, value: &cases.AnyWrongTypeMessage{}},
		{name: "compilation error on a valid value", spec: compilationError, value: &cases.StringNone{}, wantProblems: true},
		{name: "runtime error the oracle reports", spec: runtimeError, value: &custom_rules.DynRuntimeError{A: 123}},
		{
			name:         "runtime error the oracle reports as compilation",
			spec:         runtimeError,
			value:        &cases.AnyWrongTypeMessage{},
			wantProblems: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			declaredCase := &annotated.Case{Host: tc.value.ProtoReflect().Descriptor(), Spec: tc.spec, Value: tc.value}
			problems := checkCase(oracleInstance, declaredCase)
			assert.Equal(t, tc.wantProblems, len(problems) > 0, "problems: %v", problems)
		})
	}
}

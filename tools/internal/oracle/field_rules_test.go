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

package oracle

import (
	"testing"

	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/custom_rules"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestViolationsRecursesIntoSubmessages(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	require.NoError(t, err)
	tests := []struct {
		name string
		host proto.Message
		want []Violation
	}{
		{
			name: "set message field",
			host: &cases.Message{Val: &cases.TestMsg{}},
			want: []Violation{{RuleID: "string.const", FieldPath: "val.const", RulePath: "string.const"}},
		},
		{
			name: "nested message field",
			host: &cases.Message{Val: &cases.TestMsg{Const: "foo", Nested: &cases.TestMsg{}}},
			want: []Violation{{RuleID: "string.const", FieldPath: "val.nested.const", RulePath: "string.const"}},
		},
		{
			name: "unset message field",
			host: &cases.Message{},
		},
		{
			name: "list items without items rules",
			host: &cases.RepeatedEmbedNone{Val: []*cases.Embed{{Val: 1}, {Val: -1}}},
			want: []Violation{{RuleID: "int64.gt", FieldPath: "val[1].val", RulePath: "int64.gt"}},
		},
		{
			name: "IGNORE_ALWAYS on items skips item submessages",
			host: &cases.RepeatedEmbedSkip{Val: []*cases.Embed{{Val: -1}}},
		},
		{
			name: "map values",
			host: &cases.MapRecursive{Val: map[uint32]*cases.MapRecursive_Msg{1: {}}},
			want: []Violation{{RuleID: "string.min_len", FieldPath: "val[1].val", RulePath: "string.min_len"}},
		},
		{
			name: "delimited group",
			host: &cases.GroupDelimited{Value: &cases.GroupDelimited_Value{X: proto.Bool(false)}},
			want: []Violation{{RuleID: "bool.const", FieldPath: "value.x", RulePath: "bool.const"}},
		},
		{
			name: "set oneof member",
			host: &cases.Oneof{O: &cases.Oneof_Z{Z: &cases.TestOneofMsg{}}},
			want: []Violation{{RuleID: "bool.const", FieldPath: "z.val", RulePath: "bool.const"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := o.Violations(tc.host)
			require.NoError(t, err)
			assert.Equal(t, tc.want, withoutMessages(got))
		})
	}
}

func TestViolationsPredefinedExtensionRules(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	require.NoError(t, err)
	tests := []struct {
		name string
		host proto.Message
		want []Violation
	}{
		{
			name: "scalar field",
			host: &cases.PredefinedFloatRuleProto2{Val: proto.Float32(-2)},
			want: []Violation{{
				RuleID:    "float.abs_range.proto2",
				FieldPath: "val",
				RulePath:  "float.[buf.validate.conformance.cases.float_abs_range_proto2]",
				Message:   "float value is out of range",
			}},
		},
		{
			name: "scalar field passes",
			host: &cases.PredefinedFloatRuleProto2{Val: proto.Float32(1)},
		},
		{
			name: "wrapped list item",
			host: &cases.PredefinedRepeatedWrappedFloatRuleProto2{Val: []*wrapperspb.FloatValue{wrapperspb.Float(1), wrapperspb.Float(-2)}},
			want: []Violation{{
				RuleID:    "float.abs_range.proto2",
				FieldPath: "val[1]",
				RulePath:  "repeated.items.float.[buf.validate.conformance.cases.float_abs_range_proto2]",
				Message:   "float value is out of range",
			}},
		},
		{
			name: "map field",
			host: &cases.PredefinedMapRuleProto3{Val: map[uint64]uint64{1: 1}},
			want: []Violation{{
				RuleID:    "map.at_least_five.edition_2023",
				FieldPath: "val",
				RulePath:  "map.[buf.validate.conformance.cases.map_at_least_five_edition_2023]",
				Message:   "map must have at least five pairs",
			}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := o.Violations(tc.host)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestViolationsRulesWithoutCEL(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	require.NoError(t, err)
	durationAny, err := anypb.New(durationpb.New(0))
	require.NoError(t, err)
	timestampAny, err := anypb.New(timestamppb.New(timestamppb.Now().AsTime()))
	require.NoError(t, err)
	tests := []struct {
		name string
		host proto.Message
		want []Violation
	}{
		{
			name: "required field",
			host: &cases.RequiredProto3Message{},
			want: []Violation{{RuleID: "required", FieldPath: "val", RulePath: "required", Message: "value is required"}},
		},
		{
			name: "required oneof",
			host: &cases.OneofRequired{},
			want: []Violation{{RuleID: "required", FieldPath: "o", Message: "exactly one field is required in oneof"}},
		},
		{
			name: "message oneof with no field set",
			host: &cases.MessageOneofSingleFieldRequired{BoolField: true},
			want: []Violation{{RuleID: "message.oneof", Message: "one of str_field must be set"}},
		},
		{
			name: "message oneof with two fields set",
			host: &cases.MessageOneofMultipleFields{StrField: "a", BoolField: true},
			want: []Violation{{RuleID: "message.oneof", Message: "only one of str_field, bool_field can be set"}},
		},
		{
			name: "enum.defined_only",
			host: &cases.EnumDefined{Val: 2147483647},
			want: []Violation{{
				RuleID:    "enum.defined_only",
				FieldPath: "val",
				RulePath:  "enum.defined_only",
				Message:   "value must be one of the defined enum values",
			}},
		},
		{
			name: "enum.defined_only passes",
			host: &cases.EnumDefined{Val: cases.TestEnum_TEST_ENUM_ONE},
		},
		{
			name: "any.in",
			host: &cases.AnyIn{Val: timestampAny},
			want: []Violation{{RuleID: "any.in", FieldPath: "val", RulePath: "any.in", Message: "type URL must be in the allow list"}},
		},
		{
			name: "any.in passes",
			host: &cases.AnyIn{Val: durationAny},
		},
		{
			name: "any.not_in",
			host: &cases.AnyNotIn{Val: timestampAny},
			want: []Violation{{
				RuleID:    "any.not_in",
				FieldPath: "val",
				RulePath:  "any.not_in",
				Message:   "type URL must not be in the block list",
			}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := o.Violations(tc.host)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestViolationsRulesTypeMismatch(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	require.NoError(t, err)
	tests := []struct {
		name string
		host proto.Message
	}{
		{name: "any rules on a scalar", host: &cases.AnyWrongTypeScalar{}},
		{name: "any rules on a message", host: &cases.AnyWrongTypeMessage{Val: &cases.AnyWrongTypeMessage_WrongType{}}},
		{name: "any rules on a wrapper", host: &cases.AnyWrongTypeWrapper{Val: wrapperspb.Int32(1)}},
		{name: "any rules on another WKT", host: &cases.AnyWrongTypeWKT{Val: timestamppb.Now()}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := o.Violations(tc.host)
			require.ErrorContains(t, err, "do not apply to its type")
		})
	}
}

func TestViolationsCELExpression(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	require.NoError(t, err)
	got, err := o.Violations(&custom_rules.FieldExpressionOnly{Val: 1})
	require.NoError(t, err)
	assert.Equal(t, []Violation{{
		RuleID:    "this > 42",
		FieldPath: "val",
		RulePath:  "cel_expression[0]",
		Message:   `"this > 42" returned false`,
	}}, got)

	got, err = o.Violations(&custom_rules.MessageExpressionOnly{})
	require.NoError(t, err)
	assert.Equal(t, []Violation{{RuleID: "this.a > 0", Message: `"this.a > 0" returned false`}}, got)
}

func TestIsZeroValueMessage(t *testing.T) {
	t.Parallel()
	element := (&cases.RepeatedEmbedNone{}).ProtoReflect().Descriptor().Fields().ByName("val")
	assert.True(t, isZeroValue(protoreflect.ValueOfMessage((&cases.Embed{}).ProtoReflect()), element))
	assert.False(t, isZeroValue(protoreflect.ValueOfMessage((&cases.Embed{Val: 1}).ProtoReflect()), element))
}

// withoutMessages clears messages, for tests whose messages come from
// validate.proto rather than the test case.
func withoutMessages(violations []Violation) []Violation {
	for i := range violations {
		violations[i].Message = ""
	}
	return violations
}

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
	"strings"
	"testing"
	"time"

	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/custom_rules"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestViolationsPresenceAndIgnore(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	int32Gt := []Violation{{RuleID: "int32.gt", FieldPath: "val", RulePath: "int32.gt"}}
	tests := []struct {
		name string
		host proto.Message
		want []Violation
	}{
		{
			name: "unset message field skips its rules",
			host: &cases.DurationGT{},
			want: nil,
		},
		{
			name: "set message field runs its rules",
			host: &cases.DurationGT{Val: durationpb.New(0)},
			want: []Violation{{RuleID: "duration.gt", FieldPath: "val", RulePath: "duration.gt"}},
		},
		{
			name: "unset proto2 optional field skips its rules",
			host: &cases.Proto2ScalarOptionalIgnoreUnspecified{},
			want: nil,
		},
		{
			name: "set proto2 optional field runs its rules",
			host: &cases.Proto2ScalarOptionalIgnoreUnspecified{Val: proto.Int32(-123)},
			want: int32Gt,
		},
		{
			name: "unset proto3 optional field skips its rules",
			host: &cases.Proto3ScalarOptionalIgnoreUnspecified{},
			want: nil,
		},
		{
			name: "unset oneof members skip their rules",
			host: &cases.Oneof{},
			want: nil,
		},
		{
			name: "IGNORE_ALWAYS skips rules on an invalid value",
			host: &cases.Proto3ScalarIgnoreAlways{Val: -1},
			want: nil,
		},
		{
			name: "IGNORE_IF_ZERO_VALUE skips rules on the zero value",
			host: &cases.Proto3ScalarIgnoreEmpty{Val: 0},
			want: nil,
		},
		{
			name: "IGNORE_IF_ZERO_VALUE runs rules on a non-zero value",
			host: &cases.Proto3ScalarIgnoreEmpty{Val: -1},
			want: int32Gt,
		},
		{
			name: "message oneof rule implies IGNORE_IF_ZERO_VALUE on its fields",
			host: &cases.MessageOneofIgnoreUnpopulated{},
			want: nil,
		},
		{
			name: "required on an unpopulated field reports only required",
			host: &cases.RequiredImplicitProto3Scalar{},
			want: []Violation{{RuleID: "required", FieldPath: "val", RulePath: "required"}},
		},
		{
			name: "required on a populated field runs its other rules",
			host: &cases.RequiredImplicitProto3Scalar{Val: "abc"},
			want: []Violation{{RuleID: "string.max_len", FieldPath: "val", RulePath: "string.max_len"}},
		},
		{
			name: "IGNORE_IF_ZERO_VALUE skips a zero list item",
			host: &cases.Proto3RepeatedItemIgnoreEmpty{Val: []int32{0}},
			want: nil,
		},
		{
			name: "IGNORE_IF_ZERO_VALUE runs rules on a non-zero list item",
			host: &cases.Proto3RepeatedItemIgnoreEmpty{Val: []int32{-1}},
			want: []Violation{{RuleID: "int32.gt", FieldPath: "val[0]", RulePath: "repeated.items.int32.gt"}},
		},
		{
			name: "IGNORE_ALWAYS skips an invalid list item",
			host: &cases.Proto3RepeatedItemIgnoreAlways{Val: []int32{-1}},
			want: nil,
		},
		{
			name: "IGNORE_IF_ZERO_VALUE skips a zero map key",
			host: &cases.Proto3MapKeyIgnoreEmpty{Val: map[int32]int32{0: 1}},
			want: nil,
		},
		{
			name: "IGNORE_ALWAYS skips an invalid map key",
			host: &cases.Proto3MapKeyIgnoreAlways{Val: map[int32]int32{-1: 1}},
			want: nil,
		},
		{
			name: "IGNORE_IF_ZERO_VALUE skips a zero map value",
			host: &cases.Proto3MapValueIgnoreEmpty{Val: map[int32]int32{1: 0}},
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := o.Violations(tc.host)
			if err != nil {
				t.Fatalf("Violations: %v", err)
			}
			if !equalViolations(got, tc.want) {
				t.Errorf("Violations:\n  got:  %+v\n  want: %+v", got, tc.want)
			}
		})
	}
}

func TestViolationsMapKeyLookup(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tests := []struct {
		name string
		host proto.Message
		want []Violation
	}{
		{
			name: "int32 keys are found by this[k]",
			host: &custom_rules.FieldExpressionMapInt32{Val: map[int32]int32{1: 1}},
			want: nil,
		},
		{
			name: "int32 keys report a failing value",
			host: &custom_rules.FieldExpressionMapInt32{Val: map[int32]int32{1: 1, 2: 2}},
			want: []Violation{{RuleID: "field_expression.map.int32", FieldPath: "val", RulePath: "cel[0]"}},
		},
		{
			name: "uint32 keys are found by this[k]",
			host: &custom_rules.FieldExpressionMapUint32{Val: map[uint32]uint32{1: 1}},
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := o.Violations(tc.host)
			if err != nil {
				t.Fatalf("Violations: %v", err)
			}
			if !equalViolations(got, tc.want) {
				t.Errorf("Violations:\n  got:  %+v\n  want: %+v", got, tc.want)
			}
		})
	}
}

func TestViolationsBindsNow(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	fixedNow := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name string
		val  time.Time
		want []Violation
	}{
		{
			name: "timestamp after now fails lt_now",
			val:  fixedNow.Add(time.Hour),
			want: []Violation{{RuleID: "timestamp.lt_now", FieldPath: "val", RulePath: "timestamp.lt_now"}},
		},
		{
			name: "timestamp before now passes lt_now",
			val:  fixedNow.Add(-time.Hour),
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := o.ViolationsAt(&cases.TimestampLTNow{Val: timestamppb.New(tc.val)}, fixedNow)
			if err != nil {
				t.Fatalf("ViolationsAt: %v", err)
			}
			if !equalViolations(got, tc.want) {
				t.Errorf("ViolationsAt:\n  got:  %+v\n  want: %+v", got, tc.want)
			}
		})
	}
}

func TestViolationsUsesOracleClock(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	fixedNow := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)
	o.now = func() time.Time { return fixedNow }
	got, err := o.Violations(&cases.TimestampLTNow{Val: timestamppb.New(fixedNow.Add(time.Hour))})
	if err != nil {
		t.Fatalf("Violations: %v", err)
	}
	want := []Violation{{RuleID: "timestamp.lt_now", FieldPath: "val", RulePath: "timestamp.lt_now"}}
	if !equalViolations(got, want) {
		t.Errorf("Violations:\n  got:  %+v\n  want: %+v", got, want)
	}
}

func TestViolationsMessageOneofExplicitIgnore(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tests := []struct {
		name   string
		pkg    string
		ignore *validate.Ignore
		want   []Violation
	}{
		{
			name:   "unset ignore defaults to IGNORE_IF_ZERO_VALUE",
			pkg:    "oracle_test.ignore_unset",
			ignore: nil,
			want:   nil,
		},
		{
			name:   "explicit IGNORE_UNSPECIFIED runs rules on the zero value",
			pkg:    "oracle_test.ignore_unspecified",
			ignore: validate.Ignore_IGNORE_UNSPECIFIED.Enum(),
			want:   []Violation{{RuleID: "string.min_len", FieldPath: "a", RulePath: "string.min_len"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := dynamicpb.NewMessage(messageOneofHost(t, tc.pkg, tc.ignore))
			got, err := o.Violations(host)
			if err != nil {
				t.Fatalf("Violations: %v", err)
			}
			if !equalViolations(got, tc.want) {
				t.Errorf("Violations:\n  got:  %+v\n  want: %+v", got, tc.want)
			}
		})
	}
}

// messageOneofHost builds pkg.Host: a oneof rule over a and b, a with min_len 1
// and ignore. The oracle caches by message name, so each call needs its own pkg.
func messageOneofHost(t *testing.T, pkg string, ignore *validate.Ignore) protoreflect.MessageDescriptor {
	t.Helper()
	fieldOptions := &descriptorpb.FieldOptions{}
	proto.SetExtension(fieldOptions, validate.E_Field, &validate.FieldRules{
		Ignore: ignore,
		Type:   &validate.FieldRules_String_{String_: &validate.StringRules{MinLen: proto.Uint64(1)}},
	})
	messageOptions := &descriptorpb.MessageOptions{}
	proto.SetExtension(messageOptions, validate.E_Message, &validate.MessageRules{
		Oneof: []*validate.MessageOneofRule{{Fields: []string{"a", "b"}}},
	})
	stringField := func(name string, number int32, options *descriptorpb.FieldOptions) *descriptorpb.FieldDescriptorProto {
		return &descriptorpb.FieldDescriptorProto{
			Name:     proto.String(name),
			JsonName: proto.String(name),
			Number:   proto.Int32(number),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
			Options:  options,
		}
	}
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:    proto.String(strings.ReplaceAll(pkg, ".", "/") + ".proto"),
		Package: proto.String(pkg),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{{
			Name:    proto.String("Host"),
			Options: messageOptions,
			Field:   []*descriptorpb.FieldDescriptorProto{stringField("a", 1, fieldOptions), stringField("b", 2, nil)},
		}},
	}, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatalf("NewFile: %v", err)
	}
	return file.Messages().Get(0)
}

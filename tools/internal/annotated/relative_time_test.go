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
	"time"

	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	casespb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
	"github.com/bufbuild/protovalidate/tools/internal/validateschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var testNow = time.Date(2030, time.January, 2, 3, 4, 5, 600_000_000, time.UTC)

func TestShiftTimestampsNestedAndRepeated(t *testing.T) {
	t.Parallel()
	packed, err := anypb.New(timestamppb.New(time.Unix(10, 0)))
	require.NoError(t, err)
	msg := &casespb.ComplexTestMsg{
		TsVal: &timestamppb.Timestamp{Seconds: 7200},
		Another: &casespb.ComplexTestMsg{
			TsVal: &timestamppb.Timestamp{Seconds: -1800},
		},
		RepTsVal: []*timestamppb.Timestamp{{Seconds: 1}, {Seconds: 2}},
		AnyVal:   packed,
	}
	shiftTimestamps(msg.ProtoReflect(), testNow)

	assert.True(t, testNow.Add(2*time.Hour).Equal(msg.GetTsVal().AsTime()))
	assert.True(t, testNow.Add(-30*time.Minute).Equal(msg.GetAnother().GetTsVal().AsTime()))
	assert.Nil(t, msg.GetAnother().GetAnother(), "unset message fields stay unset")
	assert.Nil(t, msg.GetNested())
	require.Len(t, msg.GetRepTsVal(), 2)
	assert.True(t, testNow.Add(time.Second).Equal(msg.GetRepTsVal()[0].AsTime()))
	assert.True(t, testNow.Add(2*time.Second).Equal(msg.GetRepTsVal()[1].AsTime()))
	assert.True(t, proto.Equal(packed, msg.GetAnyVal()), "timestamps inside Any are not shifted")
}

func TestShiftTimestampsMapValues(t *testing.T) {
	t.Parallel()
	msgDescriptor := newTimestampMapDescriptor(t)
	mapField := msgDescriptor.Fields().ByName("val")
	msg := dynamicpb.NewMessage(msgDescriptor)
	mapValue := msg.Mutable(mapField).Map()
	mapValue.Set(protoreflect.ValueOfString("a").MapKey(),
		protoreflect.ValueOfMessage((&timestamppb.Timestamp{Seconds: 60}).ProtoReflect()))

	shiftTimestamps(msg, testNow)

	got := mapValue.Get(protoreflect.ValueOfString("a").MapKey()).Message().Interface()
	timestamp, ok := got.(*timestamppb.Timestamp)
	require.True(t, ok)
	assert.True(t, testNow.Add(time.Minute).Equal(timestamp.AsTime()))
}

func TestShiftTimestampNormalizesNanos(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		offset *timestamppb.Timestamp
		want   time.Time
	}{
		{
			name:   "nanos carry into seconds",
			offset: &timestamppb.Timestamp{Nanos: 500_000_000},
			want:   testNow.Add(500 * time.Millisecond),
		},
		{
			name:   "negative seconds with positive nanos",
			offset: &timestamppb.Timestamp{Seconds: -1, Nanos: 900_000_000},
			want:   testNow.Add(-100 * time.Millisecond),
		},
		{
			name:   "offset far beyond time.Duration range",
			offset: &timestamppb.Timestamp{Seconds: 400 * 365 * 24 * 60 * 60},
			want:   time.Unix(testNow.Unix()+400*365*24*60*60, int64(testNow.Nanosecond())),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			timestamp := proto.CloneOf(tc.offset)
			shiftTimestamp(timestamp.ProtoReflect(), testNow)
			require.NoError(t, timestamp.CheckValid())
			assert.True(t, tc.want.Equal(timestamp.AsTime()), "got %s, want %s", timestamp.AsTime(), tc.want)
		})
	}
}

func TestCaseValueAt(t *testing.T) {
	t.Parallel()
	value := &casespb.TimestampWithin{Val: &timestamppb.Timestamp{Seconds: 7200}}

	absolute := &Case{Spec: &conformancepb.Case{}, Value: value}
	assert.Same(t, value, absolute.ValueAt(testNow))

	relative := &Case{Spec: &conformancepb.Case{RelativeToNow: true}, Value: value}
	shifted, ok := relative.ValueAt(testNow).(*casespb.TimestampWithin)
	require.True(t, ok)
	assert.True(t, testNow.Add(2*time.Hour).Equal(shifted.GetVal().AsTime()))
	assert.Equal(t, int64(7200), value.GetVal().GetSeconds(), "Value must not be modified")
}

func TestCaseViolationsRelativeToNow(t *testing.T) {
	t.Parallel()
	schema, err := validateschema.ResolveFromFiles(protoregistry.GlobalFiles)
	require.NoError(t, err)
	oracleInstance, err := oracle.New(schema)
	require.NoError(t, err)
	tests := []struct {
		name   string
		offset int64
		want   []string
	}{
		{name: "past offset passes lt_now", offset: -1800},
		{name: "future offset fails lt_now", offset: 1800, want: []string{"timestamp.lt_now"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			declaredCase := &Case{
				Spec:  &conformancepb.Case{RelativeToNow: true},
				Value: &casespb.TimestampLTNowWithin{Val: &timestamppb.Timestamp{Seconds: tc.offset}},
			}
			violations, err := declaredCase.Violations(oracleInstance)
			require.NoError(t, err)
			var ruleIDs []string
			for _, violation := range violations {
				ruleIDs = append(ruleIDs, violation.RuleID)
			}
			assert.Equal(t, tc.want, ruleIDs)
		})
	}
}

func TestLoadRelativeToNowCases(t *testing.T) {
	t.Parallel()
	cases, problems := Load()
	require.Empty(t, problems)
	var names []string
	for _, loadedCase := range cases {
		if loadedCase.Spec.GetRelativeToNow() {
			assert.Equal(t, "standard_rules/well_known_types/timestamp", loadedCase.Suite)
			names = append(names, loadedCase.Spec.GetName())
		}
	}
	assert.ElementsMatch(t, []string{
		"within/valid",
		"within/invalid/above",
		"lt_now/within/valid",
		"lt_now/within/invalid/lt",
		"lt_now/invalid",
		"lt_now/invalid/not_checked",
		"gt_now/valid",
		"gt_now/within/valid",
		"gt_now/within/invalid/within",
	}, names)
}

// newTimestampMapDescriptor builds a message with a map<string, Timestamp>
// field, which none of the generated test messages have.
func newTimestampMapDescriptor(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	fileProto := &descriptorpb.FileDescriptorProto{
		Name:       proto.String("relative_time_test.proto"),
		Package:    proto.String("relative_time_test"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"google/protobuf/timestamp.proto"},
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("TimestampMap"),
			Field: []*descriptorpb.FieldDescriptorProto{{
				Name:     proto.String("val"),
				Number:   proto.Int32(1),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
				TypeName: proto.String(".relative_time_test.TimestampMap.ValEntry"),
				JsonName: proto.String("val"),
			}},
			NestedType: []*descriptorpb.DescriptorProto{{
				Name: proto.String("ValEntry"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("key"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
						JsonName: proto.String("key"),
					},
					{
						Name:     proto.String("value"),
						Number:   proto.Int32(2),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".google.protobuf.Timestamp"),
						JsonName: proto.String("value"),
					},
				},
				Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
			}},
		}},
	}
	file, err := protodesc.NewFile(fileProto, protoregistry.GlobalFiles)
	require.NoError(t, err)
	return file.Messages().ByName("TimestampMap")
}

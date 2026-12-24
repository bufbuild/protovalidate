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

	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases/custom_rules"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestViolationsCompilationErrors(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	require.NoError(t, err)
	tests := []struct {
		name string
		host proto.Message
		want string
	}{
		{name: "any rules on a scalar", host: &cases.AnyWrongTypeScalar{}, want: "rules do not apply"},
		{name: "any rules on an unset message", host: &cases.AnyWrongTypeMessage{}, want: "rules do not apply"},
		{name: "any rules on an unset wrapper", host: &cases.AnyWrongTypeWrapper{}, want: "rules do not apply"},
		{
			name: "any rules on a set wrapper",
			host: &cases.AnyWrongTypeWrapper{Val: wrapperspb.Int32(1)},
			want: "rules do not apply",
		},
		{name: "any rules on an unset WKT", host: &cases.AnyWrongTypeWKT{}, want: "rules do not apply"},
		{name: "any rules on a set WKT", host: &cases.AnyWrongTypeWKT{Val: timestamppb.Now()}, want: "rules do not apply"},
		{name: "duration rules on an unset message", host: &cases.DurationWrongTypeMessage{}, want: "rules do not apply"},
		{name: "timestamp rules on an unset wrapper", host: &cases.TimestampWrongTypeWrapper{}, want: "rules do not apply"},
		{name: "message oneof naming no fields", host: &cases.MessageOneofZeroFields{}, want: "names no fields"},
		{name: "message oneof naming a field twice", host: &cases.MessageOneofDuplicateField{}, want: "twice"},
		{name: "message oneof naming an unknown field", host: &cases.MessageOneofUnknownFieldName{}, want: "not a field"},
		{name: "field CEL that does not compile", host: &custom_rules.MissingField{}, want: "compile expression"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := o.Violations(tc.host)
			require.ErrorIs(t, err, ErrCompilation)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestViolationsUnsetFieldOfInvalidMessageType(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	require.NoError(t, err)
	invalidOptions := &descriptorpb.MessageOptions{}
	proto.SetExtension(invalidOptions, validate.E_Message, &validate.MessageRules{
		Oneof: []*validate.MessageOneofRule{{}},
	})
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:    proto.String("oracle_compile_test.proto"),
		Package: proto.String("oracle.test"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{Name: proto.String("Invalid"), Options: invalidOptions},
			{Name: proto.String("Host"), Field: []*descriptorpb.FieldDescriptorProto{{
				Name:     proto.String("invalid"),
				Number:   proto.Int32(1),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
				TypeName: proto.String(".oracle.test.Invalid"),
				JsonName: proto.String("invalid"),
			}}},
		},
	}, nil)
	require.NoError(t, err)
	host := dynamicpb.NewMessage(file.Messages().ByName("Host"))
	_, err = o.Violations(host)
	require.ErrorIs(t, err, ErrCompilation)
	require.ErrorContains(t, err, "embedded oracle.test.Invalid")
}

func TestViolationsRuntimeError(t *testing.T) {
	t.Parallel()
	o, err := newForTest(t)
	require.NoError(t, err)
	_, err = o.Violations(&custom_rules.DynRuntimeError{A: 123})
	require.ErrorIs(t, err, ErrRuntime)
}

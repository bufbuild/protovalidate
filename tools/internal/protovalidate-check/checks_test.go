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

	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestCheckRulesTypesRepeatedRuleElements(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		expression string
		wantFail   bool
	}{
		{
			name:       "expression from validate.proto",
			expression: "!(this in getField(rules, 'in')) ? 'must be in list %s'.format([getField(rules, 'in')]) : ''",
		},
		{
			name:       "rule elements compared as the wrong type",
			expression: "rule.exists(x, x > 0) ? '' : 'must be in list'",
			wantFail:   true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checker, err := NewChecker(validateProtoWithStringInExpression(t, tc.expression))
			require.NoError(t, err)
			passed := checker.Check()
			var stringInFailures []string
			for _, failure := range checker.Failures() {
				if strings.Contains(failure.Message, "buf.validate.StringRules.in:") {
					stringInFailures = append(stringInFailures, failure.Message)
				}
			}
			if tc.wantFail {
				require.False(t, passed)
				require.NotEmpty(t, stringInFailures)
				return
			}
			require.True(t, passed, "failures: %v", checker.Failures())
		})
	}
}

// validateProtoWithStringInExpression returns validate.proto and its imports,
// with the expression of StringRules.in replaced.
func validateProtoWithStringInExpression(t *testing.T, expression string) *descriptorpb.FileDescriptorSet {
	t.Helper()
	fileSet := &descriptorpb.FileDescriptorSet{}
	seen := map[string]bool{}
	var addFile func(file protoreflect.FileDescriptor)
	addFile = func(file protoreflect.FileDescriptor) {
		if seen[file.Path()] {
			return
		}
		seen[file.Path()] = true
		imports := file.Imports()
		for i := range imports.Len() {
			addFile(imports.Get(i).FileDescriptor)
		}
		fileSet.File = append(fileSet.File, protodesc.ToFileDescriptorProto(file))
	}
	addFile(validate.File_buf_validate_validate_proto)

	validateFile := fileSet.GetFile()[len(fileSet.GetFile())-1]
	for _, message := range validateFile.GetMessageType() {
		if message.GetName() != "StringRules" {
			continue
		}
		for _, field := range message.GetField() {
			if field.GetName() != "in" {
				continue
			}
			options := proto.CloneOf(field.GetOptions())
			predefined, _ := proto.GetExtension(options, validate.E_Predefined).(*validate.PredefinedRules)
			predefined.GetCel()[0].Expression = proto.String(expression)
			proto.SetExtension(options, validate.E_Predefined, predefined)
			field.Options = options
			return fileSet
		}
	}
	t.Fatal("StringRules.in not found")
	return nil
}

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

	"github.com/bufbuild/protocompile"
	"github.com/bufbuild/protovalidate/tools/internal/annotated"
	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
	"github.com/bufbuild/protovalidate/tools/internal/validateschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Every case here is wrong in a different way. It is compiled by the test so
// that the shipped cases never hold a broken one.
const stringConstBroken = `
syntax = "proto3";

package buf.validate.conformance.testdata;

import "buf/validate/conformance/test_cases.proto";
import "buf/validate/validate.proto";

message StringConstBroken {
  string val = 1 [(buf.validate.field).string.const = "foo"];

  option (buf.validate.conformance.test_cases) = {
    cases: [
      {
        // Declared valid, but "bar" fails string.const.
        name: "StringConstBroken/good/0"
        text: 'val: "bar"'
        valid: true
      },
      {
        // Declares a violation, but "foo" is valid.
        name: "StringConstBroken/bad/0"
        text: 'val: "foo"'
        violations: {
          violations: [{rule_id: "string.const" field_path: "val"}]
        }
      },
      {
        // Declares the wrong rule, and misses the one that fails.
        name: "StringConstBroken/bad/1"
        text: 'val: "baz"'
        violations: {
          violations: [{rule_id: "string.len" field_path: "val"}]
        }
      },
      {
        // Declares the right rule on the wrong field.
        name: "StringConstBroken/bad/2"
        text: 'val: "baz"'
        violations: {
          violations: [{rule_id: "string.const" field_path: "not_val"}]
        }
      }
    ]
  };
}
`

func TestCheckReportsBrokenCases(t *testing.T) {
	t.Parallel()
	host := compileHost(t, stringConstBroken, "StringConstBroken")
	schema, err := validateschema.ResolveFromFiles(protoregistry.GlobalFiles)
	require.NoError(t, err)
	oracleInstance, err := oracle.New(schema)
	require.NoError(t, err)

	testCases, ok := proto.GetExtension(host.Options(), conformancepb.E_TestCases).(*conformancepb.TestCases)
	require.True(t, ok)
	var problems []string
	for index, spec := range testCases.GetCases() {
		value := dynamicpb.NewMessage(host)
		require.NoError(t, prototext.Unmarshal([]byte(spec.GetText()), value))
		declaredCase := &annotated.Case{Host: host, Index: index, Spec: spec, Value: value}
		problems = append(problems, checkCase(oracleInstance, declaredCase)...)
	}
	want := []string{
		`"StringConstBroken/good/0": declared valid but oracle fired: rule_id="string.const" field_path="val"`,
		`"StringConstBroken/bad/0": declared violation rule_id="string.const" field_path="val" not produced by oracle`,
		`"StringConstBroken/bad/1": declared violation rule_id="string.len" field_path="val" not produced by oracle`,
		`"StringConstBroken/bad/1": oracle fired rule_id="string.const" field_path="val" but case did not declare it`,
		`"StringConstBroken/bad/2": declared violation rule_id="string.const" field_path="not_val" not produced by oracle`,
		`"StringConstBroken/bad/2": oracle fired rule_id="string.const" field_path="val" but case did not declare it`,
	}
	require.Len(t, problems, len(want), "problems:\n%v", problems)
	joined := strings.Join(problems, "\n")
	for _, wantProblem := range want {
		assert.Contains(t, joined, wantProblem)
	}
}

// compileHost compiles source, resolving its imports from the global registry,
// and returns its message named name.
func compileHost(t *testing.T, source string, name protoreflect.Name) protoreflect.MessageDescriptor {
	t.Helper()
	const path = "broken.proto"
	compiler := protocompile.Compiler{
		Resolver: protocompile.CompositeResolver{
			&protocompile.SourceResolver{
				Accessor: protocompile.SourceAccessorFromMap(map[string]string{path: source}),
			},
			protocompile.ResolverFunc(func(importPath string) (protocompile.SearchResult, error) {
				file, err := protoregistry.GlobalFiles.FindFileByPath(importPath)
				return protocompile.SearchResult{Desc: file}, err
			}),
		},
	}
	compiled, err := compiler.Compile(t.Context(), path)
	require.NoError(t, err)
	// A round trip through bytes types the custom options with the generated
	// extensions, as they are for generated files.
	data, err := proto.Marshal(protodesc.ToFileDescriptorProto(compiled[0]))
	require.NoError(t, err)
	fileProto := &descriptorpb.FileDescriptorProto{}
	require.NoError(t, proto.Unmarshal(data, fileProto))
	file, err := protodesc.NewFile(fileProto, protoregistry.GlobalFiles)
	require.NoError(t, err)
	host := file.Messages().ByName(name)
	require.NotNil(t, host)
	return host
}

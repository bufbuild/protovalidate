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

package celenv

import (
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/interpreter"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/cases"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCELLib(t *testing.T) {
	t.Parallel()

	testValue := &cases.StringConst{Val: "test_string"}

	activation, err := interpreter.NewActivation(map[string]any{
		"test": testValue,
	})
	require.NoError(t, err)

	env, err := cel.NewEnv(
		cel.Lib(NewLibrary()),
		cel.Variable(
			"test",
			cel.ObjectType(
				string(testValue.ProtoReflect().Descriptor().FullName()),
			),
		),
	)

	require.NoError(t, err)

	t.Run("ext", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			expr string
			ex   any
		}{
			{"0.0.isInf()", false},
			{"0.0.isNan()", false},
			{"(1.0/0.0).isInf()", true},
			{"(1.0/0.0).isInf(0)", true},
			{"(1.0/0.0).isInf(1)", true},
			{"(1.0/0.0).isInf(-1)", false},
			{"(-1.0/0.0).isInf()", true},
			{"(-1.0/0.0).isInf(0)", true},
			{"(-1.0/0.0).isInf(1)", false},
			{"(-1.0/0.0).isInf(-1)", true},
			{"(0.0/0.0).isNan()", true},
			{"(0.0/0.0).isInf()", false},
			{"(1.0/0.0).isNan()", false},
			{
				"[].unique()",
				true,
			},
			{
				"[true].unique()",
				true,
			},
			{
				"[true, false].unique()",
				true,
			},
			{
				"[true, true].unique()",
				false,
			},
			{
				"[1, 2, 3].unique()",
				true,
			},
			{
				"[1, 2, 1].unique()",
				false,
			},
			{
				"[1u, 2u, 3u].unique()",
				true,
			},
			{
				"[1u, 2u, 2u].unique()",
				false,
			},
			{
				"[1.0, 2.0, 3.0].unique()",
				true,
			},
			{
				"[3.0,2.0,3.0].unique()",
				false,
			},
			{
				"['abc', 'def'].unique()",
				true,
			},
			{
				"['abc', 'abc'].unique()",
				false,
			},
			{
				"[b'abc', b'123'].unique()",
				true,
			},
			{
				"[b'123', b'123'].unique()",
				false,
			},
			{
				"'1.2.3.0/24'.isIpPrefix()",
				true,
			},
			{
				"'1.2.3.4/24'.isIpPrefix()",
				true,
			},
			{
				"'1.2.3.0/24'.isIpPrefix(true)",
				true,
			},
			{
				"'1.2.3.4/24'.isIpPrefix(true)",
				false,
			},
			{
				"'fd7a:115c:a1e0:ab12:4843:cd96:626b:4000/118'.isIpPrefix()",
				true,
			},
			{
				"'fd7a:115c:a1e0:ab12:4843:cd96:626b:430b/118'.isIpPrefix()",
				true,
			},
			{
				"'fd7a:115c:a1e0:ab12:4843:cd96:626b:430b/118'.isIpPrefix(true)",
				false,
			},
			{
				"'1.2.3.4'.isIpPrefix()",
				false,
			},
			{
				"'fd7a:115c:a1e0:ab12:4843:cd96:626b:430b'.isIpPrefix()",
				false,
			},
			{
				"'1.2.3.0/24'.isIpPrefix(4)",
				true,
			},
			{
				"'1.2.3.4/24'.isIpPrefix(4)",
				true,
			},
			{
				"'1.2.3.0/24'.isIpPrefix(4,true)",
				true,
			},
			{
				"'1.2.3.4/24'.isIpPrefix(4,true)",
				false,
			},
			{
				"'fd7a:115c:a1e0:ab12:4843:cd96:626b:4000/118'.isIpPrefix(4)",
				false,
			},
			{
				"'fd7a:115c:a1e0:ab12:4843:cd96:626b:4000/118'.isIpPrefix(6)",
				true,
			},
			{
				"'fd7a:115c:a1e0:ab12:4843:cd96:626b:430b/118'.isIpPrefix(6)",
				true,
			},
			{
				"'fd7a:115c:a1e0:ab12:4843:cd96:626b:4000/118'.isIpPrefix(6,true)",
				true,
			},
			{
				"'fd7a:115c:a1e0:ab12:4843:cd96:626b:430b/118'.isIpPrefix(6,true)",
				false,
			},
			{
				"'1.2.3.0/24'.isIpPrefix(6)",
				false,
			},
			{
				"'foo@example.com'.isEmail()",
				true,
			},
			{
				"'<foo@example.com>'.isEmail()",
				false,
			},
			{
				"'  foo@example.com'.isEmail()",
				false,
			},
			{
				"'foo@example.com    '.isEmail()",
				false,
			},
			{
				"getField(test, 'val')",
				"test_string",
			},
			{
				"getField(test, 'lav')",
				types.NewErrFromString("no such field"),
			},
			{
				"getField(0, 'val')",
				types.NewErrFromString("unsupported conversion"),
			},
		}

		for _, tc := range tests {
			test := tc
			t.Run(test.expr, func(t *testing.T) {
				t.Parallel()
				prog := buildTestProgram(t, env, test.expr)
				val, _, err := prog.Eval(activation)
				if refEx, ok := test.ex.(ref.Val); ok && types.IsError(refEx) {
					refErr, ok := refEx.Value().(error)
					require.True(t, ok)
					assert.ErrorContains(t, err, refErr.Error())
				} else {
					require.NoError(t, err)
					assert.Equal(t, test.ex, val.Value())
				}
			})
		}
	})
}

func buildTestProgram(t *testing.T, env *cel.Env, expr string) cel.Program {
	t.Helper()
	ast, issues := env.Compile(expr)
	require.NoError(t, issues.Err())
	prog, err := env.Program(ast)
	require.NoError(t, err)
	return prog
}

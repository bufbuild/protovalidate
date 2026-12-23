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
	"math"
	"testing"

	"cel.dev/cel-go/cel"
	celenvconfig "cel.dev/cel-go/common/env"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"github.com/bufbuild/protovalidate/tools/internal/celenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseExample(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name       string
		function   string
		overloadID string
		source     string
		wantArgs   []ref.Val
		wantErr    string
	}{
		{
			name:       "arguments are evaluated with the target first",
			function:   "isInf",
			overloadID: "double_int_is_inf_bool",
			source:     "(-1.0 / 0.0).isInf(1 - 2) // true",
			wantArgs:   []ref.Val{types.Double(math.Inf(-1)), types.Int(-1)},
		},
		{
			name:       "separator inside a string",
			function:   "isUri",
			overloadID: "string_is_uri_bool",
			source:     "'https://example.com/a // b'.isUri() // false",
			wantArgs:   []ref.Val{types.String("https://example.com/a // b")},
		},
		{
			name:       "separator inside the result",
			function:   "lowerAscii",
			overloadID: "string_lower_ascii",
			source:     "'A // B'.lowerAscii() // 'a // b'",
			wantArgs:   []ref.Val{types.String("A // B")},
		},
		{
			name:       "no result",
			function:   "isUri",
			overloadID: "string_is_uri_bool",
			source:     "'a'.isUri()",
			wantErr:    "must have the form",
		},
		{
			name:       "result is not CEL",
			function:   "isUri",
			overloadID: "string_is_uri_bool",
			source:     "'a'.isUri() // returns false",
			wantErr:    "compile",
		},
		{
			name:       "wrong result",
			function:   "isIp",
			overloadID: "string_int_is_ip_bool",
			source:     "'::1'.isIp(4) // true",
			wantErr:    "evaluates to false",
		},
		{
			name:       "result of another type",
			function:   "isIp",
			overloadID: "string_int_is_ip_bool",
			source:     "'::1'.isIp(4) // 'false'",
			wantErr:    "evaluates to false",
		},
		{
			name:       "another overload",
			function:   "isIp",
			overloadID: "string_int_is_ip_bool",
			source:     "'::1'.isIp() // true",
			wantErr:    "calls overload string_is_ip_bool instead of string_int_is_ip_bool",
		},
		{
			name:       "not a call to the function",
			function:   "isIp",
			overloadID: "string_is_ip_bool",
			source:     "!'::1'.isIp() // false",
			wantErr:    "must be a call to isIp",
		},
		{
			name:       "variable",
			function:   "isIp",
			overloadID: "string_is_ip_bool",
			source:     "string(now).isIp() // false",
			wantErr:    "evaluate call",
		},
		{
			name:       "runtime error",
			function:   "charAt",
			overloadID: "string_char_at_int",
			source:     "'a'.charAt(9) // ''",
			wantErr:    "evaluate call",
		},
	}
	env := newTestEnv(t)
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			parsed, err := parseExample(env, testCase.function, testCase.overloadID, testCase.source)
			if testCase.wantErr != "" {
				require.ErrorContains(t, err, testCase.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, testCase.wantArgs, parsed.arguments)
		})
	}
}

func TestTextAndWrongValue(t *testing.T) {
	t.Parallel()
	stringList := cel.ListType(cel.StringType)
	testCases := []struct {
		source    string
		celType   *cel.Type
		wantText  string
		wantWrong string
	}{
		{source: "true", celType: cel.BoolType, wantText: "true", wantWrong: "false"},
		{source: "false", celType: cel.BoolType, wantText: "false", wantWrong: "true"},
		{source: "0", celType: cel.IntType, wantText: "0", wantWrong: "1"},
		{source: "-1", celType: cel.IntType, wantText: "-1", wantWrong: "0"},
		{source: "0u", celType: cel.UintType, wantText: "0", wantWrong: "1"},
		{source: "18446744073709551615u", celType: cel.UintType, wantText: "18446744073709551615", wantWrong: "0"},
		{source: "1.5", celType: cel.DoubleType, wantText: "1.5", wantWrong: "0"},
		{source: "0.0", celType: cel.DoubleType, wantText: "0", wantWrong: "1"},
		{source: "1.0 / 0.0", celType: cel.DoubleType, wantText: "inf", wantWrong: "0"},
		{source: "-1.0 / 0.0", celType: cel.DoubleType, wantText: "-inf", wantWrong: "0"},
		{source: "double('NaN')", celType: cel.DoubleType, wantText: "nan", wantWrong: "0"},
		{source: `'say "é"\n'`, celType: cel.StringType, wantText: `"say \"é\"\n"`, wantWrong: `"say \"é\"\n_wrong"`},
		{source: `b'\x00\xffa'`, celType: cel.BytesType, wantText: `"\x00\xffa"`, wantWrong: `""`},
		{source: `b''`, celType: cel.BytesType, wantText: `""`, wantWrong: `"wrong"`},
		{source: "['a', 'b']", celType: stringList, wantText: `["a", "b"]`, wantWrong: `["a", "b", ""]`},
		{source: "[]", celType: stringList, wantText: "[]", wantWrong: `[""]`},
	}
	env := newTestEnv(t)
	for _, testCase := range testCases {
		t.Run(testCase.source, func(t *testing.T) {
			t.Parallel()
			compiled, issues := env.Compile(testCase.source)
			require.NoError(t, issues.Err())
			value, err := evaluate(env, compiled)
			require.NoError(t, err)
			text, err := textValue(value, testCase.celType)
			require.NoError(t, err)
			assert.Equal(t, testCase.wantText, text)
			wrong, err := wrongValue(value, testCase.celType)
			require.NoError(t, err)
			wrongText, err := textValue(wrong, testCase.celType)
			require.NoError(t, err)
			assert.Equal(t, testCase.wantWrong, wrongText)
		})
	}
}

func TestTextValueRejectsAnotherType(t *testing.T) {
	t.Parallel()
	_, err := textValue(types.Int(1), cel.StringType)
	require.Error(t, err)
}

func TestGenerateFields(t *testing.T) {
	t.Parallel()
	content, err := generate(isIPConfig("'::1'.isIp(4) // false"))
	require.NoError(t, err)
	assert.Equal(t, fileHeader+`
message IsIpStringInt {
string arg0 = 1;
int64 arg1 = 2;
bool want = 3;
option (buf.validate.message).cel = {
id: "library.isIp.string_int"
message: "result must match the example"
expression: "this.arg0.isIp(this.arg1) == this.want"
};

option (buf.validate.conformance.test_cases) = {
cases: [
{
name: "isIp/string_int/good/0"
text: 'arg0: "::1" arg1: 4 want: false'
valid: true
},
{
name: "isIp/string_int/bad/0"
text: 'arg0: "::1" arg1: 4 want: true'
violations: {
violations: [
{rule_id: "library.isIp.string_int"}
]
}
}
]
};
}
`, string(content))
}

func TestGenerateLiteral(t *testing.T) {
	t.Parallel()
	dynType := celenvconfig.NewTypeDesc("dyn")
	content, err := generate(&celenvconfig.Config{Functions: []*celenvconfig.Function{
		celenvconfig.NewFunction("getField", celenvconfig.NewOverload(
			"get_field_any_string",
			[]*celenvconfig.TypeDesc{dynType, celenvconfig.NewTypeDesc("string")},
			dynType,
			"getField({'a': 1}, 'a') // 1",
		)),
	}})
	require.NoError(t, err)
	assert.Contains(t, string(content), "message GetFieldDynStringGood0 {")
	assert.Contains(t, string(content), `expression: "getField({\"a\": 1}, \"a\") == (1)"`)
	assert.Contains(t, string(content), "message GetFieldDynStringBad0 {")
	assert.Contains(t, string(content), `expression: "getField({\"a\": 1}, \"a\") != (1)"`)
}

func TestGenerateReportsEveryProblem(t *testing.T) {
	t.Parallel()
	_, err := generate(isIPConfig("'::1'.isIp(4) // true", "'::1'.isIp(6) // false"))
	require.ErrorContains(t, err, "'::1'.isIp(4) // true")
	require.ErrorContains(t, err, "'::1'.isIp(6) // false")

	_, err = generate(isIPConfig())
	require.ErrorContains(t, err, "must have at least one example")
}

func isIPConfig(examples ...string) *celenvconfig.Config {
	return &celenvconfig.Config{Functions: []*celenvconfig.Function{
		celenvconfig.NewFunction("isIp", celenvconfig.NewMemberOverload(
			"string_int_is_ip_bool",
			celenvconfig.NewTypeDesc("string"),
			[]*celenvconfig.TypeDesc{celenvconfig.NewTypeDesc("int")},
			celenvconfig.NewTypeDesc("bool"),
			examples...,
		)),
	}}
}

func newTestEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(cel.Lib(celenv.NewLibrary()))
	require.NoError(t, err)
	return env
}

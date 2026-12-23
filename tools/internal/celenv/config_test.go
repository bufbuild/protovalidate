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
	"fmt"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/decls"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLibraryConfigMatchesLibrary checks that library.yaml declares exactly
// the overloads and variables that NewLibrary adds to standard CEL.
func TestLibraryConfigMatchesLibrary(t *testing.T) {
	t.Parallel()
	standardEnv, err := cel.NewEnv()
	require.NoError(t, err)
	libraryEnv, err := cel.NewEnv(cel.Lib(NewLibrary()))
	require.NoError(t, err)
	config, err := LibraryConfig()
	require.NoError(t, err)

	standard := overloadSignatures(standardEnv.Functions())
	expected := overloadSignatures(libraryEnv.Functions())
	for id := range standard {
		delete(expected, id)
	}
	declared := map[string]*decls.FunctionDecl{}
	for _, function := range config.Functions {
		assert.NotContains(t, declared, function.Name, "function is listed twice")
		assert.NotEmpty(t, function.Description, "%s has no description", function.Name)
		declaration, err := function.AsCELFunction(standardEnv.CELTypeProvider())
		require.NoError(t, err)
		declared[function.Name] = declaration
	}
	assert.Equal(t, expected, overloadSignatures(declared))

	standardVariables := variableTypes(standardEnv.Variables())
	expectedVariables := variableTypes(libraryEnv.Variables())
	for name := range standardVariables {
		delete(expectedVariables, name)
	}
	declaredVariables := map[string]string{}
	for _, variable := range config.Variables {
		declaration, err := variable.AsCELVariable(standardEnv.CELTypeProvider())
		require.NoError(t, err)
		declaredVariables[declaration.Name()] = declaration.Type().String()
	}
	assert.Equal(t, expectedVariables, declaredVariables)
}

// overloadSignatures describes every overload, keyed by overload ID.
func overloadSignatures(functions map[string]*decls.FunctionDecl) map[string]string {
	signatures := map[string]string{}
	for name, function := range functions {
		for _, overload := range function.OverloadDecls() {
			signatures[overload.ID()] = fmt.Sprintf("%s member=%t %v -> %v",
				name, overload.IsMemberFunction(), overload.ArgTypes(), overload.ResultType())
		}
	}
	return signatures
}

func variableTypes(variables []*decls.VariableDecl) map[string]string {
	variableTypes := map[string]string{}
	for _, variable := range variables {
		variableTypes[variable.Name()] = variable.Type().String()
	}
	return variableTypes
}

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
	"errors"
	"fmt"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/parser"
)

// example is a parsed library.yaml example, "<call> // <result>".
type example struct {
	// call and result are the CEL source of each side, without comments.
	call, result string
	// arguments are the call's evaluated arguments, with the target first.
	arguments []ref.Val
	// resultValue is the evaluated result.
	resultValue ref.Val
}

// parseExample parses source and checks that it calls the given overload of
// the function and that the stated result is right.
func parseExample(env *cel.Env, functionName, overloadID, source string) (*example, error) {
	callAST, resultAST, err := splitExample(env, source)
	if err != nil {
		return nil, err
	}
	callExpr := callAST.NativeRep().Expr()
	if callExpr.Kind() != ast.CallKind || callExpr.AsCall().FunctionName() != functionName {
		return nil, fmt.Errorf("must be a call to %s", functionName)
	}
	if overloadIDs := callAST.NativeRep().GetOverloadIDs(callExpr.ID()); !slices.Contains(overloadIDs, overloadID) {
		return nil, fmt.Errorf("calls overload %s instead of %s", strings.Join(overloadIDs, ", "), overloadID)
	}
	callValue, err := evaluate(env, callAST)
	if err != nil {
		return nil, fmt.Errorf("evaluate call: %w", err)
	}
	resultValue, err := evaluate(env, resultAST)
	if err != nil {
		return nil, fmt.Errorf("evaluate result: %w", err)
	}
	if callValue.Equal(resultValue) != types.True {
		return nil, fmt.Errorf("evaluates to %v", callValue.Value())
	}
	arguments, err := evaluateArguments(env, callAST)
	if err != nil {
		return nil, err
	}
	call, err := cel.AstToString(callAST)
	if err != nil {
		return nil, fmt.Errorf("format call: %w", err)
	}
	result, err := cel.AstToString(resultAST)
	if err != nil {
		return nil, fmt.Errorf("format result: %w", err)
	}
	return &example{call: call, result: result, arguments: arguments, resultValue: resultValue}, nil
}

// splitExample compiles the two sides of an example. A string literal can
// contain "//" too, so it splits at the last one with valid CEL on each side.
func splitExample(env *cel.Env, source string) (*cel.Ast, *cel.Ast, error) {
	const separator = "//"
	lastErr := errors.New(`must have the form "<call> // <result>"`)
	for end := len(source); ; {
		index := strings.LastIndex(source[:end], separator)
		if index < 0 {
			return nil, nil, lastErr
		}
		end = index
		callAST, callIssues := env.Compile(source[:index])
		resultAST, resultIssues := env.Compile(source[index+len(separator):])
		if err := errors.Join(callIssues.Err(), resultIssues.Err()); err != nil {
			lastErr = fmt.Errorf("compile: %w", err)
			continue
		}
		return callAST, resultAST, nil
	}
}

// evaluateArguments evaluates each argument of a call, with the target first.
func evaluateArguments(env *cel.Env, callAST *cel.Ast) ([]ref.Val, error) {
	call := callAST.NativeRep().Expr().AsCall()
	var argumentExprs []ast.Expr
	if call.IsMemberFunction() {
		argumentExprs = append(argumentExprs, call.Target())
	}
	argumentExprs = append(argumentExprs, call.Args()...)
	arguments := make([]ref.Val, 0, len(argumentExprs))
	for index, argumentExpr := range argumentExprs {
		source, err := parser.Unparse(argumentExpr, callAST.NativeRep().SourceInfo())
		if err != nil {
			return nil, fmt.Errorf("format argument %d: %w", index, err)
		}
		argumentAST, issues := env.Compile(source)
		if err := issues.Err(); err != nil {
			return nil, fmt.Errorf("compile argument %d: %w", index, err)
		}
		argument, err := evaluate(env, argumentAST)
		if err != nil {
			return nil, fmt.Errorf("evaluate argument %d: %w", index, err)
		}
		arguments = append(arguments, argument)
	}
	return arguments, nil
}

func evaluate(env *cel.Env, compiled *cel.Ast) (ref.Val, error) {
	program, err := env.Program(compiled)
	if err != nil {
		return nil, err
	}
	value, _, err := program.Eval(cel.NoVars())
	return value, err
}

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
	"fmt"
	"time"

	"cel.dev/cel-go/cel"
	"github.com/bufbuild/protovalidate/tools/internal/celenv"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// evalUserMessageCEL evaluates a message-level CEL expression with `this`
// bound to host. `rules` and `rule` are bound to nil — they're declared in
// the env (so the compiler accepts references to them) but user CEL almost
// never touches them, and nil keeps a stray reference from raising a runtime
// "no such attribute" error.
func (o *Oracle) evalUserMessageCEL(expression, staticMsg string, host protoreflect.Message, now time.Time) (bool, string, error) {
	thisType := cel.ObjectType(string(host.Descriptor().FullName()))
	env, err := celenv.New(o.schema.Files, thisType, cel.DynType, cel.DynType)
	if err != nil {
		return false, "", err
	}
	return runCEL(env, expression, staticMsg, map[string]any{
		"this":  host.Interface(),
		"rules": nil,
		"rule":  nil,
		"now":   now,
	})
}

// evalUserFieldCEL evaluates a field-level user CEL expression with `this` bound
// to val and the given thisType. `rules`/`rule` are bound to nil — see
// evalUserMessageCEL for the rationale.
func (o *Oracle) evalUserFieldCEL(
	expression, staticMsg string,
	thisType *cel.Type,
	val protoreflect.Value,
	now time.Time,
) (bool, string, error) {
	env, err := celenv.New(o.schema.Files, thisType, cel.DynType, cel.DynType)
	if err != nil {
		return false, "", err
	}
	return runCEL(env, expression, staticMsg, map[string]any{
		"this":  toCEL(val),
		"rules": nil,
		"rule":  nil,
		"now":   now,
	})
}

// runCEL compiles and evaluates expression. Returns:
//   - (false, "", nil) when the rule passes.
//   - (true, message, nil) when it fires; message is what the runtime emits
//     (the CEL string return for ternary-style expressions, or staticMsg
//     for boolean expressions whose `false` carries no string).
//   - (false, "", err) on compile/runtime/type errors.
func runCEL(env *cel.Env, expression, staticMsg string, activation map[string]any) (bool, string, error) {
	ast, issues := env.Compile(expression)
	if issues != nil && issues.Err() != nil {
		return false, "", fmt.Errorf("%w: compile: %w", ErrCompilation, issues.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		return false, "", fmt.Errorf("%w: program: %w", ErrCompilation, err)
	}
	out, _, err := prg.Eval(activation)
	if err != nil {
		return false, "", fmt.Errorf("%w: eval: %w", ErrRuntime, err)
	}
	switch value := out.Value().(type) {
	case bool:
		if value {
			return false, "", nil
		}
		if staticMsg == "" {
			return true, fmt.Sprintf("%q returned false", expression), nil
		}
		return true, staticMsg, nil
	case string:
		if value == "" {
			return false, "", nil
		}
		return true, value, nil
	default:
		return false, "", fmt.Errorf("%w: unexpected CEL result type %T", ErrRuntime, value)
	}
}

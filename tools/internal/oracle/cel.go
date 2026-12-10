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

	"cel.dev/cel-go/cel"
	"github.com/bufbuild/protovalidate/tools/internal/celenv"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	"github.com/bufbuild/protovalidate/tools/internal/validateschema"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// celEnvKey identifies a CEL env by the types of its rule variables.
type celEnvKey struct {
	thisType  string
	rulesType string
	ruleType  string
}

type celProgramKey struct {
	env        celEnvKey
	expression string
}

// celEnv is a CEL env, or the error from building it.
type celEnv struct {
	env *cel.Env
	err error
}

// celProgram is a compiled expression, or the error from compiling it.
type celProgram struct {
	program    cel.Program
	outputType *cel.Type
	err        error
}

// program compiles expression with `this`, `rules`, and `rule` declared as the
// given types, caching envs and programs since building an env is costly.
func (o *Oracle) program(expression string, thisType, rulesType, ruleType *cel.Type) celProgram {
	envKey := celEnvKey{
		thisType:  thisType.String(),
		rulesType: rulesType.String(),
		ruleType:  ruleType.String(),
	}
	programKey := celProgramKey{env: envKey, expression: expression}
	return cached(&o.mu, o.programs, programKey, func() celProgram {
		env := cached(&o.mu, o.envs, envKey, func() celEnv {
			env, err := celenv.New(o.schema.Files, thisType, rulesType, ruleType)
			return celEnv{env: env, err: err}
		})
		if env.err != nil {
			return celProgram{err: env.err}
		}
		ast, issues := env.env.Compile(expression)
		if issues != nil && issues.Err() != nil {
			return celProgram{err: fmt.Errorf("compile: %w", issues.Err())}
		}
		program, err := env.env.Program(ast)
		if err != nil {
			return celProgram{err: fmt.Errorf("program: %w", err)}
		}
		return celProgram{program: program, outputType: ast.OutputType()}
	})
}

// evalUserCEL evaluates a cel or cel_expression rule on val. `rules` and `rule`
// are bound to nil, so a stray reference doesn't fail as a missing attribute.
func (w *walker) evalUserCEL(celRule *validate.Rule, thisType *cel.Type, val protoreflect.Value) (bool, string, error) {
	compiled := w.oracle.program(celRule.GetExpression(), thisType, cel.DynType, cel.DynType)
	return w.runCEL(compiled, celRule.GetExpression(), celRule.GetMessage(), toCEL(val), nil, nil)
}

// evalPredefined evaluates one predefined rule on val, with `rules` and `rule`
// bound to the *Rules message and the rule field's value as runtimes bind them.
func (w *walker) evalPredefined(
	rule *validateschema.Rule,
	thisType *cel.Type,
	val protoreflect.Value,
	rulesMsg protoreflect.Message,
) (bool, string, error) {
	compiled := w.oracle.program(rule.Expression, thisType, rule.Parent.Parent.RulesCELType, rule.Parent.RuleCELType)
	ruleVal := toCEL(rulesMsg.Get(rule.Parent.Desc))
	return w.runCEL(compiled, rule.Expression, rule.Message, toCEL(val), rulesMsg.Interface(), ruleVal)
}

// runCEL evaluates compiled, the program for expression. Returns:
//   - (false, "", nil) when the rule passes.
//   - (true, message, nil) when it fires; message is what the runtime emits
//     (the CEL string return for ternary-style expressions, or staticMsg
//     for boolean expressions whose `false` carries no string).
//   - (false, "", err) on compile/runtime/type errors.
func (w *walker) runCEL(
	compiled celProgram,
	expression, staticMsg string,
	this, rules, rule any,
) (bool, string, error) {
	if compiled.err != nil {
		return false, "", fmt.Errorf("%w: %w", ErrCompilation, compiled.err)
	}
	out, _, err := compiled.program.Eval(map[string]any{
		"this":  this,
		"rules": rules,
		"rule":  rule,
		"now":   w.now,
	})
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

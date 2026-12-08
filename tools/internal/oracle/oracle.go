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

// Package oracle derives the violations a protovalidate runtime reports for
// a value, by evaluating its rules in the same CEL environment runtimes use.
// It exists so test annotations don't have to hand-write the message, rule
// path, and for_key of every violation.
package oracle

import (
	"errors"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"github.com/bufbuild/protovalidate/tools/internal/validateschema"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ErrNotDerivable marks a declared violation that the oracle did not produce,
// so the oracle can't supply the parts of it the declaration leaves out.
var ErrNotDerivable = errors.New("oracle: rule message not derivable")

// ErrCompilation marks errors that runtimes report as compilation errors: the
// rules on the message type are invalid, whatever the value.
var ErrCompilation = errors.New("compilation error")

// ErrRuntime marks errors that runtimes report as runtime errors: evaluating
// a rule failed for this value.
var ErrRuntime = errors.New("runtime error")

// Oracle derives the violations a runtime reports for a message.
type Oracle struct {
	schema *validateschema.Schema
	// now supplies the CEL `now` variable; tests replace it with a fixed clock.
	now func() time.Time
	// compiled caches checkMessage results by message full name.
	compiled sync.Map
	// envs caches CEL envs by celEnvKey.
	envs sync.Map
	// programs caches compiled CEL expressions by celProgramKey.
	programs sync.Map
}

// New constructs an oracle from a resolved validate.proto schema.
func New(schema *validateschema.Schema) (*Oracle, error) {
	if schema == nil {
		return nil, errors.New("oracle: schema is required")
	}
	return &Oracle{schema: schema, now: time.Now}, nil
}

// toCEL converts a protoreflect.Value to something cel-go's default adapter
// can wrap. cel-go handles primitives, byte slices, and proto messages out
// of the box, but protoreflect.Map and protoreflect.List don't have a public
// adapter, so we collapse them to plain Go natives. Inner values are
// recursively converted; map keys go through the same path.
func toCEL(value protoreflect.Value) any {
	switch native := value.Interface().(type) {
	case protoreflect.Message:
		return native.Interface()
	case protoreflect.Map:
		out := make(map[any]any, native.Len())
		native.Range(func(key protoreflect.MapKey, mapVal protoreflect.Value) bool {
			out[mapKeyToCEL(key)] = toCEL(mapVal)
			return true
		})
		return out
	case protoreflect.List:
		out := make([]any, native.Len())
		for i := range native.Len() {
			out[i] = toCEL(native.Get(i))
		}
		return out
	default:
		return native
	}
}

// mapKeyToCEL widens 32-bit integer map keys to the 64-bit types CEL uses, so
// that lookups such as `this[1]` find them in the Go map.
func mapKeyToCEL(key protoreflect.MapKey) any {
	switch native := key.Interface().(type) {
	case int32:
		return int64(native)
	case uint32:
		return uint64(native)
	default:
		return native
	}
}

// evalPredefined compiles and evaluates one predefined rule's CEL expression
// with `this`, `rules`, `rule`, and `now` bound the way runtimes bind them.
// Returns:
//   - (false, "", nil) when the rule passes.
//   - (true, message, nil) when it fires; message is what the runtime emits
//     (the CEL string return for ternary-style expressions, or the rule's
//     static .message for boolean expressions).
//   - (false, "", err) on compile/runtime/type errors.
func (o *Oracle) evalPredefined(
	rule *validateschema.Rule,
	thisType *cel.Type,
	val protoreflect.Value,
	rulesMsg protoreflect.Message,
	now time.Time,
) (bool, string, error) {
	compiled := o.program(rule.Expression, thisType, rule.Parent.Parent.RulesCELType, rule.Parent.RuleCELType)
	ruleVal := rulesMsg.Get(rule.Parent.Desc)
	return runCEL(compiled, rule.Expression, rule.Message, map[string]any{
		"this":  toCEL(val),
		"rules": rulesMsg.Interface(),
		"rule":  toCEL(ruleVal),
		"now":   now,
	})
}

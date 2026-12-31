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

// Package celenv builds the CEL environment that protovalidate runtimes
// evaluate rules in. cel.go and celtype.go, and their tests, are copied from
// protovalidate-go's cel package so this repo's tools match the reference
// implementation; keep them in sync with it, and put additions here.
package celenv

import (
	"fmt"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// New builds protovalidate's CEL environment with `this`, `rules`, and `rule`
// declared as the given types.
func New(files *protoregistry.Files, thisType, rulesType, ruleType *cel.Type) (*cel.Env, error) {
	env, err := cel.NewEnv(
		// cel-go keeps the first descriptor registered for a file, so files
		// must come before the library's GlobalFiles to take precedence.
		cel.TypeDescs(files),
		cel.Lib(NewLibrary()),
		cel.Variable("this", thisType),
		cel.Variable("rules", rulesType),
		cel.Variable("rule", ruleType),
	)
	if err != nil {
		return nil, fmt.Errorf("build CEL env: %w", err)
	}
	return env, nil
}

// KindToType returns the CEL type for a value of kind, like ProtoFieldToType
// but for callers without a field descriptor. fullName names the message type
// for message kinds; when it is empty, the type is cel.DynType.
func KindToType(kind protoreflect.Kind, fullName protoreflect.FullName) *cel.Type {
	if (kind != protoreflect.MessageKind && kind != protoreflect.GroupKind) || fullName == "" {
		return protoKindToType(kind)
	}
	switch fullName {
	case "google.protobuf.Any":
		return cel.AnyType
	case "google.protobuf.Duration":
		return cel.DurationType
	case "google.protobuf.Timestamp":
		return cel.TimestampType
	default:
		return cel.ObjectType(string(fullName))
	}
}

// FindRE2Literals extracts RE2 pattern literals from matches() calls.
//
//	this.matches('[a-z]+')           ["[a-z]+"]
//	this.matches(cond ? 'a' : 'b')   ["a", "b"]
//	this.matches(rule)               []
func FindRE2Literals(compiled *cel.Ast) []string {
	nav := celast.NavigateAST(compiled.NativeRep())
	calls := celast.MatchDescendants(nav, celast.FunctionMatcher("matches"))
	var patterns []string
	var collect func(celast.NavigableExpr)
	collect = func(expr celast.NavigableExpr) {
		switch expr.Kind() { //nolint:exhaustive
		case celast.LiteralKind:
			if s, ok := expr.AsLiteral().Value().(string); ok {
				patterns = append(patterns, s)
			}
		case celast.CallKind:
			if expr.AsCall().FunctionName() == operators.Conditional {
				children := expr.Children()
				collect(children[1])
				collect(children[2])
			}
		}
	}
	for _, call := range calls {
		children := call.Children()
		collect(children[len(children)-1])
	}
	return patterns
}

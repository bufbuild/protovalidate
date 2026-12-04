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
	"errors"
	"fmt"

	"cel.dev/cel-go/cel"
	"github.com/bufbuild/protovalidate/tools/internal/celenv"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// messageRulesNames maps the message types that take standard rules to
// their FieldRules type field; wrappers take their wrapped scalar's rules.
//
//nolint:gochecknoglobals
var messageRulesNames = map[protoreflect.FullName]protoreflect.Name{
	"google.protobuf.Any":         "any",
	"google.protobuf.Duration":    "duration",
	"google.protobuf.FieldMask":   "field_mask",
	"google.protobuf.Timestamp":   "timestamp",
	"google.protobuf.BoolValue":   "bool",
	"google.protobuf.BytesValue":  "bytes",
	"google.protobuf.DoubleValue": "double",
	"google.protobuf.FloatValue":  "float",
	"google.protobuf.Int32Value":  "int32",
	"google.protobuf.Int64Value":  "int64",
	"google.protobuf.StringValue": "string",
	"google.protobuf.UInt32Value": "uint32",
	"google.protobuf.UInt64Value": "uint64",
}

// compileResult wraps a cached checkMessage result, which may be nil.
type compileResult struct {
	err error
}

// checkMessage returns the ErrCompilation error runtimes report when they
// build desc's validator, or nil. Runtimes check every field, set or not,
// so the result depends only on desc and is cached.
func (o *Oracle) checkMessage(desc protoreflect.MessageDescriptor) error {
	if cached, ok := o.compiled.Load(desc.FullName()); ok {
		if result, ok := cached.(compileResult); ok {
			return result.err
		}
	}
	err := o.compileMessage(desc)
	if err != nil {
		err = fmt.Errorf("%w: %s: %w", ErrCompilation, desc.FullName(), err)
	}
	o.compiled.Store(desc.FullName(), compileResult{err: err})
	return err
}

// compileMessage follows protovalidate-go's builder: message rules, then
// each field. Submessage fields are checked when they are walked.
func (o *Oracle) compileMessage(desc protoreflect.MessageDescriptor) error {
	if err := o.compileMessageRules(desc); err != nil {
		return err
	}
	fields := desc.Fields()
	for i := range fields.Len() {
		fieldDescriptor := fields.Get(i)
		fieldRules, _ := proto.GetExtension(fieldDescriptor.Options(), validate.E_Field).(*validate.FieldRules)
		if err := o.compileValue(fieldDescriptor, fieldRules, false); err != nil {
			return fmt.Errorf("field %s: %w", fieldDescriptor.Name(), err)
		}
	}
	return nil
}

// compileMessageRules checks desc's message-level CEL and oneof rules. A
// field of desc's type fails to build when these fail, even if it is unset.
func (o *Oracle) compileMessageRules(desc protoreflect.MessageDescriptor) error {
	msgRules, _ := proto.GetExtension(desc.Options(), validate.E_Message).(*validate.MessageRules)
	thisType := cel.ObjectType(string(desc.FullName()))
	for _, rule := range append(expressionsToRules(msgRules.GetCelExpression()), msgRules.GetCel()...) {
		if err := o.compileExpression(rule.GetId(), rule.GetExpression(), thisType, cel.DynType, cel.DynType); err != nil {
			return err
		}
	}
	for _, oneofRule := range msgRules.GetOneof() {
		if len(oneofRule.GetFields()) == 0 {
			return errors.New("message oneof rule names no fields")
		}
		seen := map[string]bool{}
		for _, name := range oneofRule.GetFields() {
			if seen[name] {
				return fmt.Errorf("message oneof rule names %s twice", name)
			}
			seen[name] = true
			if desc.Fields().ByName(protoreflect.Name(name)) == nil {
				return fmt.Errorf("message oneof rule names %s, which is not a field", name)
			}
		}
	}
	return nil
}

// compileValue checks the rules of a field, list item, map key, or map value
// (nil when there are none). forItems selects a list's item type.
func (o *Oracle) compileValue(element protoreflect.FieldDescriptor, fieldRules *validate.FieldRules, forItems bool) error {
	if fieldRules.GetIgnore() == validate.Ignore_IGNORE_ALWAYS {
		return nil
	}
	thisType := celenv.ProtoFieldToType(element, false, forItems)
	for _, rule := range append(expressionsToRules(fieldRules.GetCelExpression()), fieldRules.GetCel()...) {
		if err := o.compileExpression(rule.GetId(), rule.GetExpression(), thisType, cel.DynType, cel.DynType); err != nil {
			return err
		}
	}
	if isMessage(element) && !element.IsMap() && (!element.IsList() || forItems) {
		if err := o.compileMessageRules(element.Message()); err != nil {
			return fmt.Errorf("embedded %s: %w", element.Message().FullName(), err)
		}
	}
	if err := o.compileStandardRules(element, fieldRules, forItems); err != nil {
		return err
	}
	switch {
	case element.IsMap():
		if err := o.compileValue(element.MapKey(), fieldRules.GetMap().GetKeys(), true); err != nil {
			return fmt.Errorf("map keys: %w", err)
		}
		if err := o.compileValue(element.MapValue(), fieldRules.GetMap().GetValues(), true); err != nil {
			return fmt.Errorf("map values: %w", err)
		}
	case element.IsList() && !forItems:
		if err := o.compileValue(element, fieldRules.GetRepeated().GetItems(), true); err != nil {
			return fmt.Errorf("repeated items: %w", err)
		}
	}
	return nil
}

// compileStandardRules checks that the set *Rules type applies to element,
// and compiles the CEL of its set rules and predefined rule extensions.
func (o *Oracle) compileStandardRules(element protoreflect.FieldDescriptor, fieldRules *validate.FieldRules, forItems bool) error {
	if fieldRules == nil {
		return nil
	}
	fieldRulesReflect := fieldRules.ProtoReflect()
	typeField := fieldRulesReflect.WhichOneof(fieldRulesReflect.Descriptor().Oneofs().ByName("type"))
	if typeField == nil {
		return nil
	}
	if expected := expectedRulesName(element, forItems); typeField.Name() != expected {
		return fmt.Errorf("%s rules do not apply to its type (want %q)", typeField.Name(), expected)
	}
	rulesMsg := fieldRulesReflect.Get(typeField).Message()
	if len(rulesMsg.GetUnknown()) > 0 {
		return fmt.Errorf("%s has unknown fields; register the files that define its predefined rule extensions",
			rulesMsg.Descriptor().FullName())
	}
	rulesMessage := o.schema.RulesMessageByDesc[typeField.Message().FullName()]
	if rulesMessage == nil {
		return nil
	}
	thisType := celenv.ProtoFieldToType(element, true, forItems)
	ruleFields := extensionRuleFields(rulesMessage, rulesMsg)
	for _, ruleField := range rulesMessage.Fields {
		if rulesMsg.Has(ruleField.Desc) {
			ruleFields = append(ruleFields, ruleField)
		}
	}
	for _, ruleField := range ruleFields {
		for _, rule := range ruleField.Rules {
			if err := o.compileExpression(rule.ID, rule.Expression, thisType, rulesMessage.RulesCELType, ruleField.RuleCELType); err != nil {
				return err
			}
		}
	}
	return nil
}

// compileExpression compiles expression the way runtimes do, which also
// requires it to return a bool or a string.
func (o *Oracle) compileExpression(ruleID, expression string, thisType, rulesType, ruleType *cel.Type) error {
	env, err := celenv.New(o.schema.Files, thisType, rulesType, ruleType)
	if err != nil {
		return err
	}
	ast, issues := env.Compile(expression)
	if issues != nil && issues.Err() != nil {
		return fmt.Errorf("compile expression %s: %w", ruleID, issues.Err())
	}
	outputType := ast.OutputType()
	if !outputType.IsAssignableType(cel.BoolType) && !outputType.IsAssignableType(cel.StringType) {
		return fmt.Errorf("expression %s outputs %s, want bool or string", ruleID, outputType)
	}
	return nil
}

// expectedRulesName returns the FieldRules type field that applies to
// element, or "" when none does, following protovalidate-go's
// getExpectedRuleDescriptor. forItems selects a list's item type.
func expectedRulesName(element protoreflect.FieldDescriptor, forItems bool) protoreflect.Name {
	switch {
	case element.IsMap():
		return "map"
	case element.IsList() && !forItems:
		return "repeated"
	case isMessage(element):
		return messageRulesNames[element.Message().FullName()]
	default:
		return protoreflect.Name(element.Kind().String())
	}
}

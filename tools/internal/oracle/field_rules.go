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
	"slices"
	"strconv"

	"github.com/bufbuild/protovalidate/tools/internal/celenv"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	"github.com/bufbuild/protovalidate/tools/internal/validateschema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The messages protovalidate-go reports for the rules that have no CEL.
const (
	messageRequired      = "value is required"
	messageOneofRequired = "exactly one field is required in oneof"
	messageDefinedOnly   = "value must be one of the defined enum values"
	messageAnyIn         = "type URL must be in the allow list"
	messageAnyNotIn      = "type URL must not be in the block list"
)

// evalLeafRules evaluates fieldRules on val itself: field-level CEL and the
// rules of the set *Rules type. element describes val's type: the field for
// a field or list item, the map key or value field for a map entry.
func (o *Oracle) evalLeafRules(
	out *[]Violation,
	fieldRules *validate.FieldRules,
	element protoreflect.FieldDescriptor,
	val protoreflect.Value,
	ctx walkCtx,
) error {
	if err := o.evalFieldCEL(out, "cel_expression", expressionsToRules(fieldRules.GetCelExpression()), val, ctx); err != nil {
		return err
	}
	if err := o.evalFieldCEL(out, "cel", fieldRules.GetCel(), val, ctx); err != nil {
		return err
	}

	fieldRulesReflect := fieldRules.ProtoReflect()
	typeField := fieldRulesReflect.WhichOneof(fieldRulesReflect.Descriptor().Oneofs().ByName("type"))
	if typeField == nil {
		return nil
	}
	if expected := expectedRulesName(element, ctx.forItems); typeField.Name() != expected {
		return fmt.Errorf("%s has %s rules, which do not apply to its type (want %q); runtimes report a compilation error",
			ctx.fieldPath, typeField.Name(), expected)
	}
	rulesMsg := fieldRulesReflect.Get(typeField).Message()
	rulesMessage := o.schema.RulesMessageByDesc[typeField.Message().FullName()]
	if rulesMessage == nil {
		return nil
	}
	rulePathPrefix := ctx.rulePathPrefix + string(typeField.Name()) + "."
	for _, ruleField := range rulesMessage.Fields {
		if !rulesMsg.Has(ruleField.Desc) {
			continue
		}
		if err := o.evalRuleField(out, ruleField, rulesMsg, val, ctx, rulePathPrefix+string(ruleField.Desc.Name())); err != nil {
			return err
		}
	}
	*out = append(*out, noCELViolations(rulesMsg, string(typeField.Name()), element, val, ctx)...)
	return o.evalExtensionRules(out, rulesMessage, rulesMsg, val, ctx, rulePathPrefix)
}

// evalFieldCEL evaluates a field's cel or cel_expression rules. listName is
// the FieldRules field they come from, which starts their rule paths.
func (o *Oracle) evalFieldCEL(
	out *[]Violation,
	listName string,
	celRules []*validate.Rule,
	val protoreflect.Value,
	ctx walkCtx,
) error {
	for i, celRule := range celRules {
		fired, message, err := o.evalUserFieldCEL(celRule.GetExpression(), celRule.GetMessage(), ctx.thisType, val, ctx.now)
		if err != nil {
			return fmt.Errorf("eval field CEL %q on %s: %w", celRule.GetId(), ctx.fieldPath, err)
		}
		if fired {
			*out = append(*out, Violation{
				RuleID:    celRule.GetId(),
				FieldPath: ctx.fieldPath,
				RulePath:  ctx.rulePathPrefix + listName + "[" + strconv.Itoa(i) + "]",
				Message:   message,
				ForKey:    ctx.forKey,
			})
		}
	}
	return nil
}

// evalRuleField evaluates each (predefined).cel rule of one rule field that
// is set on rulesMsg, reporting violations at rulePath.
func (o *Oracle) evalRuleField(
	out *[]Violation,
	ruleField *validateschema.RuleField,
	rulesMsg protoreflect.Message,
	val protoreflect.Value,
	ctx walkCtx,
	rulePath string,
) error {
	for ruleIndex := range ruleField.Rules {
		rule := &ruleField.Rules[ruleIndex]
		fired, message, err := o.evalPredefined(rule, ctx.rulesThisType, val, rulesMsg, ctx.now)
		if err != nil {
			return fmt.Errorf("eval predefined %q on %s: %w", rule.ID, ctx.fieldPath, err)
		}
		if fired {
			*out = append(*out, Violation{
				RuleID:    rule.ID,
				FieldPath: ctx.fieldPath,
				RulePath:  rulePath,
				Message:   message,
				ForKey:    ctx.forKey,
			})
		}
	}
	return nil
}

// evalExtensionRules evaluates the predefined rules that are defined as
// extensions of the *Rules message and set on rulesMsg. Their rule paths
// name the extension in brackets, e.g. "float.[pkg.abs_range]".
func (o *Oracle) evalExtensionRules(
	out *[]Violation,
	rulesMessage *validateschema.RulesMessage,
	rulesMsg protoreflect.Message,
	val protoreflect.Value,
	ctx walkCtx,
	rulePathPrefix string,
) error {
	if len(rulesMsg.GetUnknown()) > 0 {
		return fmt.Errorf("%s on %s has unknown fields; register the files that define its predefined rule extensions",
			rulesMsg.Descriptor().FullName(), ctx.fieldPath)
	}
	var extensions []protoreflect.FieldDescriptor
	rulesMsg.Range(func(field protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if field.IsExtension() {
			extensions = append(extensions, field)
		}
		return true
	})
	slices.SortFunc(extensions, func(left, right protoreflect.FieldDescriptor) int {
		return int(left.Number()) - int(right.Number())
	})
	for _, extension := range extensions {
		ruleField := &validateschema.RuleField{
			Parent:      rulesMessage,
			Desc:        extension,
			RuleCELType: celenv.ProtoFieldToType(extension, true, false),
		}
		predefined, _ := proto.GetExtension(extension.Options(), validate.E_Predefined).(*validate.PredefinedRules)
		for index, celRule := range predefined.GetCel() {
			ruleField.Rules = append(ruleField.Rules, validateschema.Rule{
				Parent:     ruleField,
				Index:      index,
				ID:         celRule.GetId(),
				Message:    celRule.GetMessage(),
				Expression: celRule.GetExpression(),
			})
		}
		rulePath := rulePathPrefix + "[" + string(extension.FullName()) + "]"
		if err := o.evalRuleField(out, ruleField, rulesMsg, val, ctx, rulePath); err != nil {
			return err
		}
	}
	return nil
}

// noCELViolations evaluates the type-specific rules that validate.proto
// leaves to runtimes: enum.defined_only, any.in, and any.not_in.
func noCELViolations(
	rulesMsg protoreflect.Message,
	typeName string,
	element protoreflect.FieldDescriptor,
	val protoreflect.Value,
	ctx walkCtx,
) []Violation {
	violation := func(ruleName, message string) Violation {
		ruleID := typeName + "." + ruleName
		return Violation{
			RuleID:    ruleID,
			FieldPath: ctx.fieldPath,
			RulePath:  ctx.rulePathPrefix + ruleID,
			Message:   message,
			ForKey:    ctx.forKey,
		}
	}
	var out []Violation
	switch rules := rulesMsg.Interface().(type) {
	case *validate.EnumRules:
		if rules.GetDefinedOnly() && element.Enum().Values().ByNumber(val.Enum()) == nil {
			out = append(out, violation("defined_only", messageDefinedOnly))
		}
	case *validate.AnyRules:
		typeURL := val.Message().Get(val.Message().Descriptor().Fields().ByName("type_url")).String()
		if len(rules.GetIn()) > 0 && !slices.Contains(rules.GetIn(), typeURL) {
			out = append(out, violation("in", messageAnyIn))
		}
		if slices.Contains(rules.GetNotIn(), typeURL) {
			out = append(out, violation("not_in", messageAnyNotIn))
		}
	}
	return out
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

// expressionsToRules converts cel_expression entries to rules the way
// runtimes do: the expression is also the rule's ID, and there is no message.
func expressionsToRules(expressions []string) []*validate.Rule {
	rules := make([]*validate.Rule, 0, len(expressions))
	for _, expression := range expressions {
		rules = append(rules, &validate.Rule{Id: proto.String(expression), Expression: proto.String(expression)})
	}
	return rules
}

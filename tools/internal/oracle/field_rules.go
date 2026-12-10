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
func (w *walker) evalLeafRules(
	fieldRules *validate.FieldRules,
	element protoreflect.FieldDescriptor,
	val protoreflect.Value,
	ctx walkCtx,
) error {
	if err := w.evalFieldCEL("cel_expression", expressionsToRules(fieldRules.GetCelExpression()), val, ctx); err != nil {
		return err
	}
	if err := w.evalFieldCEL("cel", fieldRules.GetCel(), val, ctx); err != nil {
		return err
	}
	rules, ok := w.oracle.setTypeRules(fieldRules)
	if !ok || rules.schema == nil {
		return nil
	}
	rulePathPrefix := ctx.rulePathPrefix + string(rules.field.Name()) + "."
	for _, ruleField := range setRuleFields(rules) {
		rulePath := rulePathPrefix + rulePathName(ruleField.Desc)
		if err := w.evalRuleField(ruleField, rules.msg, val, ctx, rulePath); err != nil {
			return err
		}
	}
	w.out = append(w.out, noCELViolations(rules.msg, string(rules.field.Name()), element, val, ctx)...)
	return nil
}

type typeRules struct {
	field protoreflect.FieldDescriptor // the oneof member, such as `string`
	msg   protoreflect.Message
	// schema is nil when validate.proto doesn't define the message.
	schema *validateschema.RulesMessage
}

func (o *Oracle) setTypeRules(fieldRules *validate.FieldRules) (typeRules, bool) {
	if fieldRules == nil {
		return typeRules{}, false
	}
	fieldRulesReflect := fieldRules.ProtoReflect()
	field := fieldRulesReflect.WhichOneof(fieldRulesReflect.Descriptor().Oneofs().ByName("type"))
	if field == nil {
		return typeRules{}, false
	}
	return typeRules{
		field:  field,
		msg:    fieldRulesReflect.Get(field).Message(),
		schema: o.schema.RulesMessageByDesc[field.Message().FullName()],
	}, true
}

// setRuleFields returns the rule fields set on rules.msg: standard fields in
// schema order, then predefined rule extensions in field number order.
func setRuleFields(rules typeRules) []*validateschema.RuleField {
	var ruleFields []*validateschema.RuleField
	for _, ruleField := range rules.schema.Fields {
		if rules.msg.Has(ruleField.Desc) {
			ruleFields = append(ruleFields, ruleField)
		}
	}
	return append(ruleFields, extensionRuleFields(rules.schema, rules.msg)...)
}

// rulePathName names a rule field in a rule path. Extensions are bracketed,
// as in "float.[pkg.abs_range]".
func rulePathName(field protoreflect.FieldDescriptor) string {
	if field.IsExtension() {
		return "[" + string(field.FullName()) + "]"
	}
	return string(field.Name())
}

// evalFieldCEL evaluates a field's cel or cel_expression rules. listName is
// the FieldRules field they come from, which starts their rule paths.
func (w *walker) evalFieldCEL(listName string, rules []*validate.Rule, val protoreflect.Value, ctx walkCtx) error {
	for i, celRule := range rules {
		fired, message, err := w.evalUserCEL(celRule, ctx.thisType, val)
		if err != nil {
			return fmt.Errorf("eval field CEL %q on %s: %w", celRule.GetId(), ctx.fieldPath, err)
		}
		if fired {
			w.out = append(w.out, Violation{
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
func (w *walker) evalRuleField(
	ruleField *validateschema.RuleField,
	rulesMsg protoreflect.Message,
	val protoreflect.Value,
	ctx walkCtx,
	rulePath string,
) error {
	for ruleIndex := range ruleField.Rules {
		rule := &ruleField.Rules[ruleIndex]
		fired, message, err := w.evalPredefined(rule, ctx.rulesThisType, val, rulesMsg)
		if err != nil {
			return fmt.Errorf("eval predefined %q on %s: %w", rule.ID, ctx.fieldPath, err)
		}
		if fired {
			w.out = append(w.out, Violation{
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

// extensionRuleFields returns the predefined rule extensions set on rulesMsg,
// in field number order, as rule fields of rulesMessage.
func extensionRuleFields(
	rulesMessage *validateschema.RulesMessage,
	rulesMsg protoreflect.Message,
) []*validateschema.RuleField {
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
	ruleFields := make([]*validateschema.RuleField, 0, len(extensions))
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
		ruleFields = append(ruleFields, ruleField)
	}
	return ruleFields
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

// expressionsToRules converts cel_expression entries to rules the way
// runtimes do: the expression is also the rule's ID, and there is no message.
func expressionsToRules(expressions []string) []*validate.Rule {
	rules := make([]*validate.Rule, 0, len(expressions))
	for _, expression := range expressions {
		rules = append(rules, &validate.Rule{Id: proto.String(expression), Expression: proto.String(expression)})
	}
	return rules
}

func celRules(expressions []string, rules []*validate.Rule) []*validate.Rule {
	return append(expressionsToRules(expressions), rules...)
}

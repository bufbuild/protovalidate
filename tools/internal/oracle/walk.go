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
	"slices"
	"strconv"
	"strings"
	"time"

	"cel.dev/cel-go/cel"
	"github.com/bufbuild/protovalidate/tools/internal/celenv"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Violation is everything the walker observed about a firing rule. It mirrors
// what runtimes emit on the wire (validate.Violation), modulo only the fields
// downstream consumers need.
type Violation struct {
	RuleID    string
	FieldPath string
	RulePath  string
	Message   string
	ForKey    bool
}

// ErrMessageRequired is returned by Violations when called with a nil host.
var ErrMessageRequired = errors.New("oracle: host message is required")

// Violations returns every violation a protovalidate runtime reports for
// msg, sorted for stable output. It evaluates:
//   - Message-level CEL (cel and cel_expression), message.oneof, and
//     required oneofs.
//   - Field-level CEL, required, and the standard and predefined rules of
//     the field's *Rules type, including rules defined as extensions.
//   - Rules under repeated.items, map.keys, and map.values.
//   - Every set submessage, list item, and map value of message type,
//     recursively.
//
// It honors field presence and the `ignore` option. The rules that have no
// CEL (required, enum.defined_only, any.in, any.not_in, and the oneof rules)
// are evaluated natively, with the messages protovalidate-go reports.
func (o *Oracle) Violations(msg proto.Message) ([]Violation, error) {
	return o.ViolationsAt(msg, o.now())
}

// ViolationsAt is Violations with the CEL `now` variable bound to now
// instead of the current time.
func (o *Oracle) ViolationsAt(msg proto.Message, now time.Time) ([]Violation, error) {
	if msg == nil {
		return nil, ErrMessageRequired
	}
	var out []Violation
	if err := o.walkMessage(&out, msg.ProtoReflect(), "", now); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(left, right Violation) int {
		compare := strings.Compare(left.FieldPath, right.FieldPath)
		if compare != 0 {
			return compare
		}
		compare = strings.Compare(left.RulePath, right.RulePath)
		if compare != 0 {
			return compare
		}
		return strings.Compare(left.RuleID, right.RuleID)
	})
	return out, nil
}

// walkCtx threads the per-recursion-level context through the field walk.
type walkCtx struct {
	fieldPath      string    // path to `this`, e.g. "val", "val[0]", "val[\"k\"]"
	rulePathPrefix string    // "" or "repeated.items."/"map.keys."/"map.values."
	thisType       *cel.Type // `this` for user CEL
	rulesThisType  *cel.Type // `this` for standard and predefined rules, generic like runtimes bind it
	forKey         bool      // ForKey on emitted violations (true under map.keys)
	forItems       bool      // `this` is a list item, though the descriptor is the list field's
	now            time.Time // CEL `now`, fixed for one Violations call
}

// walkMessage appends the violations of msg, which sits at fieldPath ("" for
// the host message).
func (o *Oracle) walkMessage(out *[]Violation, msg protoreflect.Message, fieldPath string, now time.Time) error {
	desc := msg.Descriptor()
	msgRules, _ := proto.GetExtension(desc.Options(), validate.E_Message).(*validate.MessageRules)
	if err := o.evalMessageCEL(out, msgRules, msg, fieldPath, now); err != nil {
		return err
	}
	*out = append(*out, messageOneofViolations(msgRules, msg, fieldPath)...)
	*out = append(*out, requiredOneofViolations(msg, fieldPath)...)

	oneofFields := map[string]bool{}
	for _, oneofRule := range msgRules.GetOneof() {
		for _, name := range oneofRule.GetFields() {
			oneofFields[name] = true
		}
	}
	fields := desc.Fields()
	for i := range fields.Len() {
		fieldDescriptor := fields.Get(i)
		fieldRules, _ := proto.GetExtension(fieldDescriptor.Options(), validate.E_Field).(*validate.FieldRules)
		ignore := fieldRules.GetIgnore()
		if fieldRules.GetIgnore() == validate.Ignore_IGNORE_UNSPECIFIED && oneofFields[string(fieldDescriptor.Name())] {
			// Fields named in a message-level oneof rule default to
			// IGNORE_IF_ZERO_VALUE, per MessageRules.oneof in validate.proto.
			ignore = validate.Ignore_IGNORE_IF_ZERO_VALUE
		}
		if ignore == validate.Ignore_IGNORE_ALWAYS {
			continue
		}
		path := joinFieldPath(fieldPath, string(fieldDescriptor.Name()))
		if fieldRules.GetRequired() && !msg.Has(fieldDescriptor) {
			*out = append(*out, Violation{
				RuleID:    "required",
				FieldPath: path,
				RulePath:  "required",
				Message:   messageRequired,
			})
			continue
		}
		if (fieldDescriptor.HasPresence() || ignore == validate.Ignore_IGNORE_IF_ZERO_VALUE) && !msg.Has(fieldDescriptor) {
			continue
		}
		ctx := walkCtx{
			fieldPath:     path,
			thisType:      celenv.ProtoFieldToType(fieldDescriptor, false, false),
			rulesThisType: celenv.ProtoFieldToType(fieldDescriptor, true, false),
			now:           now,
		}
		if err := o.evalField(out, fieldRules, fieldDescriptor, msg.Get(fieldDescriptor), ctx); err != nil {
			return err
		}
	}
	return nil
}

// evalMessageCEL evaluates the host's cel_expression and cel rules.
func (o *Oracle) evalMessageCEL(
	out *[]Violation,
	msgRules *validate.MessageRules,
	msg protoreflect.Message,
	fieldPath string,
	now time.Time,
) error {
	celRules := expressionsToRules(msgRules.GetCelExpression())
	celRules = append(celRules, msgRules.GetCel()...)
	for _, celRule := range celRules {
		fired, message, err := o.evalUserMessageCEL(celRule.GetExpression(), celRule.GetMessage(), msg, now)
		if err != nil {
			return fmt.Errorf("eval message-level CEL %q on %s: %w",
				celRule.GetId(), msg.Descriptor().FullName(), err)
		}
		if fired {
			*out = append(*out, Violation{RuleID: celRule.GetId(), FieldPath: fieldPath, Message: message})
		}
	}
	return nil
}

// messageOneofViolations evaluates each message.oneof rule on msg.
func messageOneofViolations(msgRules *validate.MessageRules, msg protoreflect.Message, fieldPath string) []Violation {
	var out []Violation
	for _, oneofRule := range msgRules.GetOneof() {
		set := 0
		for _, name := range oneofRule.GetFields() {
			if field := msg.Descriptor().Fields().ByName(protoreflect.Name(name)); field != nil && msg.Has(field) {
				set++
			}
		}
		names := strings.Join(oneofRule.GetFields(), ", ")
		switch {
		case set > 1:
			out = append(out, Violation{
				RuleID:    "message.oneof",
				FieldPath: fieldPath,
				Message:   fmt.Sprintf("only one of %s can be set", names),
			})
		case set == 0 && oneofRule.GetRequired():
			out = append(out, Violation{
				RuleID:    "message.oneof",
				FieldPath: fieldPath,
				Message:   fmt.Sprintf("one of %s must be set", names),
			})
		}
	}
	return out
}

// requiredOneofViolations reports each oneof of msg with
// (buf.validate.oneof).required set and no member set.
func requiredOneofViolations(msg protoreflect.Message, fieldPath string) []Violation {
	var out []Violation
	oneofs := msg.Descriptor().Oneofs()
	for i := range oneofs.Len() {
		oneof := oneofs.Get(i)
		oneofRules, _ := proto.GetExtension(oneof.Options(), validate.E_Oneof).(*validate.OneofRules)
		if !oneofRules.GetRequired() || msg.WhichOneof(oneof) != nil {
			continue
		}
		out = append(out, Violation{
			RuleID:    "required",
			FieldPath: joinFieldPath(fieldPath, string(oneof.Name())),
			Message:   messageOneofRequired,
		})
	}
	return out
}

// evalField evaluates fieldRules (nil when the field has none) on a set
// field's value, then its list items, map entries, or submessage.
func (o *Oracle) evalField(
	out *[]Violation,
	fieldRules *validate.FieldRules,
	fieldDescriptor protoreflect.FieldDescriptor,
	val protoreflect.Value,
	ctx walkCtx,
) error {
	if fieldRules != nil {
		if err := o.evalLeafRules(out, fieldRules, fieldDescriptor, val, ctx); err != nil {
			return err
		}
	}
	switch {
	case fieldDescriptor.IsList():
		return o.walkListItems(out, fieldRules.GetRepeated().GetItems(), fieldDescriptor, val.List(), ctx)
	case fieldDescriptor.IsMap():
		return o.walkMapEntries(out, fieldRules.GetMap(), fieldDescriptor, val.Map(), ctx)
	case isMessage(fieldDescriptor):
		return o.walkMessage(out, val.Message(), ctx.fieldPath, ctx.now)
	}
	return nil
}

// evalElement evaluates the rules for one list item, map key, or map value
// (nil when there are none), then the element itself if it is a message.
// element describes the element's type.
func (o *Oracle) evalElement(
	out *[]Violation,
	rules *validate.FieldRules,
	element protoreflect.FieldDescriptor,
	val protoreflect.Value,
	ctx walkCtx,
) error {
	if ignoreElement(rules, val, element) {
		return nil
	}
	if rules != nil {
		if err := o.evalLeafRules(out, rules, element, val, ctx); err != nil {
			return err
		}
	}
	if isMessage(element) {
		return o.walkMessage(out, val.Message(), ctx.fieldPath, ctx.now)
	}
	return nil
}

// walkListItems evaluates the items rules and each message item.
func (o *Oracle) walkListItems(
	out *[]Violation,
	itemsRules *validate.FieldRules,
	fieldDescriptor protoreflect.FieldDescriptor,
	list protoreflect.List,
	ctx walkCtx,
) error {
	if itemsRules == nil && !isMessage(fieldDescriptor) {
		return nil
	}
	itemThisType := celenv.ProtoFieldToType(fieldDescriptor, false, true)
	for i := range list.Len() {
		itemCtx := walkCtx{
			fieldPath:      ctx.fieldPath + "[" + strconv.Itoa(i) + "]",
			rulePathPrefix: ctx.rulePathPrefix + "repeated.items.",
			thisType:       itemThisType,
			rulesThisType:  itemThisType,
			forItems:       true,
			now:            ctx.now,
		}
		if err := o.evalElement(out, itemsRules, fieldDescriptor, list.Get(i), itemCtx); err != nil {
			return err
		}
	}
	return nil
}

// walkMapEntries evaluates the keys and values rules and each message value,
// in key order.
func (o *Oracle) walkMapEntries(
	out *[]Violation,
	mapRules *validate.MapRules,
	fieldDescriptor protoreflect.FieldDescriptor,
	mapValue protoreflect.Map,
	ctx walkCtx,
) error {
	keysRules := mapRules.GetKeys()
	valuesRules := mapRules.GetValues()
	keyDesc := fieldDescriptor.MapKey()
	valueDesc := fieldDescriptor.MapValue()
	if keysRules == nil && valuesRules == nil && !isMessage(valueDesc) {
		return nil
	}
	keyThisType := celenv.ProtoFieldToType(keyDesc, false, true)
	valueThisType := celenv.ProtoFieldToType(valueDesc, false, true)

	type entry struct {
		key   protoreflect.MapKey
		value protoreflect.Value
	}
	var entries []entry
	mapValue.Range(func(key protoreflect.MapKey, value protoreflect.Value) bool {
		entries = append(entries, entry{key: key, value: value})
		return true
	})
	slices.SortFunc(entries, func(left, right entry) int {
		return strings.Compare(formatMapKey(left.key, keyDesc.Kind()), formatMapKey(right.key, keyDesc.Kind()))
	})

	for _, singleEntry := range entries {
		entryPath := ctx.fieldPath + "[" + formatMapKey(singleEntry.key, keyDesc.Kind()) + "]"
		if keysRules != nil {
			keyCtx := walkCtx{
				fieldPath:      entryPath,
				rulePathPrefix: ctx.rulePathPrefix + "map.keys.",
				thisType:       keyThisType,
				rulesThisType:  keyThisType,
				forKey:         true,
				now:            ctx.now,
			}
			keyVal := protoreflect.ValueOf(singleEntry.key.Interface())
			if err := o.evalElement(out, keysRules, keyDesc, keyVal, keyCtx); err != nil {
				return err
			}
		}
		valueCtx := walkCtx{
			fieldPath:      entryPath,
			rulePathPrefix: ctx.rulePathPrefix + "map.values.",
			thisType:       valueThisType,
			rulesThisType:  valueThisType,
			now:            ctx.now,
		}
		if err := o.evalElement(out, valuesRules, valueDesc, singleEntry.value, valueCtx); err != nil {
			return err
		}
	}
	return nil
}

// ignoreElement reports whether a runtime skips one list item, map key, or
// map value, including its submessage. element describes the element's type.
func ignoreElement(rules *validate.FieldRules, val protoreflect.Value, element protoreflect.FieldDescriptor) bool {
	switch rules.GetIgnore() {
	case validate.Ignore_IGNORE_ALWAYS:
		return true
	case validate.Ignore_IGNORE_IF_ZERO_VALUE:
		return isZeroValue(val, element)
	default:
		return false
	}
}

// isZeroValue reports whether val is the zero value for element's kind, as
// defined by the IGNORE_IF_ZERO_VALUE documentation in validate.proto.
func isZeroValue(val protoreflect.Value, element protoreflect.FieldDescriptor) bool {
	switch element.Kind() {
	case protoreflect.BoolKind:
		return !val.Bool()
	case protoreflect.StringKind:
		return val.String() == ""
	case protoreflect.BytesKind:
		return len(val.Bytes()) == 0
	case protoreflect.EnumKind:
		return val.Enum() == element.Enum().Values().Get(0).Number()
	case protoreflect.Int32Kind, protoreflect.Int64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return val.Int() == 0
	case protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return val.Uint() == 0
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return val.Float() == 0
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return proto.Size(val.Message().Interface()) == 0
	default:
		return false
	}
}

func isMessage(field protoreflect.FieldDescriptor) bool {
	return field.Kind() == protoreflect.MessageKind || field.Kind() == protoreflect.GroupKind
}

func joinFieldPath(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "." + name
}

// formatMapKey formats a map key the way runtimes do in field paths:
// strings are go-quoted, ints/uints/bools render in base-10 / true|false.
func formatMapKey(mapKey protoreflect.MapKey, kind protoreflect.Kind) string {
	switch kind { //nolint:exhaustive
	case protoreflect.StringKind:
		return strconv.Quote(mapKey.String())
	case protoreflect.BoolKind:
		return strconv.FormatBool(mapKey.Bool())
	case protoreflect.Int32Kind, protoreflect.Int64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return strconv.FormatInt(mapKey.Int(), 10)
	case protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return strconv.FormatUint(mapKey.Uint(), 10)
	default:
		return mapKey.String()
	}
}

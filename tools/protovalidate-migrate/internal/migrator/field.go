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

package migrator

import (
	"bytes"

	"github.com/bufbuild/protocompile/ast"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
)

type FieldVisitor struct {
	PrinterVisitor
}

func (v *FieldVisitor) VisitCompactOptionsNode(node *ast.CompactOptionsNode) error {
	buf := &bytes.Buffer{}
	prevW := v.w
	v.w = buf
	defer func() { v.w = prevW }()

	hasValues := false
	children := node.Children()
	var lastSep *ast.RuneNode

	for i, child := range children {
		switch childNode := child.(type) {
		case *ast.OptionNode:
			var prevComma *ast.RuneNode
			if hasValues {
				prevComma = lastSep
			}
			nextComma := children[i+1]
			ok, err := v.HandleOption(childNode, prevComma, nextComma)
			if err != nil {
				return err
			}
			hasValues = hasValues || ok
		case *ast.RuneNode:
			if childNode.Rune == ',' {
				lastSep = childNode
				continue
			}
			if err := v.PrintNodes(true, childNode); err != nil {
				return err
			}
		default:
			if err := v.PrintNodes(true, childNode); err != nil {
				return err
			}
		}
	}
	if hasValues {
		if _, err := prevW.Write(buf.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

func (v *FieldVisitor) HandleOption(
	node *ast.OptionNode,
	prevComma *ast.RuneNode,
	nextComma ast.Node,
) (wrote bool, err error) {
	name := node.Name.Parts[0]
	isPGV := name.Value() == "(validate.rules)"
	isPV := name.Value() == "(buf.validate.field)"
	needsComma := prevComma != nil

	if v.ShouldPrintOriginal(isPGV, isPV) {
		if needsComma {
			if err = v.printComma(true, prevComma); err != nil {
				return wrote, err
			}
		}
		if err = v.PrintNodes(true, node); err != nil {
			return wrote, err
		}
		wrote = true
		needsComma = true
	}

	if !v.ShouldPrintReplacement(isPGV) {
		return wrote, nil
	}

	nameParts, val, done := v.buildNameParts(node)
	if done {
		return wrote, nil
	}

	valMsg, ok := val.(*ast.MessageLiteralNode)
	if !ok {
		wrote = true
		if needsComma {
			if err = v.printComma(false, nextComma, prevComma); err != nil {
				return wrote, err
			}
		}
		if err = v.PrintNodes(!needsComma, append(nameParts, node.Equals)...); err != nil {
			return wrote, err
		}
		return wrote, v.PrintNodes(!needsComma, val)
	}

	// Rules lifted out of the literal belong to the rules containing it, so
	// `(validate.rules).repeated.items.any = {required: true}` lifts to
	// `(buf.validate.field).repeated.items.required`.
	parent := v.rawText(nameParts[len(nameParts)-1])
	liftPrefix := v.rawText(nameParts[:len(nameParts)-1]...)
	if len(nameParts) == 1 {
		liftPrefix = parent + "."
		if len(node.Name.Parts) > 1 {
			// `(validate.rules).message = {...}` lost its `message` element.
			// Lift its rules into options of their own: setting the whole
			// extension conflicts with any other rule set on the field.
			parent = "message"
		}
	}
	literal, err := renderMessageLiteral(v.PrinterVisitor, parent, valMsg)
	if err != nil {
		return wrote, err
	}
	if literal.isOmitted() {
		return wrote, nil
	}
	wrote = true

	if needsComma {
		if err = v.printComma(false, nextComma, prevComma); err != nil {
			return wrote, err
		}
	}

	if literal.isReplacedByLifted() {
		return wrote, literal.printLiftedInPlace(v.PrinterVisitor, !needsComma, node.Name.Parts[0], liftPrefix, node.Equals)
	}

	if err = v.PrintNodes(!needsComma, append(nameParts, node.Equals)...); err != nil {
		return wrote, err
	}
	if _, err = v.w.Write(literal.body); err != nil {
		return wrote, err
	}
	return wrote, literal.printLiftedAfter(v.PrinterVisitor, node.Name, liftPrefix, node.Equals)
}

func (v *FieldVisitor) printComma(printComments bool, commas ...ast.Node) error {
	for _, comma := range commas {
		if c, ok := comma.(*ast.RuneNode); ok && c != nil && c.Rune == ',' {
			return v.PrintNodes(printComments, c)
		}
	}
	_, err := v.w.Write([]byte(","))
	return err
}

func (v *FieldVisitor) buildNameParts(node *ast.OptionNode) (nameParts []ast.Node, value ast.Node, done bool) {
	value = node.Val
	nameParts = make([]ast.Node, 1, len(node.Name.Parts)*2+1)
	nameParts[0] = v.replaceNode(node.Name.Parts[0], "(buf.validate.field)")
	for i := range len(node.Name.Dots) {
		dot := node.Name.Dots[i]
		part := node.Name.Parts[i+1]
		switch part.Value() {
		case "no_sparse":
			// no_sparse has been removed
			return nil, nil, true
		case "message":
			// ignore message element
			continue
		case "ignore_empty":
			// moved up & renamed, drop the parent element from the path
			nameParts = append(nameParts[:len(nameParts)-2], dot, v.replaceNode(part, "ignore"))
			value = v.replaceNode(value, validate.Ignore_IGNORE_IF_ZERO_VALUE.String())
		case "required":
			switch node.Name.Parts[i].Value() {
			case "any", "timestamp", "duration":
				// removed, drop the WKT from the path
				nameParts = nameParts[:len(nameParts)-2]
			}
			nameParts = append(nameParts, dot, part)
		case "skip":
			// merged with ignore
			nameParts = append(nameParts, dot, v.replaceNode(part, "ignore"))
			value = v.replaceNode(value, validate.Ignore_IGNORE_ALWAYS.String())
		case "well_known_regex":
			nameParts = append(nameParts, dot, part)
			value = v.replaceKnownRegex(value)
		default:
			nameParts = append(nameParts, dot, part)
		}
	}
	return nameParts, value, false
}

// messageLiteral is a protoc-gen-validate message literal rewritten as
// protovalidate rules.
type messageLiteral struct {
	// body is the rewritten literal, including its braces.
	body []byte
	// hasItems reports whether body sets any rule.
	hasItems bool
	// keepEmpty reports whether the literal was empty in the source, such as
	// the zero google.protobuf.Duration in `gt {}`, and is printed as is.
	keepEmpty bool
	// liftedRules are rules protovalidate defines on the rules containing the
	// literal, such as `required` for google.protobuf.Any rules.
	liftedRules []liftedRule
}

// liftedRule is a rule moved out of a message literal into its parent.
type liftedRule struct {
	name  string
	value ast.Node
}

// renderMessageLiteral rewrites a message literal whose rules are of the
// parent type, without printing it.
func renderMessageLiteral(
	printer PrinterVisitor,
	parent string,
	valMsg *ast.MessageLiteralNode,
) (*messageLiteral, error) {
	body := &bytes.Buffer{}
	printer.w = body
	msgLitVisitor := &MessageLiteralVisitor{
		parent:         parent,
		PrinterVisitor: printer,
	}
	if err := ast.VisitChildren(valMsg, msgLitVisitor); err != nil {
		return nil, err
	}

	literal := &messageLiteral{
		body:     body.Bytes(),
		hasItems: msgLitVisitor.itemCount > 0,
		// Message rules are never a value, and are lifted out of the literal.
		keepEmpty: len(valMsg.Elements) == 0 && parent != "message",
	}
	if msgLitVisitor.requiredNeeded != nil {
		literal.liftedRules = append(literal.liftedRules, liftedRule{
			name:  "required",
			value: msgLitVisitor.requiredNeeded,
		})
	}
	ignore := msgLitVisitor.ignoreNeeded
	if ignore == nil && msgLitVisitor.acceptsEmptyHeaderName() {
		// protoc-gen-validate's non-strict header name pattern accepts an
		// empty string, and protovalidate always rejects one.
		ignore = printer.replaceNode(msgLitVisitor.headerNameRegex, validate.Ignore_IGNORE_IF_ZERO_VALUE.String())
	}
	if ignore != nil {
		literal.liftedRules = append(literal.liftedRules, liftedRule{
			name:  "ignore",
			value: ignore,
		})
	}
	return literal, nil
}

// isOmitted reports whether the literal is left with nothing to print, after
// dropping rules protovalidate doesn't have and lifting the rest out.
func (l *messageLiteral) isOmitted() bool {
	return !l.hasItems && !l.keepEmpty && len(l.liftedRules) == 0
}

// isReplacedByLifted reports whether the lifted rules print in place of the
// literal, because none of its own rules are left. An empty literal sets no
// rules, but still requires the field to be of the literal's type, such as
// google.protobuf.Any.
func (l *messageLiteral) isReplacedByLifted() bool {
	return !l.hasItems && !l.keepEmpty && len(l.liftedRules) > 0
}

// printLiftedAfter prints the lifted rules after the printed literal, each
// prefixed by a comma.
func (l *messageLiteral) printLiftedAfter(
	printer PrinterVisitor,
	lead ast.Node,
	prefix string,
	equals *ast.RuneNode,
) error {
	for _, rule := range l.liftedRules {
		if err := printer.PrintNodes(false, printer.replaceNode(lead, ", "+prefix+rule.name)); err != nil {
			return err
		}
		if err := printer.printRule(equals, rule.value); err != nil {
			return err
		}
	}
	return nil
}

// printLiftedInPlace prints the lifted rules in place of a literal that has
// none left of its own, the first taking the leading whitespace of lead.
func (l *messageLiteral) printLiftedInPlace(
	printer PrinterVisitor,
	printComments bool,
	lead ast.Node,
	prefix string,
	equals *ast.RuneNode,
) error {
	for i, rule := range l.liftedRules {
		if i == 0 {
			if err := printer.PrintNodes(printComments, printer.replaceNode(lead, prefix+rule.name)); err != nil {
				return err
			}
		} else if _, err := printer.w.Write([]byte(", " + prefix + rule.name)); err != nil {
			return err
		}
		if err := printer.printRule(equals, rule.value); err != nil {
			return err
		}
	}
	return nil
}

type MessageLiteralVisitor struct {
	parent         string
	wroteItem      bool
	itemCount      int
	requiredNeeded ast.ValueNode
	ignoreNeeded   ast.Node
	PrinterVisitor

	// String rules that decide whether an empty string passes, only tracked
	// when parent is "string".
	headerNameRegex  ast.ValueNode
	notStrict        bool
	rejectsEmptyRule bool
}

func (v *MessageLiteralVisitor) VisitMessageFieldNode(node *ast.MessageFieldNode) error {
	v.wroteItem = true
	var (
		name  ast.Node = node.Name
		value ast.Node = node.Val
	)
	if v.parent == "string" {
		v.recordStringRule(node.Name.Value(), node.Val)
	}
	switch node.Name.Value() {
	case "message":
		// flatten message field into parent
		if msg, ok := node.Val.(*ast.MessageLiteralNode); ok {
			return ast.VisitChildren(&unwrappedMessageLiteral{MessageLiteralNode: msg}, v)
		}
		v.wroteItem = false
		return nil
	case "skip":
		if val, ok := node.Val.Value().(ast.Identifier); ok && val != "true" {
			v.wroteItem = false
			return nil
		}
		value = v.replaceNode(node.Val, validate.Ignore_IGNORE_ALWAYS.String())
		if v.parent != "items" && v.parent != "keys" && v.parent != "values" {
			// need to lift if it's not an element rule
			v.wroteItem = false
			v.ignoreNeeded = value
			return nil
		}
		name = v.replaceNode(name, "ignore")
	case "ignore_empty":
		if val, ok := node.Val.Value().(ast.Identifier); ok && val == "true" {
			v.ignoreNeeded = v.replaceNode(node.Val, validate.Ignore_IGNORE_IF_ZERO_VALUE.String())
		}
		v.wroteItem = false
		return nil
	case "required":
		switch v.parent {
		case "any", "timestamp", "duration", "message":
			v.requiredNeeded = node.Val
			v.wroteItem = false
			return nil
		}
		v.itemCount++
		return v.PrintNodes(false, node)
	case "no_sparse":
		v.wroteItem = false
		return nil
	case "well_known_regex":
		value = v.replaceKnownRegex(node.Val)
	}

	if msg, ok := value.(*ast.MessageLiteralNode); ok {
		return v.printNestedLiteral(node, msg)
	}

	nodes := []ast.Node{name}
	if node.Sep != nil {
		nodes = append(nodes, node.Sep)
	}
	v.itemCount++
	return v.PrintNodes(false, append(nodes, value)...)
}

// printNestedLiteral prints a field of the literal whose value is itself a
// message literal.
func (v *MessageLiteralVisitor) printNestedLiteral(node *ast.MessageFieldNode, msg *ast.MessageLiteralNode) error {
	literal, err := renderMessageLiteral(v.PrinterVisitor, node.Name.Value(), msg)
	if err != nil {
		return err
	}
	if literal.isOmitted() {
		v.wroteItem = false
		return nil
	}
	v.itemCount++
	if literal.isReplacedByLifted() {
		return literal.printLiftedInPlace(v.PrinterVisitor, false, node.Name, "", node.Sep)
	}

	nodes := []ast.Node{node.Name}
	if node.Sep != nil {
		nodes = append(nodes, node.Sep)
	}
	if err := v.PrintNodes(false, nodes...); err != nil {
		return err
	}
	if _, err := v.w.Write(literal.body); err != nil {
		return err
	}
	return literal.printLiftedAfter(v.PrinterVisitor, node.Name, "", node.Sep)
}

// recordStringRule notes the string rules that decide whether
// protoc-gen-validate accepts an empty string for a non-strict header name.
func (v *MessageLiteralVisitor) recordStringRule(name string, value ast.ValueNode) {
	switch name {
	case "well_known_regex":
		if isKnownRegexHeaderName(value) {
			v.headerNameRegex = value
		}
	case "strict":
		if strict, ok := value.Value().(ast.Identifier); ok && strict == "false" {
			v.notStrict = true
		}
	case "max_len", "max_bytes", "ignore_empty":
		// An empty string passes these.
	default:
		v.rejectsEmptyRule = true
	}
}

// acceptsEmptyHeaderName reports whether the literal holds a non-strict header
// name rule, and no other rule that protoc-gen-validate fails an empty string
// for.
func (v *MessageLiteralVisitor) acceptsEmptyHeaderName() bool {
	return v.headerNameRegex != nil && v.notStrict && !v.rejectsEmptyRule
}

func (v *MessageLiteralVisitor) VisitRuneNode(node *ast.RuneNode) error {
	switch node.Rune {
	case ',', ';':
		if !v.wroteItem {
			return nil
		}
		fallthrough
	default:
		v.wroteItem = false
		return v.PrintNodes(true, node)
	}
}

// isKnownRegexHeaderName reports whether a well_known_regex value is
// HTTP_HEADER_NAME, by name or by number.
func isKnownRegexHeaderName(value ast.ValueNode) bool {
	switch knownRegex := value.Value().(type) {
	case ast.Identifier:
		return knownRegex == "HTTP_HEADER_NAME"
	case uint64:
		return knownRegex == uint64(validate.KnownRegex_KNOWN_REGEX_HTTP_HEADER_NAME)
	default:
		return false
	}
}

// protovalidateKnownRegex returns the protovalidate name of a
// protoc-gen-validate KnownRegex value. The numbers are the same, but
// protovalidate prefixes each name with KNOWN_REGEX_.
func protovalidateKnownRegex(pgvName string) (string, bool) {
	switch pgvName {
	case "UNKNOWN":
		return validate.KnownRegex_KNOWN_REGEX_UNSPECIFIED.String(), true
	case "HTTP_HEADER_NAME":
		return validate.KnownRegex_KNOWN_REGEX_HTTP_HEADER_NAME.String(), true
	case "HTTP_HEADER_VALUE":
		return validate.KnownRegex_KNOWN_REGEX_HTTP_HEADER_VALUE.String(), true
	default:
		return "", false
	}
}

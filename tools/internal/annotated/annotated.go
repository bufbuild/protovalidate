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

package annotated

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Case is one test case declared with the buf.validate.conformance.test_cases
// option, with its suite resolved and its value unmarshaled.
type Case struct {
	// Host is the message the test_cases option is set on.
	Host protoreflect.MessageDescriptor
	// Index is the case's position in the host's cases list.
	Index int
	// Suite is the conformance suite the case belongs to.
	Suite string
	// Spec is the case as declared.
	Spec *conformancepb.Case
	// Value is Spec's text or value as an instance of Host.
	Value proto.Message
}

// Location identifies the case in error messages.
func (c *Case) Location() string {
	return location(c.Host, c.Index, c.Spec.GetName())
}

// ValueAt returns the value to validate when the current time is now. For a
// case with relative_to_now set, it is a copy of Value with now added to
// every google.protobuf.Timestamp. Otherwise it is Value itself.
func (c *Case) ValueAt(now time.Time) proto.Message {
	if !c.Spec.GetRelativeToNow() {
		return c.Value
	}
	shifted := proto.CloneOf(c.Value)
	shiftTimestamps(shifted.ProtoReflect(), now)
	return shifted
}

// Violations returns the oracle's violations for the case's value. A case
// with relative_to_now set is evaluated unshifted, with the Unix epoch as
// the current time, so the result never depends on the clock.
func (c *Case) Violations(oracleInstance *oracle.Oracle) ([]oracle.Violation, error) {
	if c.Spec.GetRelativeToNow() {
		return oracleInstance.ViolationsAt(c.Value, time.Unix(0, 0).UTC())
	}
	return oracleInstance.Violations(c.Value)
}

// Load returns every valid test case declared in the global registry, in a
// deterministic order, and an error for each case that is declared
// incorrectly. Invalid cases are left out of the returned cases.
func Load() ([]*Case, []error) {
	var cases []*Case
	var problems []error
	seen := map[string]bool{}
	for _, host := range CollectMessageDescriptors() {
		testCases, ok := proto.GetExtension(host.Options(), conformancepb.E_TestCases).(*conformancepb.TestCases)
		if !ok || testCases == nil {
			continue
		}
		fileSuite, _ := proto.GetExtension(host.ParentFile().Options(), conformancepb.E_Suite).(string)
		hostCases, hostProblems := loadHost(host, testCases, fileSuite, seen)
		cases = append(cases, hostCases...)
		problems = append(problems, hostProblems...)
	}
	return cases, problems
}

// UnregisteredFiles returns the .proto files under root, relative to it, that
// set the test_cases option but aren't linked into the running binary, so
// their cases would be skipped without any error.
func UnregisteredFiles(root string) ([]string, error) {
	var unregistered []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".proto" {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(content, []byte("(buf.validate.conformance.test_cases)")) {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if _, err := protoregistry.GlobalFiles.FindFileByPath(relative); err != nil {
			unregistered = append(unregistered, relative)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("find files with test cases: %w", err)
	}
	return unregistered, nil
}

// CollectMessageDescriptors returns every message descriptor in the global
// registry that carries a TestCases option, in deterministic order.
func CollectMessageDescriptors() []protoreflect.MessageDescriptor {
	var messageDescriptors []protoreflect.MessageDescriptor
	protoregistry.GlobalFiles.RangeFiles(func(file protoreflect.FileDescriptor) bool {
		visitMessages(file.Messages(), func(msg protoreflect.MessageDescriptor) {
			if proto.HasExtension(msg.Options(), conformancepb.E_TestCases) {
				messageDescriptors = append(messageDescriptors, msg)
			}
		})
		return true
	})
	slices.SortFunc(messageDescriptors, func(h1, h2 protoreflect.MessageDescriptor) int {
		return strings.Compare(string(h1.FullName()), string(h2.FullName()))
	})
	return messageDescriptors
}

// loadHost validates and unmarshals the cases declared on one host message.
// fileSuite is the host file's suite option. seen holds the suite and name
// of every case loaded so far, so that duplicates across hosts are caught.
func loadHost(
	host protoreflect.MessageDescriptor,
	testCases *conformancepb.TestCases,
	fileSuite string,
	seen map[string]bool,
) ([]*Case, []error) {
	suite := testCases.GetSuite()
	if suite == "" {
		suite = fileSuite
	}
	if suite == "" {
		return nil, []error{fmt.Errorf(
			"%s: no suite: set TestCases.suite or the file's (buf.validate.conformance.suite) option",
			host.FullName())}
	}
	var cases []*Case
	var problems []error
	for index, spec := range testCases.GetCases() {
		value, err := checkCase(host, spec)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", location(host, index, spec.GetName()), err))
			continue
		}
		key := suite + "\x00" + spec.GetName()
		if seen[key] {
			problems = append(problems, fmt.Errorf("%s: duplicate case name in suite %q",
				location(host, index, spec.GetName()), suite))
			continue
		}
		seen[key] = true
		cases = append(cases, &Case{Host: host, Index: index, Suite: suite, Spec: spec, Value: value})
	}
	return cases, problems
}

// checkCase validates one declared case and returns its unmarshaled value.
func checkCase(host protoreflect.MessageDescriptor, spec *conformancepb.Case) (proto.Message, error) {
	if spec.GetName() == "" {
		return nil, errors.New("name must not be empty")
	}
	switch expected := spec.GetExpected().(type) {
	case nil:
		return nil, errors.New("one of valid, violations, compilation_error, or runtime_error must be set")
	case *conformancepb.Case_Valid:
		if !expected.Valid {
			return nil, errors.New("valid must be true; use violations for a value that fails")
		}
	case *conformancepb.Case_Violations:
		if len(expected.Violations.GetViolations()) == 0 {
			return nil, errors.New("violations must list at least one violation; use valid for a value that passes")
		}
		for index, violation := range expected.Violations.GetViolations() {
			if violation.GetRuleId() == "" {
				return nil, fmt.Errorf("violations[%d]: rule_id must not be empty", index)
			}
		}
	}
	switch input := spec.GetInput().(type) {
	case *conformancepb.Case_Text:
		value := newHostMessage(host)
		if err := prototext.Unmarshal([]byte(input.Text), value); err != nil {
			return nil, fmt.Errorf("parse text: %w", err)
		}
		return value, nil
	case *conformancepb.Case_Value:
		value, err := input.Value.UnmarshalNew()
		if err != nil {
			return nil, fmt.Errorf("unmarshal value: %w", err)
		}
		if got := value.ProtoReflect().Descriptor().FullName(); got != host.FullName() {
			return nil, fmt.Errorf("value type %q does not match the host message", got)
		}
		return value, nil
	default:
		return nil, errors.New("one of text or value must be set")
	}
}

// newHostMessage returns an empty host message, of the generated type when
// one is registered so that text values match values unmarshaled from an Any.
func newHostMessage(host protoreflect.MessageDescriptor) proto.Message {
	if messageType, err := protoregistry.GlobalTypes.FindMessageByName(host.FullName()); err == nil {
		return messageType.New().Interface()
	}
	return dynamicpb.NewMessage(host)
}

func location(host protoreflect.MessageDescriptor, index int, name string) string {
	return fmt.Sprintf("%s cases[%d] %q", host.FullName(), index, name)
}

// visitMessages walks messages and any nested messages, calling visit for each.
func visitMessages(messages protoreflect.MessageDescriptors, visit func(protoreflect.MessageDescriptor)) {
	for i := range messages.Len() {
		message := messages.Get(i)
		visit(message)
		visitMessages(message.Messages(), visit)
	}
}

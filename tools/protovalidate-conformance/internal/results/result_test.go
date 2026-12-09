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

package results

import (
	"testing"

	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	"github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance/harness"
	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/proto"
)

func TestViolationsMatchInAnyOrder(t *testing.T) {
	t.Parallel()
	newViolations := func() (*validate.Violation, *validate.Violation) {
		keyViolation := &validate.Violation{
			RuleId: proto.String("string.min_len"),
			Field:  FieldPath(`m[""]`),
			Rule:   FieldPath("map.keys.string.min_len"),
			ForKey: proto.Bool(true),
		}
		valueViolation := &validate.Violation{
			RuleId: proto.String("string.min_len"),
			Field:  FieldPath(`m[""]`),
			Rule:   FieldPath("map.values.string.min_len"),
		}
		return keyViolation, valueViolation
	}
	wantKey, wantValue := newViolations()
	want := Violations(wantKey, wantValue)
	gotKey, gotValue := newViolations()
	got := FromProto(&harness.TestResult{Result: &harness.TestResult_ValidationError{
		ValidationError: &validate.Violations{Violations: []*validate.Violation{gotValue, gotKey}},
	}})
	assert.True(t, want.IsSuccessWith(got, &harness.ResultOptions{}))
	assert.False(t, want.IsSuccessWith(FromProto(&harness.TestResult{Result: &harness.TestResult_ValidationError{
		ValidationError: &validate.Violations{Violations: []*validate.Violation{gotValue}},
	}}), &harness.ResultOptions{}), "a missing violation fails")
}

func TestUnexpectedErrorNeverSucceeds(t *testing.T) {
	t.Parallel()
	want := UnexpectedError("annotated case load: %s", "bad annotation")
	assert.Equal(t, "unexpected error: annotated case load: bad annotation", want.String())
	for _, got := range []Result{
		Success(true),
		Success(false),
		CompilationError("bad rules"),
		RuntimeError("eval failed"),
		UnexpectedError("missing results on response"),
	} {
		assert.False(t, want.IsSuccessWith(got, &harness.ResultOptions{}), "actual %s", got)
	}
}

func TestViolationsAcceptAlternateMessages(t *testing.T) {
	t.Parallel()
	const (
		derivedMessage   = "must equal 1.2300000190734863"
		alternateMessage = "must equal 1.23"
		listMessage      = "must be in list [1, 2]"
	)
	// Declared out of sorted order, so the alternate has to follow its
	// violation when the violations are sorted.
	want := ViolationsWithAlternates(
		ExpectedViolation{
			Violation: &validate.Violation{
				RuleId:  proto.String("float.const"),
				Field:   FieldPath("val"),
				Message: proto.String(derivedMessage),
			},
			AlternateMessages: []string{alternateMessage},
		},
		ExpectedViolation{
			Violation: &validate.Violation{
				RuleId:  proto.String("double.in"),
				Field:   FieldPath("dval"),
				Message: proto.String(listMessage),
			},
		},
	)
	got := func(floatMessage, doubleMessage string) Result {
		return FromProto(&harness.TestResult{Result: &harness.TestResult_ValidationError{
			ValidationError: &validate.Violations{Violations: []*validate.Violation{
				{RuleId: proto.String("float.const"), Field: FieldPath("val"), Message: proto.String(floatMessage)},
				{RuleId: proto.String("double.in"), Field: FieldPath("dval"), Message: proto.String(doubleMessage)},
			}},
		}})
	}
	strict := &harness.ResultOptions{StrictMessage: true}
	assert.True(t, want.IsSuccessWith(got(derivedMessage, listMessage), strict), "the derived message")
	assert.True(t, want.IsSuccessWith(got(alternateMessage, listMessage), strict), "an alternate message")
	assert.False(t, want.IsSuccessWith(got("must equal 1.2", listMessage), strict), "another message")
	assert.False(t, want.IsSuccessWith(got(derivedMessage, alternateMessage), strict),
		"another violation's alternate message")
	assert.True(t, want.IsSuccessWith(got("must equal 1.2", listMessage), &harness.ResultOptions{}),
		"any message without strict_message")
	assert.Contains(t, want.String(), `alternate message: "must equal 1.23"`)

	wantedAlternateMessages := WantedAlternateMessages(want)
	assert.Len(t, wantedAlternateMessages, 2)
	assert.Empty(t, wantedAlternateMessages[0].GetMessages())
	assert.Equal(t, []string{alternateMessage}, wantedAlternateMessages[1].GetMessages())
	assert.Nil(t, WantedAlternateMessages(Violations(&validate.Violation{RuleId: proto.String("float.const")})))

	// Failure output is built from the case result, not the expected result.
	printed := wantedResult(&harness.CaseResult{
		Wanted:                  want.ToProto(),
		WantedAlternateMessages: wantedAlternateMessages,
	})
	assert.Equal(t, want.String(), printed.String())
}

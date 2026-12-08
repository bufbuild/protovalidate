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

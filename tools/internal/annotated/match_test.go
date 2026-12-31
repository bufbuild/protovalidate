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
	"testing"

	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestMatchViolations(t *testing.T) {
	t.Parallel()
	keyViolation := oracle.Violation{
		RuleID: "string.min_len", FieldPath: `m[""]`, RulePath: "map.keys.string.min_len", ForKey: true,
	}
	valueViolation := oracle.Violation{RuleID: "string.min_len", FieldPath: `m[""]`, RulePath: "map.values.string.min_len"}
	declared := &conformancepb.ExpectedViolation{RuleId: "string.min_len", FieldPath: proto.String(`m[""]`)}
	tests := []struct {
		name          string
		declared      []*conformancepb.ExpectedViolation
		got           []oracle.Violation
		wantMatches   []*oracle.Violation
		wantUnmatched []oracle.Violation
	}{
		{
			name:        "a key and a value that fail the same rule each match one declaration",
			declared:    []*conformancepb.ExpectedViolation{declared, declared},
			got:         []oracle.Violation{keyViolation, valueViolation},
			wantMatches: []*oracle.Violation{&keyViolation, &valueViolation},
		},
		{
			name:          "a violation produced twice and declared once is left over",
			declared:      []*conformancepb.ExpectedViolation{declared},
			got:           []oracle.Violation{keyViolation, valueViolation},
			wantMatches:   []*oracle.Violation{&keyViolation},
			wantUnmatched: []oracle.Violation{valueViolation},
		},
		{
			name:        "a violation declared twice and produced once matches once",
			declared:    []*conformancepb.ExpectedViolation{declared, declared},
			got:         []oracle.Violation{valueViolation},
			wantMatches: []*oracle.Violation{&valueViolation, nil},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			matches, unmatched := MatchViolations(tc.declared, tc.got)
			require.Equal(t, tc.wantMatches, matches)
			require.Equal(t, tc.wantUnmatched, unmatched)
		})
	}
}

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
	conformancepb "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate/conformance"
	"github.com/bufbuild/protovalidate/tools/internal/oracle"
)

// MatchViolations pairs each declared violation with a distinct oracle
// violation that has the same rule_id and field_path. It returns each
// declared violation's match, or nil, and the oracle violations left over.
// When a map key and its value fail the same rule, their declarations are
// identical, so either pairing gives the same expected violations.
func MatchViolations(
	declared []*conformancepb.ExpectedViolation,
	got []oracle.Violation,
) ([]*oracle.Violation, []oracle.Violation) {
	used := make([]bool, len(got))
	matches := make([]*oracle.Violation, len(declared))
	for declaredIndex, expected := range declared {
		for gotIndex := range got {
			discovered := &got[gotIndex]
			if used[gotIndex] || discovered.RuleID != expected.GetRuleId() || discovered.FieldPath != expected.GetFieldPath() {
				continue
			}
			used[gotIndex] = true
			matches[declaredIndex] = discovered
			break
		}
	}
	var unmatched []oracle.Violation
	for gotIndex, discovered := range got {
		if !used[gotIndex] {
			unmatched = append(unmatched, discovered)
		}
	}
	return matches, unmatched
}

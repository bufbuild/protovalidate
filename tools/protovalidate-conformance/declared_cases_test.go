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

package main

import (
	"testing"

	"github.com/bufbuild/protovalidate/tools/internal/annotated"
	"github.com/stretchr/testify/require"
)

// TestDeclaredCaseFilesAreLinked guards against declared cases that never
// run because the harness doesn't import their generated Go package.
func TestDeclaredCaseFilesAreLinked(t *testing.T) {
	t.Parallel()
	unregistered, err := annotated.UnregisteredFiles("../../proto/protovalidate-testing")
	require.NoError(t, err)
	require.Empty(t, unregistered)
}

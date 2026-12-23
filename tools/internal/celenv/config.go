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

package celenv

import (
	_ "embed"
	"fmt"

	"cel.dev/cel-go/common/env"
)

//go:embed library.yaml
var libraryYAML []byte

// LibraryConfig returns the definition of the functions and variables that
// NewLibrary adds to standard CEL, with a description of each and examples.
func LibraryConfig() (*env.Config, error) {
	config, err := env.ConfigFromYAML(libraryYAML, env.StrictDecoding(true))
	if err != nil {
		return nil, fmt.Errorf("parse library.yaml: %w", err)
	}
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("validate library.yaml: %w", err)
	}
	return config, nil
}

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

// protovalidate-conformance-generate writes a .proto file with conformance
// test cases for every function in celenv's library.yaml.
//
// Each example in library.yaml becomes a good case, whose expected result is
// the example's, and a bad case, whose expected result is deliberately wrong
// and must produce a violation. Without the bad case, a runtime that ignored
// the rule would pass.
package main

import (
	"fmt"
	"os"

	"github.com/bufbuild/protovalidate/tools/internal/celenv"
	// Registers validate.proto, whose messages examples can use.
	_ "github.com/bufbuild/protovalidate/tools/internal/gen/buf/validate"
	flag "github.com/spf13/pflag"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: protovalidate-conformance-generate <output.proto>")
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		return fmt.Errorf("expected 1 argument, got %d", flag.NArg())
	}
	config, err := celenv.LibraryConfig()
	if err != nil {
		return err
	}
	content, err := generate(config)
	if err != nil {
		return fmt.Errorf("generate cases from library.yaml: %w", err)
	}
	if err := os.WriteFile(flag.Arg(0), content, 0o644); err != nil {
		return fmt.Errorf("write generated cases: %w", err)
	}
	return nil
}

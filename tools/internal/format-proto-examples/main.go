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

// Command format-proto-examples rewrites ```proto and ```protobuf code blocks,
// in Markdown files and in the comments of .proto files, as `buf format`
// formats them.
//
// Usage:
//
//	format-proto-examples <file>...
//
// The buf binary is looked up in PATH.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"golang.org/x/sync/errgroup"
)

var (
	openRegexp  = regexp.MustCompile("^([ \t]*(?:// )?)```proto(?:buf)?[ \t]*$")
	closeRegexp = regexp.MustCompile("^[ \t]*(?://[ \t]*)?```[ \t]*$")
)

// block is a code block whose body is lines[start:end], each line beginning
// with prefix.
type block struct {
	prefix     string
	start, end int
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: format-proto-examples <file>...")
		os.Exit(2)
	}
	for _, path := range os.Args[1:] {
		if err := formatFile(path); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

func formatFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	var blocks []block
	open := false
	for i, line := range lines {
		if open {
			if closeRegexp.MatchString(line) {
				blocks[len(blocks)-1].end = i
				open = false
			}
		} else if match := openRegexp.FindStringSubmatch(line); match != nil {
			blocks = append(blocks, block{prefix: match[1], start: i + 1})
			open = true
		}
	}
	if open {
		return fmt.Errorf("%s:%d: unterminated ```proto block", path, blocks[len(blocks)-1].start)
	}
	formatted := make([][]string, len(blocks))
	var group errgroup.Group
	group.SetLimit(runtime.NumCPU())
	for i, b := range blocks {
		group.Go(func() error {
			var err error
			formatted[i], err = formatBlock(lines[b.start:b.end], b.prefix)
			if err != nil {
				return fmt.Errorf("%s:%d: %w", path, b.start+1, err)
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	var out []string
	last := 0
	for i, b := range blocks {
		out = append(out, lines[last:b.start]...)
		out = append(out, formatted[i]...)
		last = b.end
	}
	out = append(out, lines[last:]...)
	result := strings.Join(out, "\n")
	if result == string(data) {
		return nil
	}
	return os.WriteFile(path, []byte(result), 0o644) //nolint:gosec // Source files are world-readable.
}

// formatBlock strips prefix from lines, formats the result with `buf format`,
// and returns it with prefix restored. Blank lines carry prefix without its
// trailing whitespace.
func formatBlock(lines []string, prefix string) ([]string, error) {
	blank := strings.TrimRight(prefix, " \t")
	var src strings.Builder
	for _, line := range lines {
		if line != blank {
			rest, ok := strings.CutPrefix(line, prefix)
			if !ok {
				return nil, fmt.Errorf("line %q in ```proto block does not start with %q", line, prefix)
			}
			src.WriteString(rest)
		}
		src.WriteString("\n")
	}
	formatted, err := bufFormat(src.String())
	if err != nil {
		return nil, err
	}
	out := strings.Split(strings.TrimSuffix(formatted, "\n"), "\n")
	for i, line := range out {
		if line == "" {
			out[i] = blank
		} else {
			out[i] = prefix + line
		}
	}
	return out, nil
}

func bufFormat(src string) (string, error) {
	dir, err := os.MkdirTemp("", "format-proto-examples")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "block.proto")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		return "", err
	}
	cmd := exec.Command("buf", "format", path)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("buf format: %w", err)
	}
	return string(out), nil
}

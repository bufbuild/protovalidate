# Conformance tests from the CEL function spec

> **Status:** implemented as an experiment, with a placeholder YAML file. It shouldn't merge until #563 is settled.

## Summary

[#563](https://github.com/bufbuild/protovalidate/issues/563) proposes one YAML file that declares every CEL function Protovalidate adds, with types, descriptions and examples.
Each example states an expression and its result, such as `'::1'.isIp(4) // false`, which is already a test case.
This doc asks whether conformance tests can be generated from those examples, and how.

They can. The design is:

- **A new program, run by `make generate`, reads the YAML and writes a `.proto` file** that declares its cases with the `test_cases` option. The file is committed, like other generated code.
- **Each overload becomes one message**, with a field per argument and a field for the expected result. Each example becomes two cases: one with the right result, which must be valid, and one with a wrong result, which must be a violation.
- **The examples stay few and readable.** They prove that every function exists and behaves as documented in every runtime. They don't replace the hand-written edge cases.

To add a test, add an example at the end of an overload's list in `tools/internal/celenv/library.yaml` and run `make generate`.

## Why do this

- **Documentation that can't be wrong.** The examples appear in the reference page and in editor hovers. If they're also conformance tests, a wrong example fails CI here, and a runtime that disagrees with the docs fails its own CI.
- **Direct coverage of functions that have little or none.** No conformance message has a custom rule that calls `isNan`, `isInf`, `unique` or `getField`. Standard rules use them, but a runtime with native rules can skip CEL for those rules, so their CEL versions may go untested.
- **The strings extension.** [#564](https://github.com/bufbuild/protovalidate/issues/564) points out that `format` is the only function in it that any case uses, so runtimes can differ without anyone noticing.
- **A coverage rule that can be enforced.** "Every overload has at least one example" is easy to check, so a new function can't be added without a test.

## The input

The file uses cel-go's [environment config format](https://pkg.go.dev/cel.dev/cel-go@v0.33.4/common/env#Config):

```yaml
functions:
  - name: isIp
    description: Test whether the string is a valid IPv4 or IPv6 address.
    overloads:
      - id: string_int_is_ip_bool
        target: {type_name: string}
        args: [{type_name: int}]
        return: {type_name: bool}
        examples: ["'::1'.isIp(4) // false"]
```

cel-go treats an example as plain text, so test generation needs a stricter convention:

- An example is `<expression> // <result>`, and both sides are CEL. The result can be any value, for example `'tacocat'.substring(0, 4) // 'taco'`.
- `//` can also appear inside a string, as in `'https://example.com'.isUri() // true`. The parser takes the last `//` that has a valid CEL expression on both sides.
- An example must stand alone. It can't use `now`, `this` or any other variable.
- An example must call the overload it's listed under. cel-go's type checker reports which overload an expression uses, so this can be checked.

An example that breaks one of these rules, or whose stated result is wrong, fails generation with an error that names the function and overload.

## Approaches

### Where the tests are generated

**A. Inside the harness, at run time.**
The harness parses the YAML when it starts, builds message descriptors in memory and adds the cases to its suites.

- *For:* no generated files and no extra build step.
- *Against:* the test messages can't be read or reviewed anywhere. The case loader reads only compiled-in messages, so it would need a second path. `buf lint`, Bazel and `make lint-conformance-cases` wouldn't see the messages.
- *Against:* implementations install the harness with `go install`, so the YAML would have to be embedded. `go:embed` can't read outside its own module, which is `tools/`, so the file couldn't live at `cel/library.yaml` as #563 suggests.

**B. A separate program that writes `.proto` files (chosen).**
The program runs in `make generate`, before `buf generate`, and its output is committed.

- *For:* everything after the `.proto` file already exists: the loader, the oracle check, the harness and the reports. The harness needs no changes.
- *For:* a change to an example shows up in review as a change to test cases.
- *For:* `make checkgenerate` already fails CI when generated files are stale.
- *Against:* more generated code in the repo. The generated `.proto` is about 23 lines per example, plus the Go code generated from it.

**C. Don't generate; check coverage instead.**
People keep writing cases by hand, and a lint fails when an overload has none.

- *For:* the smallest change.
- *Against:* each example gets written twice, and nothing makes the documentation agree with the tests, which is much of the point.

**D. Send expressions to the executors directly.**
Add a request type to `harness.proto` that carries a CEL expression and its expected value, as cel-spec's own conformance tests do.

- *For:* no wrapper messages, and the most direct test of a function.
- *Against:* all five executors need new code, and some runtimes would have to expose CEL evaluation they keep private. It also skips how rules really run: compiled from a descriptor and evaluated against message fields.

### What the generated messages look like

**1. The example as written.** The rule is the example, and the message is empty:

```proto
message IsIpExample1 {
  option (buf.validate.message).cel = {
    id: "library.isIp.string_int"
    message: "result must match the example"
    expression: "'::1'.isIp(4) == (false)"
  };
}
```

This works for any example. But it needs a message per example, and it tests only literals. Real rules call functions on field values, which a runtime may represent differently: a repeated field isn't necessarily the same type as a CEL list literal.

**2. Arguments as fields (chosen).** One message per overload, and the values go in the test cases:

```proto
message IsIpStringInt {
  string arg0 = 1;
  int64 arg1 = 2;
  bool want = 3;

  option (buf.validate.message).cel = {
    id: "library.isIp.string_int"
    message: "result must match the example"
    expression: "this.arg0.isIp(this.arg1) == this.want"
  };
}
```

This matches how `library.proto` tests functions today. The generator evaluates each argument, so `double('NaN').isNan()` works even though CEL has no NaN literal.

Some overloads can't use fields because an argument or result has no single protobuf type. In the current library that's `getField`, which takes and returns `dyn`, and `format`, which takes a list of `dyn`. Those fall back to form 1.

The rule sets a `message` because runtimes build a default one from the expression, and they escape its quotes differently. That would fail under `--strict_message` for a reason unrelated to the function.

### Two cases per example

The rule compares the call with `want`, so an example with the right result is a **valid** case.
That alone is weak: a runtime that ignored the rule would also report "valid" and pass.

So each example also gets a case with a deliberately wrong `want`, which must produce a violation.
A runtime passes both only if it really computes the right value.
For form 1, the second case is a message whose rule uses `!=`.

## How it works

```mermaid
flowchart LR
  Y["library.yaml"] --> G["protovalidate-conformance-generate<br/>(make generate)"]
  G --> P["library_examples.proto<br/>(committed)"]
  P --> B["buf generate"]
  B --> L["lint-conformance-cases<br/>(oracle)"]
  B --> H["conformance harness"]
  H --> E["each runtime's executor"]
```

**The YAML file.** `tools/internal/celenv/library.yaml` lists everything protovalidate-go's CEL library adds to standard CEL: 43 overloads of 27 functions, including the strings extension, and the variable `now`. A test fails if the file and the Go library in `celenv` differ in either direction.

**Generator.** `tools/internal/protovalidate-conformance-generate` checks and converts each example. It requires at least one example per overload, and reports every bad example at once.

**Case names.** All the cases are in the suite `library/examples`. A name has the function, its parameter types (the target first), and `good/N` for the stated result or `bad/N` for the broken one:

| Example | Cases |
|---|---|
| `'::1'.isIp(6) // true` | `isIp/string_int/good/0`, `isIp/string_int/bad/0` |
| `'::1'.isIp(4) // false` | `isIp/string_int/good/1`, `isIp/string_int/bad/1` |

`N` is the example's position in its overload's list, so new examples have to go at the end. Inserting or removing one renames those after it, and runtimes list expected failures by name. While the Go cases are being migrated, the harness also adds `annotated/` in front, as it does for every declared case.

**Who decides the expected result.** The example does. The generator and the oracle both evaluate it with this repo's copy of protovalidate-go's functions, and a mismatch stops generation. A person then decides whether the example or the function is wrong.

## Results

The file has 94 examples, which make 188 cases. They were run on 2026-12-23 with `--strict_message`, with native rules on and off where the runtime has a switch. The results were the same either way.

| Runtime | Version | Passed |
|---|---|---|
| protovalidate-go | `20f0cf1` | 188 of 188 |
| protovalidate-java | `a8e528d` | 188 of 188 |
| protovalidate-py | 2.2.0 from PyPI | 186 of 188 |
| protovalidate-es | `9e1261b` | 184 of 188 |
| protovalidate-cc | not run | |

The failures are gaps in the strings extension that no other conformance case covers:

| Runtime | Function | Problem |
|---|---|---|
| es | `reverse` | Not implemented (`unbound function: reverse`). |
| es | `replace` with a limit | A negative limit replaces nothing instead of everything. |
| es | `split` with a limit | Drops the rest of the string: `'a b c'.split(' ', 2)` should be `['a', 'b c']`, but the limit goes straight to JavaScript's `split`, which gives `['a', 'b']`. |
| py | `strings.quote` | The rule doesn't compile. |

The ES problems are in its CEL library, `@bufbuild/cel` 0.6.2.
Java passes `reverse` and `strings.quote`, which #564 lists as missing there, so that part of the issue looks out of date.

## Limits

- **Examples aren't edge-case coverage.** `library.proto` has 636 cases for seven functions. That many examples would ruin the documentation, so the hand-written cases stay.
- **No error cases.** The format has no way to say that an expression fails, such as `'abc'.charAt(9)`. A convention like `// error` could come later; until then those cases are hand-written.
- **New examples can break runtimes.** Like any new conformance case, one that a runtime fails has to be fixed or added to its expected failures when it upgrades. The failures above would do that to protovalidate-es and protovalidate-py.
- **Strings extension functions need entries of their own.** The YAML's `extensions` section takes only a name and version. To have examples, each function must also be listed under `functions`, with cel-go's overload IDs. The test that compares the file with `celenv` keeps the list complete.
- **The strings version isn't pinned.** The file says `latest`, because that's what protovalidate-go uses. Nothing applies that setting yet; the generator uses the Go library directly.

## Open questions

1. **Which strings functions does Protovalidate support, and at which version?** #564 decides this. The file assumes everything protovalidate-go registers today.
2. **Does the YAML stay in `tools/internal/celenv/`?** #563 suggests `cel/library.yaml`, but `go:embed` can't read outside the `tools/` module.
3. **Which overload IDs are official?** The file uses protovalidate-go's. Case names don't include them, so changing one doesn't rename a case.

This depends on the `test_cases` option, so it can't merge to `main` before `jonbodner/conformancev2` does.
Generating the reference page and using the file in `protovalidate-check` and protovalidate-go are separate parts of #563 and aren't included.

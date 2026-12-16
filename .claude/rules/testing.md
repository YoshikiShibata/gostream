---
paths:
  - "**/*_test.go"
---

# Testing conventions for gostream

- Tests are internal (`package gostream`), so they may reach unexported state such as `goMaxProcs`,
  `*seqStream` and `*genericStream`.
- Cover both execution modes for every op, usually as `t.Run("serial", ...)` / `t.Run("parallel", ...)`
  subtests. The parallel variant calls `.Parallel()` on the source.
- Edge cases to include: empty stream, a single element, a predicate that is always true or always false,
  short-circuiting (`Limit`, `FindFirst`, `AnyMatch` after the op), chaining with other ops, and type changes for
  generic methods.
- Don't assert anything about the order of parallel `ForEach` / `Peek` results, in either direction (sorted or
  not sorted): it depends on scheduling. Sort first, or compare as multisets.
- Every test asserts something. Don't write tests that only `t.Log` a result; compare it with a plain Go
  computation instead.
- For random data, use `math/rand/v2` with a seed you log (`t.Logf("seed %d", seed)`), not `rand.Seed`.
- For every new sequential op or factory, add a case to `TestNoGoroutines_Sequential` in `nogoroutine_test.go`
  (call the `probe` callback inside a user function so that the check runs mid-pipeline).
- When an op derives a new stream, add an `OnClose` propagation check (see `onclose_test.go`).
- Test file naming: one file per feature (`takewhile_test.go`, `mapmulti_test.go`, ...) or the shared
  `stream_test.go` / `stream_func_test.go`. Put benchmarks in `benchmark_test.go`. README snippets live in
  `example_test.go` as `Example*` functions (package `gostream_test`) with `// Output:` comments, so a README change
  goes with a matching Example. Longer scenarios from Java books go in `usecase_test.go`.
- staticcheck must be clean, test files included. CI enforces it (pinned v0.8.2); run it locally with
  `GOTOOLCHAIN=go1.27.5 go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...`.
- Use `testdata/alice.txt` for file-based tests, and `t.TempDir()` for generated files.
- Everything must pass `go test -race ./...` and also with `GOMAXPROCS=1` and a high value (e.g. 64). No flaky
  timing-based assertions.

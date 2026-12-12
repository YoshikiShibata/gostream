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
- Don't assert encounter order on parallel `ForEach` / `Peek` results. Sort first, or compare as multisets. Some
  existing tests assert that parallel output is *not* sorted only when `goMaxProcs != 1`. Keep that guard.
- For every new sequential op or factory, add a case to `TestNoGoroutines_Sequential` in `nogoroutine_test.go`
  (call the `probe` callback inside a user function so that the check runs mid-pipeline).
- When an op derives a new stream, add an `OnClose` propagation check (see `onclose_test.go`).
- Test file naming: one file per feature (`takewhile_test.go`, `mapmulti_test.go`, ...) or the shared
  `stream_test.go` / `stream_func_test.go`. Put benchmarks in `benchmark_test.go` and README-style examples in
  `example_test.go`.
- Use `testdata/alice.txt` for file-based tests, and `t.TempDir()` for generated files.
- Everything must pass `go test -race ./...` and also with `GOMAXPROCS=1` and a high value (e.g. 64). No flaky
  timing-based assertions.

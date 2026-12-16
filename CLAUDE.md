# gostream

A Java-style Stream API (`java.util.stream.Stream`) for Go, built on generics. Single package
`github.com/YoshikiShibata/gostream` plus the `function/` subpackage. This is an **experimental** library
(see the CAUTION in README.md). It exists to explore how far a Java-like API can go in Go, so API parity with Java
and clean design matter more than production hardening.

## Tech stack

- Go **1.27** (`go.mod`). The local toolchain may be newer (go1.28-devel). The code relies on:
  - **generic methods on concrete types** (Go 1.27), e.g. `func (s Stream[T]) Map[R any](...) Stream[R]`
  - `iter.Seq` / range-over-func for the sequential implementation
- Dependencies: only `golang.org/x/text` (used by `usecase_test.go`). Use the stdlib (`slices`, `maps`, `cmp`)
  rather than `golang.org/x/exp`. Ask before adding any dependency.
- CI: `.github/workflows/test.yml` runs gofmt / `go vet` / `go mod tidy -diff` / staticcheck (pinned v0.8.2), then `go test -race ./...` on Go 1.27
  with `GOMAXPROCS` 1 and 4, for pushes and PRs to `master`. Actions are pinned to commit SHAs.

## Commands

```sh
go build ./...
go vet ./...
gofmt -l .                                # list unformatted files
go test -race ./...                       # what CI runs
go test -race -run 'TestNoGoroutines' .   # invariant: no goroutines without Parallel()
./run_tests.bash                          # gofmt check + vet + go test -race for GOMAXPROCS 1..256
GOTOOLCHAIN=go1.27.5 go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...  # as in CI; needs Go 1.27, not go1.28-devel
go test -run '^$' -bench . -benchmem      # benchmarks (benchmark_test.go); benchstat is installed
```

Parallel behaviour depends on `GOMAXPROCS` (`goMaxProcs` is read once at package init), so concurrency changes
must pass with `GOMAXPROCS=1` and with high values. Use the `test-matrix` skill for this.

## Architecture

| File | Role |
|---|---|
| `stream.go` | Exported `Stream[T]` struct `{impl streamImpl[T]; close *closeState}`, the unexported `streamImpl[T]` interface, and every method. Non-generic methods delegate with `s.with(s.impl.X(...))`. Generic methods (`Map`, `FlatMap`, `MapMulti`, `ReduceWith`, `Collect`) call `*Impl` helpers and pass `close: s.close` along. |
| `seq_stream.go` | `seqStream[T]`, the **sequential** impl, built on an `iter.Seq[T]` with no goroutines or channels. `Parallel()` turns it into a parallel `genericStream`. `toGenericStream` / `asGenericStream` connect the two impls. |
| `generic.go` | `genericStream[T]`, the **channel/goroutine** impl used after `Parallel()`. Stages pass `orderedData[T]{order, data}` and are wired with `prevReq/prevData` → `nextReq/nextData`. Each stage runs `parallelCount` workers; the first worker to find upstream exhausted closes `upstreamDone` to wake its siblings and counts down `closeCount` / `terminalCloseCount` before closing channels. `Close()` cancels a stage no op has consumed yet. |
| `stream_func.go` | Helpers that type-switch on the two impls (`mapImpl`, `flatMapImpl`, `mapMultiImpl`, `reduceWithImpl`, `collectImpl`), factories (`Of`, `Empty`, `Range`, `RangeClosed`, `Iterate`, `IterateN`, `Generate`, `Concat`), and top-level functions that need a constraint (`Distinct`, `Sorted`, `Sum`, `Min`, `Max`, `CollectByCollector`). |
| `files.go` | `FileLines`, a lazy and single-use `seqStream`. The file is closed on exhaustion, on short-circuit, or by `Close()`. Read errors panic with a wrapped error (like Java's `UncheckedIOException`). |
| `collector.go`, `collectors.go` | `Collector[T, A, R]` and the `*Collector` constructors used with `CollectByCollector`. |
| `optional.go`, `optional_func.go` | `Optional[T]` (returned as `*Optional[T]`). |
| `builder.go`, `statistics.go`, `comparable.go`, `number.go`, `function.go` | Builder, `Int64SummaryStatistics` / `Float64SummaryStatistics` (with the shared Kahan `compensatedSum`), `Comparable`, the `Integer` / `Number` constraints, `Identity`. Comparators are plain `func(a, b T) int`, as in `slices.SortFunc`. |
| `function/` | Java-like functional types: `Function`, `BiFunction`, `Predicate`, `Consumer`, `BiConsumer`, `Supplier`, `UnaryOperator`, `BinaryOperator`. |

## Invariants (do not break)

1. **No goroutines unless `Parallel()` is called.** Every sequential path, including `FileLines`, `Map`, `FlatMap`,
   `Distinct`, `Sorted`, `Concat` and collectors, stays on `seqStream`. `nogoroutine_test.go` enforces this with
   pprof labels (`assertNoGoroutines`). Add a case there for every new sequential operation.
2. **Close handlers propagate.** Every derived `Stream` shares one `*closeState`, and `Close()` runs the handlers
   once, in registration order. Intermediate ops must go through `s.with(...)`, or set `close: s.close` when the
   element type changes.
3. **Methods over top-level functions.** Add a top-level function only when a method can't express it: it needs an
   extra constraint (`comparable`, `cmp.Ordered`, `Number`) or it combines several streams.
4. **Every op works on both impls.** Add it to `streamImpl[T]` and implement it on `seqStream` and `genericStream`,
   or route it through a `*Impl` helper that handles both.
5. Short-circuit / order-sensitive ops on `genericStream` (`Limit`, `Skip`, `TakeWhile`, `DropWhile`) run with
   `parallelCount = 1` and see elements in *arrival* order after `Parallel()` (like Java's unordered streams).
   `ToSlice` and `FindFirst` respect encounter order (`orderedData.order`). A parallel `FindFirst` stops at order 0
   only if the stage is `gapless` (no upstream stage can drop elements); otherwise it consumes the whole stream.
   New stages that may drop elements must set `gapless = false`.
6. **Every goroutine ends** after full consumption, a short-circuit, or `Close()` on an abandoned parallel
   stream. `parallel_lifecycle_test.go` checks this with `assertNoLeak`. Add a case there for every new parallel op.
7. A `genericStream` stage can be consumed only once: every op calls `markConsumed()` (terminal ops call
   `startTerminal()`), and a second use panics with `"stream has already been operated upon or closed"`.
8. **Panics in pipeline goroutines reach the caller.** Every goroutine that runs user code recovers into the
   pipeline's shared `*pipelineFailure` (`fail`). After that, every producer acts as if upstream were exhausted
   (`getPrevData`, `newSource`, and the custom stages check `fail.hasFailed()`), so the pipeline drains through the
   normal close protocol. The terminal op calls `fail.rethrow()` on the caller's goroutine once its goroutines have
   finished, and runs user combiners only after receiving every partial result. `parallel_panic_test.go` covers this.

## Working on this repo

- To add or change a Stream operation, use the `add-stream-op` skill. It covers the interface, both impls, the
  wrapper, tests, and README. README lists every method and has an example for each feature, so keep it in sync.
- Review concurrency changes in `generic.go` / `stream_func.go` with the `concurrency-reviewer` agent.
- New files start with `// Copyright © <year> Yoshiki Shibata. All rights reserved.`
- Workflow: feature branch, then a PR to `master`. The user drafts commit messages and PR bodies in `commit.txt` /
  `pr.txt` (the `draft-pr` skill). These scratch files, `*.test` binaries and `vimlog` are gitignored.

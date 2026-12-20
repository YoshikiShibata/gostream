# gostream

A Java-style Stream API (`java.util.stream.Stream`) for Go, built on generics. Single package
`github.com/YoshikiShibata/gostream` plus the `function/` subpackage. This is an **experimental** library
(see the CAUTION in README.md). It exists to explore how far a Java-like API can go in Go, so API parity with Java
and clean design matter more than production hardening.

## Tech stack

- Go **1.27** (`go.mod`). The local toolchain may be newer (go1.28-devel). The code relies on:
  - **generic methods on concrete types** (Go 1.27), e.g. `func (s Stream[T]) Map[R any](...) Stream[R]`
  - `iter.Seq` / range-over-func for the sequential implementation
- Use the stdlib (`slices`, `maps`, `cmp`) rather than `golang.org/x/exp`. Ask before adding any dependency.

## Commands

```sh
go test -race -run 'TestNoGoroutines' .   # invariant: no goroutines without Parallel()
./run_tests.bash                          # gofmt check + vet + go test -race for GOMAXPROCS 1..256
GOTOOLCHAIN=go1.27.5 go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...  # as in CI; needs Go 1.27, not go1.28-devel
go test -run '^$' -bench . -benchmem      # benchmarks (benchmark_test.go); benchstat is installed
```

Parallel behaviour depends on `GOMAXPROCS` (`goMaxProcs` is read once at package init), so concurrency changes
must pass with `GOMAXPROCS=1` and with high values. Use the `test-matrix` skill for this.

## Architecture

Two implementations behind the unexported `streamImpl[T]`: `seqStream` (`seq_stream.go`, `iter.Seq`, no goroutines)
and `genericStream` (`generic.go`, a channel pipeline used after `Parallel()`). `stream_func.go` type-switches on both.
`genericStream` stages hand elements over in chunks whose size adapts to the time spent in user callbacks
(`chunkSizer`): a hand-off between goroutines costs far more than a cheap callback. A source of known size (`Of`,
`Range`, `RangeClosed`, the result of a parallel `Sorted` or `Distinct`) becomes a split source (`split_source.go`)
on `Parallel()`: no goroutine, no channel; its readers take ranges of indexes from an atomic counter, like a Java
`Spliterator`. `Map`, `Filter` and `Peek` on a split source, or on a stage fused into one, are fused (`fuse`): no
goroutine either; their readers run the callbacks in `take`, so a chain of them runs on the terminal's goroutines, as
in Java. A parallel `Sorted` or `Distinct` is a barrier: it reads every element when it is called.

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
   `ToSlice`, `FindFirst`, `Min` / `Max` and the reductions (`Reduce*`, `Collect`) respect encounter order
   (`orderedData.order`; chunks' orders never interleave, so `orderedValues` sorts whole chunks); like Java, the
   reductions need only an associative function. A parallel `FindFirst` stops at order 0
   only if the stage is `gapless` (no upstream stage can drop elements); otherwise it consumes the whole stream.
   New stages that may drop elements must set `gapless = false`.
6. **Every goroutine ends** after full consumption, a short-circuit, or `Close()` on an abandoned parallel
   stream. `parallel_lifecycle_test.go` checks this with `assertNoLeak`. Add a case there for every new parallel op.
7. A `genericStream` stage can be consumed only once: every op calls `markConsumed()` (terminal ops call
   `startTerminal()`), and a second use panics with `"stream has already been operated upon or closed"`.
8. **Panics in pipeline goroutines reach the caller.** Every goroutine that runs user code recovers into the
   pipeline's shared `*pipelineFailure` (`fail`). After that, every producer acts as if upstream were exhausted
   (`pull`, `newSource`, and the custom stages check `fail.shouldStop()`), so the pipeline drains through the
   normal close protocol. The terminal op calls `fail.rethrow()` on the caller's goroutine once its goroutines have
   finished, and runs user combiners only after receiving every partial result. `parallel_panic_test.go` covers this.
   A short-circuiting terminal op that knows its result calls `fail.stop()`, which ends the pipeline in the same way.
   It still waits for the goroutines of the stages after `Parallel()`, so none of their callbacks runs after it
   returns. The sequential stages before `Parallel()` run on the source goroutine, which it does not wait for.

## Working on this repo

- To add or change a Stream operation, use the `add-stream-op` skill. It covers the interface, both impls, the
  wrapper, tests, and README. README lists every method and has an example for each feature, so keep it in sync.
- Review non-trivial concurrency changes in `generic.go` / `stream_func.go` with the `concurrency-reviewer` agent.
- New files start with `// Copyright © <year> Yoshiki Shibata. All rights reserved.`
- Workflow: feature branch, then a PR to `master`. The user drafts commit messages and PR bodies in `commit.txt` /
  `pr.txt` (the `draft-pr` skill). These scratch files, `*.test` binaries and `vimlog` are gitignored.

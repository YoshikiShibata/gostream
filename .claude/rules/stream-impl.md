---
paths:
  - "stream.go"
  - "seq_stream.go"
  - "generic.go"
  - "stream_func.go"
  - "files.go"
  - "builder.go"
---

# Rules for the Stream implementation files

## Two implementations, one interface
- `Stream[T]` (stream.go) is a thin wrapper. All behaviour lives in `streamImpl[T]` implementations:
  - `*seqStream[T]` (seq_stream.go): built on `iter.Seq[T]`. It must **never** start goroutines or create
    channels, except in `Parallel()` / `toGenericStream()`.
  - `*genericStream[T]` (generic.go): the channel/goroutine pipeline used after `Parallel()`.
- When you add a non-generic op, add it to `streamImpl[T]`, implement it on **both** types, and add the
  `Stream[T]` method that delegates via `s.with(s.impl.Op(...))`.
- When you add a type-changing op (a generic method), write an `opImpl[T, R any](impl streamImpl[T], ...)` helper in
  stream_func.go. It does `if ss, ok := impl.(*seqStream[T]); ok { ... }` for the sequential path, then
  `gs := impl.(*genericStream[T])` for the channel path. The `Stream[T]` method builds `Stream[R]{impl: ...,
  close: s.close}`.
- Use `asGenericStream` when a helper needs channel semantics for any impl. Don't do this on a sequential-only path,
  because it starts a goroutine.

## seqStream patterns
- Capture `upstream := s.seq` and return a new `&seqStream[T]{seq: func(yield func(T) bool) { ... }}`.
- Short-circuit by returning `false` from the upstream callback. Always pass on `yield`'s `false` result.
- Keep pipelines lazy: no work before the terminal op calls `seq`. Single-use sources (e.g. `FileLines`) guard
  `started` / `closed` flags with a mutex, because after `Parallel()` the iteration and `Close()` can run on
  different goroutines.

## genericStream patterns
- Validate arguments before `gs.markConsumed()`: `Close()` does nothing on a consumed stage, so a panic after it leaks
  the pipeline.
- Each intermediate op then calls `gs.markConsumed()`. A stateless op that maps each chunk on its own (`Map`,
  `Filter`, `Peek`) returns `transformStage(gs, gapless, f)`: a fused stage if `gs.isLocal()`, otherwise a stage of
  `parallelCount` workers (`go transform(newGS, gs, f)`). Other ops build `newGS := newGenericStream(gs)` and start
  their own workers. An op that may return the receiver itself (e.g. `Parallel` on a parallel stage) calls
  `gs.checkNotConsumed()` instead.
- Each terminal op starts with `gs.startTerminal()`, which sets `terminalCloseCount = parallelCount`, and must run
  exactly `parallelCount` goroutines that each call a `terminalOp*` helper (which calls `terminalClose()` once).
- Elements travel in chunks: a request on `nextReq` (`chan int`) carries the number of elements wanted (>= 1) and
  is answered by exactly one non-empty `[]orderedData[T]` on `nextData` (any size, in encounter order), or by
  closing `nextData`. A received chunk belongs to the receiver, which may modify it.
- Read an upstream stage only with `upstream.take(n)` (or `pull`), never with `nextReq` / `nextData` directly: a split
  source (`split_source.go`, made by `Parallel()` from `Of`, `Range`, `RangeClosed`) has no goroutine and a nil
  `nextData`; `take` builds its chunk on the reader's goroutine from an atomic range of indexes and checks
  `fail.shouldStop()` itself. Its `nextReq` exists only so that closing it (`Close`, `finish`) is harmless.
- A fused stage (`fuse`, on a local stage: a split source or another fused stage) has no goroutine either: `take`
  calls its upstream's `take` and its callback on the reader's goroutine. So every reader of a stage must recover
  panics into the pipeline (`serve`, `terminalChunkLoop`, the custom stages; `takeRecovering` for a reader that runs
  no user code, like `Concat`). `take` also returns how many elements it claimed from the split source: a reader of
  a local stage times `take` and its callbacks together per claimed element (`chunkTimer`), since the fused callbacks
  run inside `take`. Only stateless ops that keep each chunk's orders may be fused.
- The orders of two chunks never interleave: a stage may drop elements from a chunk, cut it, or shift all of its
  orders past those of earlier chunks, but must not merge or split-and-mix chunks. `orderedValues` (ToSlice, the
  reductions) sorts chunks by their first order and relies on this; it falls back to sorting every element.
- Workers run `gs.serve(handle)`, usually through `transform(newGS, gs, f)`, which pulls chunks with
  `pull(...)` and sizes them with a `chunkSizer` (time spent in user callbacks). Ask upstream for no more than
  downstream asked for. `handle` sends one chunk or returns false (stage exhausted). The worker that leaves no
  request in flight after exhaustion calls `finish()`, which closes `nextData` and `prevReq`; idle workers absorb
  requests until downstream closes `nextReq`. Wait for requests with a plain receive, not a `select`: it makes
  every hand-off much slower.
- Terminal ops use `terminalOp` / `terminalOpOrderedData` / `terminalOpMatch` (they recover panics and call
  `terminalClose()`), then call `gs.failure().rethrow()` after their goroutines finish. Receive every partial result
  (`receiveAll`, `foldChunks`) before running a user combiner, either on the caller's goroutine or through
  `combineTree`, which combines in a balanced tree, level by level, and re-raises a combiner's panic on the caller.
- Order-sensitive or short-circuit ops (`Limit`, `Skip`, `TakeWhile`, `DropWhile`) set
  `newGS.parallelCount = 1; newGS.closeCount = 1`. If an op changes `parallelCount`, set `closeCount` (workers not
  yet exited) to match.
- Validate arguments before starting goroutines, so the panic comes from the call itself.
- Any goroutine that runs user code must recover into the pipeline's `fail` (`serve`, `fail.recoverPanic`),
  and must check `fail.shouldStop()` before every pull from upstream. A custom stage copies `fail: gs.failure()`;
  a stage that reads another pipeline (`Concat`, `FlatMap`'s parallel inner stream) sets that
  pipeline's `fail.parent`, so that stopping reaches it, and calls `fail.adopt(...)` when it ends.
  Add a case to `parallel_panic_test.go` for every new op that takes a callback.
- Custom stages (`mapMultiImpl`, `flatMapImpl`, `Concat`) must also stop upstream when downstream closes
  their `nextReq` early: close the upstream `nextReq` (and any inner stream's) on that exit path too.
- Watch for goroutine leaks when the consumer stops early, sends on closed channels, double closes, and data races
  on shared counters. Run `go test -race` with several `GOMAXPROCS` values, and ask the `concurrency-reviewer` agent
  to review non-trivial changes.

## Close semantics
- Every `Stream[T]`-returning method must keep `s.close` (`s.with` or `close: s.close`). `OnClose` handlers run once,
  in order, whichever derived stream `Close()` is called on.
- `genericStream.Close()` cancels the pipeline by closing `nextReq` if the stage is not consumed yet, and does
  nothing otherwise. `Stream.Close` runs the handlers first, then `impl.Close()`. A source's close handler must not
  touch state that a pipeline goroutine may be using (see the mutex in `FileLines`).
- Prove a new parallel op leaks nothing with an `assertNoLeak` case in `parallel_lifecycle_test.go`: full
  consumption, short-circuit (`Limit`, `AnyMatch`), and `Close()` without consuming.

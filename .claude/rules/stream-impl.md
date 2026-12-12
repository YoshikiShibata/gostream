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
- Keep pipelines lazy: no work before the terminal op calls `seq`. Single-use sources (e.g. `FileLines`) use a
  `consumed` flag.

## genericStream patterns
- Each public op starts with `gs.validateState()`, builds `newGS := newGenericStream(gs)`, and starts workers
  (`for range newGS.parallelCount { go newGS.op(...) }`).
- Workers loop on `getNextReq()` / `getPrevData()`, send `orderedData` on `nextData`, and call `gs.close()` on every
  exit path. `close()` counts down `closeCount`, and the last worker closes `nextData` and `prevReq` and drains
  `nextReq` (`discard`).
- Terminal ops use `terminalOp` / `terminalOpOrderedData` / `terminalOpMatch` and `terminalClose()`.
- Order-sensitive or short-circuit ops (`Limit`, `Skip`, `TakeWhile`, `DropWhile`): panic if
  `gs.ordered && gs.parallelCount > 1`, otherwise set `newGS.parallelCount = 1; newGS.closeCount = 1`.
- Watch for goroutine leaks when the consumer stops early, sends on closed channels, double closes, and data races
  on shared counters. Run `go test -race` with several `GOMAXPROCS` values, and ask the `concurrency-reviewer` agent
  to review non-trivial changes.

## Close semantics
- Every `Stream[T]`-returning method must keep `s.close` (`s.with` or `close: s.close`). `OnClose` handlers run once,
  in order, whichever derived stream `Close()` is called on.
- `genericStream.Close()` currently panics ("Not Implemented Yet"). Don't call it on paths that may be parallel
  unless you are implementing it.

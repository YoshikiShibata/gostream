---
name: add-stream-op
description: Step-by-step checklist for adding or changing a Stream operation in gostream (intermediate op, terminal op, generic method, factory, or Collector), covering streamImpl, seqStream, genericStream, the Stream[T] wrapper, tests, and README. Use whenever a new java.util.stream-style method is added or an existing one changes behaviour.
---

# Add or change a Stream operation

Work through these steps in order. Skip a step only when it clearly doesn't apply, and say which ones you skipped.

## 1. Design
- Find the Java equivalent (`java.util.stream.Stream`, `Collectors`, `Stream.Builder`) and match its semantics:
  laziness, short-circuiting, ordering, empty-stream result.
- Decide the shape:
  - Same element type → non-generic method on `Stream[T]` backed by a `streamImpl[T]` method.
  - Different result type → generic method `func (s Stream[T]) Op[R any](...)` backed by an `opImpl` helper in
    `stream_func.go`.
  - Needs `comparable` / `cmp.Ordered` / `Number`, or takes several streams → top-level function in
    `stream_func.go`.
  - Collection strategy → `*Collector` constructor in `collectors.go`.
- Plan the parallel semantics: can it run with `parallelCount` workers, or does it need `parallelCount = 1`
  (as `Limit` / `TakeWhile` do)? How does it stop upstream when downstream finishes early?

## 2. Implement
1. `stream.go`: add the method to `streamImpl[T]` (non-generic ops) and the `Stream[T]` wrapper with a Javadoc-style
   doc comment. Keep the close state (`s.with(...)` or `close: s.close`).
2. `seq_stream.go`: `iter.Seq` implementation with no goroutines. Capture `upstream := s.seq` and pass on `yield`
   results.
3. `generic.go`: channel implementation following the existing op pattern (`markConsumed` → `newGenericStream` /
   `newStage` → workers via `transform` or `serve`, which handle chunks and the close protocol). For generic helpers, both branches go in the `opImpl` type switch.
4. Factories: return `Stream[T]{impl: &seqStream[T]{...}}` so the stream starts sequential.

## 3. Test (see `.claude/rules/testing.md`; you can delegate to the `stream-test-writer` agent)
- New `<op>_test.go` (or extend `stream_test.go` / `stream_func_test.go`): serial + parallel, empty, single
  element, short-circuit, chaining.
- Add a case to `TestNoGoroutines_Sequential` in `nogoroutine_test.go`.
- If the op derives a stream, add an OnClose propagation check.
- For the parallel path, add an `assertNoLeak` case to `parallel_lifecycle_test.go` (full consumption, short-circuit,
  `Close()` without consuming), and, if the op takes a callback, a panic case to `parallel_panic_test.go`.
- Optionally add a benchmark to `benchmark_test.go` (serial and parallel).

## 4. Document
- `README.md`: add the op to the right list (non-generic methods / generic methods / top-level functions /
  Collectors) and add an `### Examples` entry for any user-visible feature, with a matching `Example*` function
  (and `// Output:`) in `example_test.go`.

## 5. Verify
- `gofmt -l .` prints nothing, `go vet ./...` is clean.
- `go test -race ./...` passes, then run the `test-matrix` skill (GOMAXPROCS 1 and high values).
- For non-trivial `generic.go` / `stream_func.go` changes, run the `concurrency-reviewer` agent.
- Report what changed per file. This feeds the `draft-pr` skill.

---
name: bench-compare
description: Compare gostream benchmark performance between a baseline (default master) and the current working tree using benchstat. Use when a change claims or may affect performance (seqStream vs genericStream, channel buffering, goroutine counts, allocation).
---

# Benchmark comparison

Arguments (optional): a benchmark regex (default `.`) and a baseline ref (default `master`).

1. Pick the benchmarks. Names are in `benchmark_test.go` (`BenchmarkFilter`, `BenchmarkMap`, `BenchmarkFlatMap`,
   `BenchmarkSorted`, `BenchmarkDistinct`, `BenchmarkPeek`, `BenchmarkLimitSkip`, ...). Prefer a narrow regex.
   A full run is slow.
2. Baseline in a temporary git worktree, so the user's working tree stays untouched:
   ```sh
   SCRATCH=<session scratchpad dir>
   git worktree add "$SCRATCH/base" <baseline-ref>
   (cd "$SCRATCH/base" && go test -run '^$' -bench '<regex>' -benchmem -count 6 .) > "$SCRATCH/old.txt"
   git worktree remove --force "$SCRATCH/base"
   ```
3. Current tree:
   ```sh
   go test -run '^$' -bench '<regex>' -benchmem -count 6 . > "$SCRATCH/new.txt"
   ```
4. Compare with `benchstat "$SCRATCH/old.txt" "$SCRATCH/new.txt"` (installed at `~/gocode/bin/benchstat`). If it
   is missing, show the raw lines side by side.
5. Report time/op, B/op and allocs/op deltas. Flag anything whose p-value isn't significant as noise, and note the
   GOMAXPROCS used. Parallel benchmarks vary a lot between machines and loads, so say so.

Don't commit benchmark output files.

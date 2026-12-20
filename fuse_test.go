// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestFuse_UsedOnlyAfterLocalStages(t *testing.T) {
	isFused := func(s Stream[int]) bool { return s.impl.(*genericStream[int]).fused != nil }
	naturals := func() Stream[int] { return Iterate(0, func(v int) int { return v + 1 }) }

	fused := map[string]Stream[int]{
		"Of.Map":              Of(1, 2, 3).Parallel().Map(identity),
		"Range.Filter":        Range(0, 10).Parallel().Filter(func(int) bool { return true }),
		"Of.Peek":             Of(1, 2, 3).Parallel().Peek(func(int) {}),
		"Of.Map.Filter.Peek":  Of(1, 2, 3).Parallel().Map(identity).Filter(func(int) bool { return true }).Peek(func(int) {}),
		"Sorted.Map":          Of(3, 1, 2).Parallel().Sorted(func(a, b int) int { return a - b }).Map(identity),
		"Distinct.Map":        Distinct(Of(1, 1, 2).Parallel()).Map(identity),
		"Of.Map.Parallel.Map": Of(1, 2, 3).Parallel().Map(identity).Parallel().Map(identity),
	}
	for name, s := range fused {
		if !isFused(s) {
			t.Errorf("%s: not fused", name)
		}
		s.Close()
	}

	notFused := map[string]Stream[int]{
		"Iterate.Map":       naturals().Parallel().Map(identity),
		"Of.Map.Limit.Map":  Of(1, 2, 3).Parallel().Map(identity).Limit(2).Map(identity),
		"Of.MapMulti.Map":   Of(1, 2, 3).Parallel().MapMulti(func(v int, emit func(int)) { emit(v) }).Map(identity),
		"Of.Sequential.Map": Of(1, 2, 3).Parallel().Sequential().Map(identity),
	}
	for name, s := range notFused {
		if isFused(s) {
			t.Errorf("%s: fused", name)
		}
		s.Close()
	}
}

// A fused stage runs on the goroutines of its readers, which start only
// with the terminal operation.
func TestFuse_NoGoroutineBeforeTheTerminalOperation(t *testing.T) {
	before := runtime.NumGoroutine()
	s := Of(intRange(10_000)...).Parallel().Map(identity).Filter(func(v int) bool { return v%2 == 0 })
	// Goroutines of earlier tests may still be ending, so only an
	// increase counts.
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("%d goroutines before the terminal operation, want at most %d", after, before)
	}
	if got := s.Count(); got != 5000 {
		t.Errorf("Count = %d, want 5000", got)
	}
}

func TestFuse_MatchesSequential(t *testing.T) {
	data := intRange(100_000)
	double := func(v int) int { return 2 * v }
	odd := func(v int) bool { return v%3 != 0 }
	want := Of(data...).Map(double).Filter(odd).Map(double).ToSlice()

	var peeked atomic.Int64
	got := Of(data...).Parallel().Map(double).Filter(odd).Peek(func(int) { peeked.Add(1) }).Map(double).ToSlice()
	if !slices.Equal(got, want) {
		t.Errorf("ToSlice: got %d elements, want %d, or they differ", len(got), len(want))
	}
	if peeked.Load() != int64(len(want)) {
		t.Errorf("Peek saw %d elements, want %d", peeked.Load(), len(want))
	}

	if got := Of(data...).Parallel().Map(double).Filter(odd).FindFirst(); !got.IsPresent() || got.Get() != want[0]/2 {
		t.Errorf("FindFirst: got %v, want %d", got, want[0]/2)
	}
	if got, want := Of(data...).Parallel().Map(double).Filter(odd).Limit(3).Count(), 3; got != want {
		t.Errorf("Limit.Count: got %d, want %d", got, want)
	}
}

// A fused stage cannot measure its callbacks itself: its readers size their
// requests from the time spent per element taken from the source, so that a
// few expensive elements are still spread over every reader. A mapper that
// sleeps 100µs takes far longer than chunkWork, so every chunk has one
// element; if the readers timed only their own callbacks, the chunks would
// double up to maxChunkSize.
func TestFuse_ReadersSizeChunksFromTheFusedCallbacks(t *testing.T) {
	slow := func(v int) int {
		time.Sleep(100 * time.Microsecond)
		return v
	}
	gs := Range(0, 50).Parallel().Map(slow).Filter(func(int) bool { return true }).impl.(*genericStream[int])
	gs.startTerminalN(1)
	var sizes []int
	gs.terminalChunkLoop(maxChunkSize, func(c []orderedData[int]) bool {
		sizes = append(sizes, len(c))
		return true
	})
	gs.failure().rethrow()
	if len(sizes) != 50 || slices.Max(sizes) != 1 {
		t.Errorf("chunk sizes %v, want 50 chunks of 1 element", sizes)
	}
}

func TestFuse_AbandonedOrShortCircuitedLeavesNoGoroutine(t *testing.T) {
	assertNoLeak(t, func() {
		Of(intRange(10_000)...).Parallel().Map(identity).Filter(func(int) bool { return true }).Close()
	})
	assertNoLeak(t, func() {
		Of(intRange(10_000)...).Parallel().Map(identity).AnyMatch(func(v int) bool { return v == 10 })
	})
	assertNoLeak(t, func() {
		Of(intRange(10_000)...).Parallel().Map(identity).Limit(5).ToSlice()
	})
}

func TestFuse_PanicReachesCaller(t *testing.T) {
	src := func() Stream[int] { return Of(intRange(1000)...).Parallel() }
	tests := map[string]func(){
		"Concat a":   func() { Concat(src().Map(boomAt), Of(1)).Count() },
		"Sequential": func() { src().Map(boomAt).Sequential().Count() },
		"Limit":      func() { src().Map(boomAt).Limit(900).Count() },
		"Skip":       func() { src().Map(boomAt).Skip(1).Count() },
		"Sorted":     func() { src().Map(boomAt).Sorted(func(a, b int) int { return a - b }).Count() },
		"Distinct":   func() { Distinct(src().Map(boomAt)).Count() },
		"MapMulti":   func() { src().Map(boomAt).MapMulti(func(v int, emit func(int)) { emit(v) }).Count() },
		"FindFirst":  func() { src().Filter(boomPredicate(false)).FindFirst() },
		"ForEach":    func() { src().Peek(func(v int) { boomAt(v) }).ForEach(func(int) {}) },
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) { assertPanicsOnCaller(t, isBoom, f) })
	}
}

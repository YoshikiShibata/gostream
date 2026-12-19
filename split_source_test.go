// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"math"
	"slices"
	"sync"
	"testing"
)

// Concurrent readers of a split source take every index exactly once, in
// chunks whose orders do not interleave.
func TestSplitSource_TakeCoversEveryIndexOnce(t *testing.T) {
	const n = 100_000
	s := &splitSource[int]{src: sliceSource(makeIntData(n))}
	var mu sync.Mutex
	var chunks [][]orderedData[int]
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for size := w + 1; ; size = size*3%1000 + 1 {
				c, ok := s.take(size)
				if !ok {
					return
				}
				mu.Lock()
				chunks = append(chunks, c)
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	slices.SortFunc(chunks, func(a, b []orderedData[int]) int { return int(a[0].order) - int(b[0].order) })
	next := 0
	for _, c := range chunks {
		for _, od := range c {
			if int(od.order) != next || od.data != next {
				t.Fatalf("got order %d, data %d; want %d", od.order, od.data, next)
			}
			next++
		}
	}
	if next != n {
		t.Fatalf("took %d elements, want %d", next, n)
	}
	if _, ok := s.take(1); ok {
		t.Error("take after exhaustion returned a chunk")
	}
}

func TestSplitSource_UsedOnlyForSizedSources(t *testing.T) {
	isSplit := func(s Stream[int]) bool {
		gs, ok := s.impl.(*genericStream[int])
		return ok && gs.split != nil
	}
	tests := map[string]struct {
		stream Stream[int]
		want   bool
	}{
		"Of":            {Of(1, 2, 3).Parallel(), true},
		"Range":         {Range(0, 10).Parallel(), true},
		"RangeClosed":   {RangeClosed(0, 10).Parallel(), true},
		"Of.Map":        {Of(1, 2, 3).Map(identity).Parallel(), false},
		"Of.Filter":     {Of(1, 2, 3).Filter(isEven).Parallel(), false},
		"Iterate.Limit": {Iterate(0, func(v int) int { return v + 1 }).Limit(3).Parallel(), false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			defer tt.stream.Close()
			if got := isSplit(tt.stream); got != tt.want {
				t.Errorf("split source = %v, want %v", got, tt.want)
			}
		})
	}
}

// A parallel range gives the same elements as a sequential one, also at the
// limits of its type, where the difference between the ends overflows it.
func TestRange_ParallelAtTheLimitsOfTheType(t *testing.T) {
	check := func(t *testing.T, name string, seq, par []int64) {
		t.Helper()
		if !slices.Equal(seq, par) {
			t.Errorf("%s: parallel %v... (%d elements), sequential %v... (%d elements)",
				name, par[:min(3, len(par))], len(par), seq[:min(3, len(seq))], len(seq))
		}
	}
	widen8 := func(s Stream[int8]) []int64 {
		return s.Map(func(v int8) int64 { return int64(v) }).ToSlice()
	}
	widenU8 := func(s Stream[uint8]) []int64 {
		return s.Map(func(v uint8) int64 { return int64(v) }).ToSlice()
	}
	check(t, "Range int8", widen8(Range[int8](math.MinInt8, math.MaxInt8)), widen8(Range[int8](math.MinInt8, math.MaxInt8).Parallel()))
	check(t, "RangeClosed int8", widen8(RangeClosed[int8](math.MinInt8, math.MaxInt8)), widen8(RangeClosed[int8](math.MinInt8, math.MaxInt8).Parallel()))
	check(t, "RangeClosed uint8", widenU8(RangeClosed[uint8](0, math.MaxUint8)), widenU8(RangeClosed[uint8](0, math.MaxUint8).Parallel()))
	check(t, "RangeClosed at MaxInt64",
		RangeClosed[int64](math.MaxInt64-2, math.MaxInt64).ToSlice(),
		RangeClosed[int64](math.MaxInt64-2, math.MaxInt64).Parallel().ToSlice())
	check(t, "empty Range", Range[int64](5, 5).ToSlice(), Range[int64](5, 5).Parallel().ToSlice())
	check(t, "empty RangeClosed", RangeClosed[int64](5, 4).ToSlice(), RangeClosed[int64](5, 4).Parallel().ToSlice())

	// Ranges longer than maxSplitSize fall back to a source goroutine.
	check(t, "Range up to MaxInt64",
		Range[int64](0, math.MaxInt64).Limit(3).ToSlice(),
		Range[int64](0, math.MaxInt64).Parallel().Limit(3).ToSlice())
	check(t, "Range over every int64",
		Range[int64](math.MinInt64, math.MaxInt64).Limit(3).ToSlice(),
		Range[int64](math.MinInt64, math.MaxInt64).Parallel().Limit(3).ToSlice())
	if got := RangeClosed[uint64](0, math.MaxUint64).Parallel().Limit(3).ToSlice(); !slices.Equal(got, []uint64{0, 1, 2}) {
		t.Errorf("RangeClosed over every uint64: got %v", got)
	}
}

// A split source has no goroutine, so an abandoned parallel stream made from
// one leaves nothing running even without Close.
func TestSplitSource_AbandonedWithoutCloseLeavesNoGoroutine(t *testing.T) {
	assertNoLeak(t, func() {
		_ = Of(makeIntData(1000)...).Parallel()
		_ = Range(0, 1000).Parallel()
	})
}

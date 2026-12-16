// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"cmp"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

type keyed struct {
	key int
	id  string
}

func compareKey(a, b keyed) int { return cmp.Compare(a.key, b.key) }

// Stream.Min and Stream.Max take a three-way comparison function, like
// Sorted and slices.SortFunc. Among equal elements, a sequential stream
// returns the first one, as Java does.
func TestStream_MinMaxWithCompare(t *testing.T) {
	data := []keyed{{2, "a"}, {1, "b"}, {3, "c"}, {1, "d"}, {3, "e"}}

	if got := Of(data...).Min(compareKey).Get(); got != (keyed{1, "b"}) {
		t.Errorf("Min = %v, want {1 b}", got)
	}
	if got := Of(data...).Max(compareKey).Get(); got != (keyed{3, "c"}) {
		t.Errorf("Max = %v, want {3 c}", got)
	}
	if got := Of(data...).Parallel().Min(compareKey).Get(); got.key != 1 {
		t.Errorf("parallel Min = %v, want key 1", got)
	}
	if got := Of(data...).Parallel().Max(compareKey).Get(); got.key != 3 {
		t.Errorf("parallel Max = %v, want key 3", got)
	}
	if Empty[keyed]().Min(compareKey).IsPresent() || Empty[keyed]().Parallel().Max(compareKey).IsPresent() {
		t.Error("Min/Max of an empty stream is present")
	}
}

func TestMinByMaxByCollector_WithCompare(t *testing.T) {
	data := []keyed{{2, "a"}, {1, "b"}, {3, "c"}, {1, "d"}, {3, "e"}}

	if got := CollectByCollector(Of(data...), MinByCollector(compareKey)).Get(); got != (keyed{1, "b"}) {
		t.Errorf("MinByCollector = %v, want {1 b}", got)
	}
	if got := CollectByCollector(Of(data...), MaxByCollector(compareKey)).Get(); got != (keyed{3, "c"}) {
		t.Errorf("MaxByCollector = %v, want {3 c}", got)
	}
}

// The top-level Min and Max accept any cmp.Ordered type and follow the
// built-in min and max: a NaN makes the result NaN.
func TestMinMax_Ordered(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		words := Of("pear", "apple", "zucchini", "fig")
		floats := Of(2.5, math.NaN(), -1.0)
		if parallel {
			words = words.Parallel()
			floats = floats.Parallel()
		}
		if got := Max(words).Get(); got != "zucchini" {
			t.Errorf("parallel=%v: Max(words) = %q, want zucchini", parallel, got)
		}
		if got := Min(floats).Get(); !math.IsNaN(got) {
			t.Errorf("parallel=%v: Min(floats with NaN) = %g, want NaN", parallel, got)
		}
	}
	if got := Min(Of("pear", "apple")).Get(); got != "apple" {
		t.Errorf("Min(words) = %q, want apple", got)
	}
	if got := Max(Of(2.5, math.NaN(), -1.0)).Get(); !math.IsNaN(got) {
		t.Errorf("Max(floats with NaN) = %g, want NaN", got)
	}
	if Max(Empty[string]()).IsPresent() {
		t.Error("Max of an empty stream is present")
	}
}

// Range and RangeClosed accept integer types only and must not overflow
// at the bounds of the type.
func TestRange_IntegerBounds(t *testing.T) {
	if got := RangeClosed(uint8(250), 255).ToSlice(); len(got) != 6 || got[5] != 255 {
		t.Errorf("RangeClosed(uint8(250), 255) = %v", got)
	}
	if got := RangeClosed(int8(math.MinInt8), math.MaxInt8).Count(); got != 256 {
		t.Errorf("RangeClosed(int8 min, max).Count() = %d, want 256", got)
	}
	if got := Range(int64(math.MaxInt64-2), math.MaxInt64).ToSlice(); len(got) != 2 || got[1] != math.MaxInt64-1 {
		t.Errorf("Range(MaxInt64-2, MaxInt64) = %v", got)
	}
	if got := RangeClosed(uint64(math.MaxUint64), math.MaxUint64).ToSlice(); len(got) != 1 {
		t.Errorf("RangeClosed(MaxUint64, MaxUint64) = %v", got)
	}
	if got := Range(-3, 2).Parallel().ToSlice(); len(got) != 5 || got[0] != -3 || got[4] != 1 {
		t.Errorf("Range(-3, 2).Parallel() = %v", got)
	}
	// Short-circuiting stops the iteration.
	if got := RangeClosed(0, math.MaxInt).Limit(3).Count(); got != 3 {
		t.Errorf("RangeClosed(0, MaxInt).Limit(3).Count() = %d, want 3", got)
	}
}

// Min and Max, as methods and as top-level functions, on random data of
// several sizes, sequential and parallel.
func TestMinMax_RandomData(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, seed))

	for _, size := range []int{0, 1, 1000} {
		data := make([]int, size)
		for i := range data {
			data[i] = r.Int()
		}

		for _, parallel := range []bool{false, true} {
			src := func() Stream[int] {
				s := Of(data...)
				if parallel {
					s = s.Parallel()
				}
				return s
			}
			ops := map[string]struct {
				f    func() *Optional[int]
				want func([]int) int
			}{
				"Stream.Min": {func() *Optional[int] { return src().Min(cmp.Compare[int]) }, slices.Min[[]int]},
				"Stream.Max": {func() *Optional[int] { return src().Max(cmp.Compare[int]) }, slices.Max[[]int]},
				"Min":        {func() *Optional[int] { return Min(src()) }, slices.Min[[]int]},
				"Max":        {func() *Optional[int] { return Max(src()) }, slices.Max[[]int]},
			}
			for name, op := range ops {
				t.Run(fmt.Sprintf("%s/size=%d/parallel=%v", name, size, parallel), func(t *testing.T) {
					got := op.f()
					if got.IsPresent() != (size > 0) {
						t.Fatalf("IsPresent() = %v, want %v", got.IsPresent(), size > 0)
					}
					if size > 0 && got.Get() != op.want(data) {
						t.Errorf("got %d, want %d", got.Get(), op.want(data))
					}
				})
			}
		}
	}
}

// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"cmp"
	"math/rand/v2"
	"slices"
	"testing"
)

type sortItem struct{ key, index int }

func byKeyOnly(a, b sortItem) int { return cmp.Compare(a.key, b.key) }

// sortItemData returns n elements whose keys repeat (few distinct keys), so that
// stability is observable, with index recording the encounter order.
func sortItemData(t *testing.T, n, keys int) []sortItem {
	t.Helper()
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	rng := rand.New(rand.NewPCG(seed, seed))
	data := make([]sortItem, n)
	for i := range data {
		data[i] = sortItem{key: rng.IntN(keys), index: i}
	}
	return data
}

func stableSorted(data []sortItem) []sortItem {
	want := slices.Clone(data)
	slices.SortStableFunc(want, byKeyOnly)
	return want
}

func TestSortStableFunc(t *testing.T) {
	for _, n := range []int{0, 1, 2, sortRunLength - 1, sortRunLength, sortRunLength + 1, 100, 1000, 12345} {
		data := sortItemData(t, n, 7)
		want := stableSorted(data)
		sortStableFunc(data, byKeyOnly)
		if !slices.Equal(data, want) {
			t.Errorf("n=%d: not a stable sort", n)
		}
	}
}

func TestParallelSort(t *testing.T) {
	for _, n := range []int{0, 1, 100, minParallelSortLength, 3*minParallelSortLength + 7, 100_000} {
		for _, k := range []int{1, 2, 3, 8, 13, 64} {
			data := sortItemData(t, n, 7)
			want := stableSorted(data)
			parallelSort(data, k, func(s []sortItem) { sortStableFunc(s, byKeyOnly) }, byKeyOnly)
			if !slices.Equal(data, want) {
				t.Errorf("n=%d, k=%d: not a stable sort", n, k)
			}
		}
	}
}

// As in Java, Sorted is stable: equal elements keep their encounter order,
// also after Parallel().
func TestStream_SortedIsStable(t *testing.T) {
	for _, n := range []int{0, 1, 1000, 100_000} {
		data := sortItemData(t, n, 10)
		want := stableSorted(data)
		t.Run("serial", func(t *testing.T) {
			if got := Of(data...).Sorted(byKeyOnly).ToSlice(); !slices.Equal(got, want) {
				t.Errorf("n=%d: not a stable sort", n)
			}
		})
		t.Run("parallel", func(t *testing.T) {
			if got := Of(data...).Parallel().Sorted(byKeyOnly).ToSlice(); !slices.Equal(got, want) {
				t.Errorf("n=%d: not a stable sort", n)
			}
		})
		t.Run("parallel after Filter", func(t *testing.T) {
			keep := func(v sortItem) bool { return v.index%3 != 0 }
			wantKept := slices.DeleteFunc(slices.Clone(want), func(v sortItem) bool { return !keep(v) })
			if got := Of(data...).Parallel().Filter(keep).Sorted(byKeyOnly).ToSlice(); !slices.Equal(got, wantKept) {
				t.Errorf("n=%d: not a stable sort", n)
			}
		})
	}
}

// As in Java, sorting a parallel stream gives a parallel stream, and the
// operations after Sorted see the sorted order.
func TestStream_SortedKeepsParallel(t *testing.T) {
	data := makeShuffledData(50_000)
	byValue := func(a, b int) int { return a - b }

	if Of(data...).Sorted(byValue).IsParallel() {
		t.Error("serial: Sorted returned a parallel stream")
	}
	if !Of(data...).Parallel().Sorted(byValue).IsParallel() {
		t.Error("parallel: Sorted returned a sequential stream")
	}
	if !Sorted(Of(data...).Parallel()).IsParallel() {
		t.Error("parallel: top-level Sorted returned a sequential stream")
	}

	want := makeIntData(len(data))
	if got := Of(data...).Parallel().Sorted(byValue).Map(identity).ToSlice(); !slices.Equal(got, want) {
		t.Error("parallel: Sorted.Map.ToSlice is not sorted")
	}
	if got := Sorted(Of(data...).Parallel()).ToSlice(); !slices.Equal(got, want) {
		t.Error("parallel: top-level Sorted.ToSlice is not sorted")
	}
	if got := Of(data...).Parallel().Sorted(byValue).FindFirst().Get(); got != 0 {
		t.Errorf("parallel: Sorted.FindFirst = %d, want 0", got)
	}
	if got := Of(data...).Parallel().Sorted(byValue).Limit(3).ToSlice(); len(got) != 3 {
		t.Errorf("parallel: Sorted.Limit(3) gave %d elements", len(got))
	}
}

// A panic in cmp while parallelSort sorts or merges on its own goroutines
// reaches the caller, and no goroutine is left running.
func TestStream_ParallelSortedPanicReachesCaller(t *testing.T) {
	data := makeShuffledData(100_000)
	t.Run("sorting a range", func(t *testing.T) {
		assertPanicsOnCaller(t, isBoom, func() {
			Of(data...).Parallel().Sorted(func(a, b int) int { boomAt(a); return a - b }).Count()
		})
	})
	t.Run("merging", func(t *testing.T) {
		// Sorted input: every range is already sorted, so cmp compares
		// elements on both sides of n/2 only when merging the ranges (if
		// n/2 is a range boundary, i.e. for an even number of ranges;
		// otherwise it panics while sorting the middle range).
		const n = 100_000
		assertPanicsOnCaller(t, isBoom, func() {
			Of(makeIntData(n)...).Parallel().Sorted(func(a, b int) int {
				if (a < n/2) != (b < n/2) {
					panic(errBoom)
				}
				return a - b
			}).Count()
		})
	})
}

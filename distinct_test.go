// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParallelDistinct_MatchesSequential(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	rng := rand.New(rand.NewPCG(seed, seed))

	sizes := []int{0, 1, 100, minParallelDistinctLength - 1, minParallelDistinctLength, 3*minParallelDistinctLength + 7, 100_000}
	for _, size := range sizes {
		for _, distinct := range []int{1, 10, max(size/2, 1), max(size, 1)} {
			data := make([]int, size)
			for i := range data {
				data[i] = rng.IntN(distinct)
			}
			want := distinctValues(data)
			for _, n := range []int{1, 2, 3, 8, 64} {
				got := parallelDistinct(data, n)
				if !slices.Equal(got, want) {
					t.Fatalf("size %d, %d distinct values, n %d: got %d elements, want %d",
						size, distinct, n, len(got), len(want))
				}
			}
		}
	}
}

func TestParallelDistinct_FloatsAndInterfaces(t *testing.T) {
	const n = 3 * minParallelDistinctLength
	floats := make([]float64, n)
	values := make([]any, n)
	for i := range n {
		switch i % 4 {
		case 0:
			floats[i] = math.NaN() // never equal to itself: every NaN is kept
		case 1:
			floats[i] = math.Copysign(0, -1) // -0 == +0
		default:
			floats[i] = float64(i % 100)
		}
		if i%2 == 0 {
			values[i] = i % 50
		} else {
			values[i] = fmt.Sprint(i % 50)
		}
	}

	gotFloats := parallelDistinct(floats, 8)
	wantFloats := distinctValues(floats)
	if len(gotFloats) != len(wantFloats) {
		t.Fatalf("floats: got %d elements, want %d", len(gotFloats), len(wantFloats))
	}
	for i := range gotFloats {
		g, w := gotFloats[i], wantFloats[i]
		if g != w && !(math.IsNaN(g) && math.IsNaN(w)) || math.Signbit(g) != math.Signbit(w) {
			t.Fatalf("floats[%d]: got %v, want %v", i, g, w)
		}
	}

	if got, want := parallelDistinct(values, 8), distinctValues(values); !slices.Equal(got, want) {
		t.Errorf("interfaces: got %v, want %v", got, want)
	}
}

// A parallel Distinct keeps the first occurrence of each value in encounter
// order, as the sequential one does, even when later occurrences arrive
// first.
func TestDistinct_ParallelKeepsEncounterOrder(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	rng := rand.New(rand.NewPCG(seed, seed))

	for _, size := range []int{0, 1, 100, 10_000, 200_000} {
		data := make([]int, size)
		for i := range data {
			data[i] = rng.IntN(max(size/3, 1))
		}
		want := Distinct(Of(data...)).ToSlice()

		t.Run(fmt.Sprintf("size=%d", size), func(t *testing.T) {
			// Delay the early elements so that later chunks arrive first.
			slow := func(v int) int {
				if v%101 == 0 {
					time.Sleep(time.Microsecond)
				}
				return v
			}
			tests := map[string]func() []int{
				"Of":  func() []int { return Distinct(Of(data...).Parallel()).ToSlice() },
				"Map": func() []int { return Distinct(Of(data...).Parallel().Map(slow)).ToSlice() },
				"FindFirst": func() []int {
					if o := Distinct(Of(data...).Parallel().Map(slow)).FindFirst(); o.IsPresent() {
						return []int{o.Get()}
					}
					return []int{}
				},
				"Sequential": func() []int { return Distinct(Of(data...).Parallel().Map(slow)).Sequential().ToSlice() },
			}
			for name, f := range tests {
				w := want
				if name == "FindFirst" {
					w = want[:min(1, len(want))]
				}
				if got := f(); !slices.Equal(got, w) {
					t.Errorf("%s: got %d elements, want %d, or they differ in order", name, len(got), len(w))
				}
			}
		})
	}
}

func TestDistinct_ParallelResult(t *testing.T) {
	data := make([]int, 50_000)
	for i := range data {
		data[i] = i % 1000
	}

	s := Distinct(Of(data...).Parallel().Filter(func(v int) bool { return v%2 == 0 }))
	if !s.IsParallel() {
		t.Fatal("a parallel Distinct returned a sequential stream")
	}
	got := s.Map(func(v int) int { return v * 10 }).ToSlice()
	want := make([]int, 0, 500)
	for v := 0; v < 1000; v += 2 {
		want = append(want, v*10)
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	if got := Distinct(Of(data...).Parallel()).FindFirst(); !got.IsPresent() || got.Get() != 0 {
		t.Errorf("FindFirst: got %v, want 0", got)
	}
	if got := Distinct(Of(data...).Parallel()).Count(); got != 1000 {
		t.Errorf("Count: got %d, want 1000", got)
	}
}

// A non-parallel genericStream (after Sequential) keeps the lazy Distinct
// stage, so it still works on an infinite stream.
func TestDistinct_SequentialAfterParallelIsLazy(t *testing.T) {
	naturals := Iterate(0, func(v int) int { return v + 1 })
	s := Distinct(naturals.Parallel().Map(func(v int) int { return v / 2 }).Sequential())
	if got, want := s.Limit(5).ToSlice(), []int{0, 1, 2, 3, 4}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestDistinct_ParallelUnhashablePanicReachesCallerInLargeInput(t *testing.T) {
	data := make([]any, 3*minParallelDistinctLength)
	for i := range data {
		data[i] = i
	}
	data[len(data)/2] = []int{1}
	assertPanicsOnCaller(t,
		func(r any) bool { return strings.Contains(fmt.Sprint(r), "unhashable") },
		func() { Distinct(Of(data...).Parallel()).Count() })
}

// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"slices"
	"testing"
)

// A parallel FlatMap iterates sequential inner streams on its own goroutine
// and packs the elements of several of them into one chunk. Encounter order
// must survive empty inner streams, inner streams larger than a chunk, and
// parallel inner streams mixed in.
func TestFlatMap_ParallelEncounterOrder(t *testing.T) {
	inner := func(v int) Stream[int] {
		switch v % 5 {
		case 0:
			return Empty[int]()
		case 1:
			return Of(v)
		case 2:
			return Range(v*10_000, v*10_000+3000) // larger than a chunk
		case 3:
			return Range(0, v%7).Map(func(i int) int { return v + i })
		default:
			return Range(v, v+50).Parallel()
		}
	}
	var want []int
	for v := range 500 {
		want = append(want, inner(v).ToSlice()...)
	}

	assertNoLeak(t, func() {
		got := Of(intRange(500)...).Parallel().FlatMap(inner).ToSlice()
		if !slices.Equal(got, want) {
			t.Errorf("got %d elements, want %d; first difference at %d",
				len(got), len(want), firstDifference(got, want))
		}
	})
}

func firstDifference(a, b []int) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

// An infinite sequential inner stream is suspended once the request is
// answered, and stopped when downstream has finished.
func TestFlatMap_ParallelInfiniteSequentialInnerStream(t *testing.T) {
	inc := func(v int) int { return v + 1 }
	tests := map[string]func() []int{
		"Limit": func() []int {
			return Of(1, 2).Parallel().FlatMap(func(v int) Stream[int] {
				return Iterate(v*100, inc)
			}).Limit(5).ToSlice()
		},
		"TakeWhile": func() []int {
			return Of(1, 2).Parallel().FlatMap(func(v int) Stream[int] {
				return Iterate(v*100, inc)
			}).TakeWhile(func(v int) bool { return v < 105 }).ToSlice()
		},
	}
	want := []int{100, 101, 102, 103, 104}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			assertNoLeak(t, func() {
				assertReturns(t, func() {
					if got := f(); !slices.Equal(got, want) {
						t.Errorf("got %v, want %v", got, want)
					}
				})
			})
		})
	}
}

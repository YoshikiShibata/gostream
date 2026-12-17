// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"slices"
	"sort"
	"sync/atomic"
	"testing"
	"time"
)

func TestStream_MapMulti_ExpandsElements(t *testing.T) {
	// Emit v and v*10 for each element (2-to-many).
	got := Of(1, 2, 3).
		MapMulti(func(v int, emit func(int)) {
			emit(v)
			emit(v * 10)
		}).
		ToSlice()
	want := []int{1, 10, 2, 20, 3, 30}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestStream_MapMulti_FiltersElements(t *testing.T) {
	// Emit only when v > 2 (many-to-0-or-1).
	got := Of(1, 2, 3, 4, 5).
		MapMulti(func(v int, emit func(int)) {
			if v > 2 {
				emit(v)
			}
		}).
		ToSlice()
	want := []int{3, 4, 5}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestStream_MapMulti_TypeChanging(t *testing.T) {
	// Stream[string] -> Stream[rune] (like a lightweight flat-map).
	got := Of("ab", "cd").
		MapMulti(func(s string, emit func(rune)) {
			for _, r := range s {
				emit(r)
			}
		}).
		ToSlice()
	want := []rune{'a', 'b', 'c', 'd'}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestStream_MapMulti_EmptyInput(t *testing.T) {
	got := Of[int]().
		MapMulti(func(v int, emit func(int)) { emit(v) }).
		ToSlice()
	if got != nil {
		t.Errorf("got %v, want nil", got)
	}
}

func TestStream_MapMulti_Parallel(t *testing.T) {
	// Element set is preserved (order may differ under parallel).
	data := []int{1, 2, 3, 4, 5}
	got := Of(data...).Parallel().
		MapMulti(func(v int, emit func(int)) {
			emit(v)
			emit(v * 10)
		}).
		ToSlice()

	sort.Ints(got)
	want := []int{1, 2, 3, 4, 5, 10, 20, 30, 40, 50}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestStream_MapMulti_LimitStopsEarly(t *testing.T) {
	// Ensure the seqStream fast-path honours downstream termination.
	got := Iterate(1, func(v int) int { return v + 1 }).
		MapMulti(func(v int, emit func(int)) {
			emit(v)
			emit(-v)
		}).
		Limit(5).
		ToSlice()
	want := []int{1, -1, 2, -2, 3}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// A parallel MapMulti packs the elements emitted for several upstream
// elements into one chunk, and splits those of one element across chunks.
// Encounter order must survive both, and elements that emit nothing.
func TestStream_MapMulti_ParallelEncounterOrder(t *testing.T) {
	mapper := func(v int, emit func(int)) {
		switch v % 4 {
		case 0: // nothing
		case 1:
			emit(v)
		case 2:
			for i := range 3000 { // larger than a chunk
				emit(v*10_000 + i)
			}
		default:
			for i := range v % 7 {
				emit(v + i)
			}
		}
	}
	want := Of(intRange(500)...).MapMulti(mapper).ToSlice()

	assertNoLeak(t, func() {
		got := Of(intRange(500)...).Parallel().MapMulti(mapper).ToSlice()
		if !slices.Equal(got, want) {
			t.Errorf("got %d elements, want %d; first difference at %d",
				len(got), len(want), firstDifference(got, want))
		}
	})
}

// A parallel MapMulti buffers everything the mapper emits for one element,
// so the mapper never runs after the terminal op returns, and a panic it
// raises after emitting the elements that Limit needs still reaches the
// caller, as in Java.
func TestStream_MapMulti_ParallelMapperFinishesBeforeTerminalReturns(t *testing.T) {
	t.Run("callback", func(t *testing.T) {
		var finished atomic.Bool
		assertNoLeak(t, func() {
			Of(1, 2).Parallel().MapMulti(func(v int, emit func(int)) {
				emit(v)
				time.Sleep(10 * time.Millisecond)
				finished.Store(true)
			}).Limit(1).ToSlice()
		})
		if !finished.Load() {
			t.Error("the mapper was still running after ToSlice returned")
		}
	})
	t.Run("panic", func(t *testing.T) {
		assertNoLeak(t, func() {
			defer func() {
				if r := recover(); r != "boom" {
					t.Errorf("recovered %v, want boom", r)
				}
			}()
			Of(1, 2).Parallel().MapMulti(func(v int, emit func(int)) {
				emit(v)
				panic("boom")
			}).Limit(1).ToSlice()
		})
	})
}

// A mapper that emits fewer elements than it reads (filters) must not make
// MapMulti or FlatMap read elements of upstream that Limit does not need,
// like Filter: here, reading a fourth element blocks forever.
func TestParallel_FilteringMapperDoesNotReadAheadOfLimit(t *testing.T) {
	odd := func(v int) bool { return v%2 == 1 }
	tests := map[string]func(s Stream[int]) Stream[int]{
		"Filter": func(s Stream[int]) Stream[int] { return s.Filter(odd) },
		"MapMulti": func(s Stream[int]) Stream[int] {
			return s.MapMulti(func(v int, emit func(int)) {
				if odd(v) {
					emit(v)
				}
			})
		},
		"FlatMap": func(s Stream[int]) Stream[int] {
			return s.FlatMap(func(v int) Stream[int] {
				if odd(v) {
					return Of(v)
				}
				return Empty[int]()
			})
		},
	}
	for name, op := range tests {
		t.Run(name, func(t *testing.T) {
			c := make(chan int, 3)
			c <- 1
			c <- 2
			c <- 3
			// Let the source goroutine, which may be waiting for a
			// fourth element, end after the test.
			defer close(c)
			assertReturns(t, func() {
				got := op(Generate(func() int { return <-c }).Parallel()).Limit(2).ToSlice()
				if want := []int{1, 3}; !slices.Equal(got, want) {
					t.Errorf("got %v, want %v", got, want)
				}
			})
		})
	}
}

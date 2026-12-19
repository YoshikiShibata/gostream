// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// errBoom is the panic value used by the callbacks below. Comparing the
// recovered value with it checks that the original value reaches the
// caller unchanged.
var errBoom = errors.New("boom")

const panicAt = 500

func boomAt(v int) int {
	if v == panicAt {
		panic(errBoom)
	}
	return v
}

func boomPredicate(result bool) func(int) bool {
	return func(v int) bool {
		boomAt(v)
		return result
	}
}

func isBoom(r any) bool { return r == errBoom }

// assertPanicsOnCaller runs f, which must panic on the caller's goroutine
// with a value accepted by check, and must leave no goroutine running.
func assertPanicsOnCaller(t *testing.T, check func(any) bool, f func()) {
	t.Helper()
	assertNoLeak(t, func() {
		defer func() {
			t.Helper()
			r := recover()
			if r == nil {
				t.Error("did not panic")
				return
			}
			if !check(r) {
				t.Errorf("panic = %v (%T), not the callback's panic value", r, r)
			}
		}()
		f()
	})
}

// A panic in a user callback running in a pipeline goroutine must not
// crash the program: the pipeline is cancelled and the terminal operation
// re-panics with the same value on the caller's goroutine, as a sequential
// stream would.
func TestParallel_CallbackPanicReachesCaller(t *testing.T) {
	const n = 1000
	src := func() Stream[int] { return Of(intRange(n)...).Parallel() }
	infinite := func() Stream[int] { return Iterate(0, func(v int) int { return v + 1 }).Parallel() }
	nop := func(int) {}

	tests := map[string]func(){
		// Intermediate operations.
		"Filter":    func() { src().Filter(boomPredicate(true)).Count() },
		"Map":       func() { src().Map(boomAt).Count() },
		"Peek":      func() { src().Peek(func(v int) { boomAt(v) }).Count() },
		"TakeWhile": func() { src().TakeWhile(boomPredicate(true)).Count() },
		"DropWhile": func() { src().DropWhile(boomPredicate(true)).Count() },
		"MapMulti": func() {
			src().MapMulti(func(v int, emit func(int)) { emit(boomAt(v)) }).Count()
		},
		"FlatMap": func() {
			src().FlatMap(func(v int) Stream[int] { return Of(boomAt(v)) }).Count()
		},
		"FlatMap inner sequential stream": func() {
			// The inner stream is iterated on the FlatMap goroutine.
			src().FlatMap(func(v int) Stream[int] { return Of(v, v).Map(boomAt) }).Count()
		},
		"FlatMap inner parallel stream": func() {
			src().FlatMap(func(v int) Stream[int] { return Of(v).Parallel().Map(boomAt) }).Count()
		},
		"Map after Concat": func() { Concat(src(), Of(intRange(n)...)).Map(boomAt).Count() },
		"Map before Concat": func() {
			Concat(Of(intRange(n)...), src().Map(boomAt)).Count()
		},
		"Map.Filter.ToSlice": func() { src().Map(boomAt).Filter(func(int) bool { return true }).ToSlice() },

		// Infinite sources: the pipeline must stop by itself.
		"infinite Map":            func() { infinite().Map(boomAt).ForEach(nop) },
		"infinite Filter":         func() { infinite().Filter(boomPredicate(false)).FindAny() },
		"infinite Filter.Limit":   func() { infinite().Filter(boomPredicate(true)).Limit(n).Count() },
		"infinite ForEach":        func() { infinite().ForEach(func(v int) { boomAt(v) }) },
		"infinite Map.FindFirst":  func() { infinite().Map(boomAt).Filter(func(int) bool { return false }).FindFirst() },
		"infinite MapMulti.Count": func() { infinite().MapMulti(func(v int, emit func(int)) { emit(boomAt(v)) }).Count() },

		// Callbacks of the sequential stage feeding Parallel() run in the
		// source goroutine.
		"source Map":     func() { Of(intRange(n)...).Map(boomAt).Parallel().Count() },
		"source Iterate": func() { Iterate(0, func(v int) int { return boomAt(v) + 1 }).Parallel().Limit(n).Count() },

		// Terminal operations.
		"ForEach":            func() { src().ForEach(func(v int) { boomAt(v) }) },
		"ForEach sequential": func() { src().Sequential().ForEach(func(v int) { boomAt(v) }) },
		"Reduce": func() {
			// Reduce combines a chunk's elements in a balanced tree, so
			// panicAt may be the first argument.
			src().Reduce(0, func(a, b int) int { boomAt(a); boomAt(b); return a + b })
		},
		"ReduceToOptional": func() {
			// panicAt is the first argument when it begins a chunk or a
			// subtree of one.
			src().ReduceToOptional(func(a, b int) int { boomAt(a); boomAt(b); return a + b })
		},
		"Min":       func() { src().Min(func(a, b int) int { boomAt(a); boomAt(b); return a - b }) },
		"Max":       func() { src().Max(func(a, b int) int { boomAt(a); boomAt(b); return a - b }) },
		"AnyMatch":  func() { src().AnyMatch(boomPredicate(false)) },
		"AllMatch":  func() { src().AllMatch(boomPredicate(true)) },
		"NoneMatch": func() { src().NoneMatch(boomPredicate(false)) },
		"Sorted": func() {
			src().Sorted(func(a, b int) int { boomAt(a); return a - b }).Count()
		},
		"ReduceWith accumulator": func() {
			src().ReduceWith(0, func(a, b int) int { boomAt(b); return a + b }, func(a, b int) int { return a + b })
		},
		"ReduceWith combiner": func() {
			src().ReduceWith(0, func(a, b int) int { return a + b }, func(a, b int) int { panic(errBoom) })
		},
		"Collect accumulator": func() {
			src().Collect(
				func() []int { return nil },
				func(s []int, v int) { boomAt(v) },
				func(a, b []int) {})
		},
		"Collect supplier": func() {
			src().Collect(
				func() []int { panic(errBoom) },
				func(s []int, v int) {},
				func(a, b []int) {})
		},
		"Collect combiner": func() {
			src().Collect(
				func() []int { return nil },
				func(s []int, v int) {},
				func(a, b []int) { panic(errBoom) })
		},
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			if strings.HasSuffix(name, " combiner") && goMaxProcs == 1 {
				// A single worker reduces a single chunk, so, as in
				// Java, the combiner is never called.
				t.Skip("the combiner is not called with GOMAXPROCS=1")
			}
			assertPanicsOnCaller(t, isBoom, f)
		})
	}
}

func TestDistinct_ParallelUnhashablePanicReachesCaller(t *testing.T) {
	assertPanicsOnCaller(t,
		func(r any) bool { return strings.Contains(fmt.Sprint(r), "unhashable") },
		func() { Distinct(Of[any](1, []int{2}, 3).Parallel()).Count() })
}

// The duplicate key may be found by the accumulator (both elements reach
// the same worker) or by the combiner (different workers); either way the
// panic must reach the caller.
func TestToUniqueKeysMapCollector_ParallelDuplicateKeyPanics(t *testing.T) {
	data := intRange(1000)
	data = append(data, panicAt)
	for range 20 {
		assertPanicsOnCaller(t,
			func(r any) bool { return r == fmt.Sprintf("duplicated key: %v", panicAt) },
			func() {
				CollectByCollector(Of(data...).Parallel(),
					ToUniqueKeysMapCollector(identity, identity))
			})
	}
}

// After a panic, the stream behaves like any consumed stream.
func TestParallel_CallbackPanicThenReuseIsDetected(t *testing.T) {
	s := Of(intRange(10)...).Parallel()
	m := s.Map(func(v int) int { panic(errBoom) })
	assertPanicsOnCaller(t, isBoom, func() { m.Count() })
	assertPanicsWith(t, consumedMessage, func() { m.Count() })
}

// FlatMap's mapper may return a parallel stream that has already been
// consumed. That must panic with the usual message on the caller's
// goroutine, not crash the program.
func TestFlatMap_ParallelConsumedInnerStreamPanics(t *testing.T) {
	isConsumed := func(r any) bool { return r == consumedMessage }
	t.Run("consumed before", func(t *testing.T) {
		assertPanicsOnCaller(t, isConsumed, func() {
			inner := Of(1, 2).Parallel()
			inner.Count()
			Of(1).Parallel().FlatMap(func(int) Stream[int] { return inner }).Count()
		})
	})
	t.Run("returned twice", func(t *testing.T) {
		assertPanicsOnCaller(t, isConsumed, func() {
			inner := Of(1, 2).Parallel()
			Of(1, 2).Parallel().FlatMap(func(int) Stream[int] { return inner }).Count()
		})
	})
}

// A read error of FileLines happens in the source goroutine of a parallel
// stream. It must reach the caller as the same wrapped error.
func TestFileLines_ParallelReadErrorReachesCaller(t *testing.T) {
	path := filepath.Join(t.TempDir(), "too_long.txt")
	long := strings.Repeat("x", maxLineLength+1)
	if err := os.WriteFile(path, []byte("first\n"+long+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	assertPanicsOnCaller(t,
		func(r any) bool {
			err, ok := r.(error)
			return ok && errors.Is(err, bufio.ErrTooLong)
		},
		func() {
			s, err := FileLines(path)
			if err != nil {
				t.Fatal(err)
			}
			s.Parallel().Count()
		})
}

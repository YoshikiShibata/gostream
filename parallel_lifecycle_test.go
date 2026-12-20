// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// assertNoLeak runs f with a unique pprof label and fails if any goroutine
// started (directly or indirectly) by f is still running shortly after f
// returns. Pipeline goroutines may need a moment to observe that their
// channels were closed, so the check polls with a bounded deadline instead
// of asserting after a fixed sleep.
func assertNoLeak(t *testing.T, f func()) {
	t.Helper()
	value := "leak/" + t.Name()
	pprof.Do(context.Background(), pprof.Labels(noGoroutineLabelKey, value), func(context.Context) {
		f()
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		n := labeledGoroutines(t, value)
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("%d goroutine stack(s) still running after the operation finished:\n%s",
				n, labeledStacks(t, value))
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// labeledStacks returns the debug=1 goroutine profile entries carrying the
// given label value, for diagnosing a leak.
func labeledStacks(t *testing.T, value string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&buf, 1); err != nil {
		t.Fatal(err)
	}
	needle := `"` + noGoroutineLabelKey + `":"` + value + `"`
	var out strings.Builder
	for entry := range strings.SplitSeq(buf.String(), "\n\n") {
		if strings.Contains(entry, needle) {
			out.WriteString(entry)
			out.WriteString("\n\n")
		}
	}
	return out.String()
}

// fakeStream returns a parallel Stream whose genericStream delivers ods in
// exactly the given order, one element per request. It makes encounter
// order bugs reproducible without depending on goroutine scheduling.
func fakeStream(ods ...orderedData[int]) Stream[int] {
	chunks := make([][]orderedData[int], len(ods))
	for i, od := range ods {
		chunks[i] = []orderedData[int]{od}
	}
	return fakeChunkStream(chunks...)
}

// fakeChunkStream is fakeStream for chunks, one chunk per request.
func fakeChunkStream(chunks ...[]orderedData[int]) Stream[int] {
	nextReq := make(chan int, 1)
	nextData := make(chan []orderedData[int], 2)
	go func() {
		for _, c := range chunks {
			if _, ok := <-nextReq; !ok {
				break
			}
			nextData <- c
		}
		close(nextData)
		for range nextReq {
		}
	}()
	return Stream[int]{impl: &genericStream[int]{
		parallel:      true,
		parallelCount: 1,
		nextReq:       nextReq,
		nextData:      nextData,
	}}
}

func intRange(n int) []int { return makeIntData(n) }

func identity(v int) int { return v }

// --- 1. Parallel() on a non-parallel genericStream ---

func TestParallel_AfterNonParallelGenericStream(t *testing.T) {
	const n = 1000
	tests := map[string]func() Stream[int]{
		"Parallel.Sequential.Parallel": func() Stream[int] {
			return Of(intRange(n)...).Parallel().Sequential().Parallel()
		},
		"Distinct.Parallel": func() Stream[int] {
			return Distinct(Of(intRange(n)...).Parallel()).Parallel()
		},
		"Concat.Parallel": func() Stream[int] {
			return Concat(Of(intRange(n/2)...).Parallel(), Of(intRange(n/2)...)).Parallel()
		},
		"MapMulti.Parallel": func() Stream[int] {
			return Of(intRange(n)...).Parallel().MapMulti(func(v int, emit func(int)) { emit(v) }).Parallel()
		},
		"FlatMap.Parallel": func() Stream[int] {
			return Of(intRange(n)...).Parallel().FlatMap(func(v int) Stream[int] { return Of(v) }).Parallel()
		},
	}
	for name, s := range tests {
		t.Run(name, func(t *testing.T) {
			assertNoLeak(t, func() {
				if got := s().Count(); got != n {
					t.Errorf("Count() = %d, want %d", got, n)
				}
			})
		})
	}
}

// --- 2./3./4. Goroutines must end after full consumption and short-circuit ---

func TestParallel_NoLeakAfterFullConsumption(t *testing.T) {
	const n = 1000
	src := func() Stream[int] { return Of(intRange(n)...).Parallel() }
	tests := map[string]func() int{
		"Filter.Count":   func() int { return src().Filter(func(int) bool { return true }).Count() },
		"Map.ToSlice":    func() int { return len(src().Map(identity).ToSlice()) },
		"Map.Count":      func() int { return src().Map(identity).Count() },
		"Map.Filter.Sum": func() int { return len(src().Map(identity).Filter(func(int) bool { return true }).ToSlice()) },
		"MapMulti.Count": func() int { return src().MapMulti(func(v int, emit func(int)) { emit(v) }).Count() },
		"FlatMap.Count":  func() int { return src().FlatMap(func(v int) Stream[int] { return Of(v) }).Count() },
		"Distinct.Count": func() int { return Distinct(src()).Count() },
		"Concat.Count":   func() int { return Concat(src(), Of(intRange(n)...)).Count() / 2 },
		"Limit.Count":    func() int { return src().Limit(n).Count() },
		"Skip.Count":     func() int { return src().Skip(0).Count() },
		"TakeWhile.Count": func() int {
			return src().TakeWhile(func(int) bool { return true }).Count()
		},
		"DropWhile.Count": func() int {
			return src().DropWhile(func(int) bool { return false }).Count()
		},
		"Sequential.Count": func() int { return src().Sequential().Count() },
		"Sorted.Count":     func() int { return src().Sorted(func(a, b int) int { return a - b }).Count() },
		"ReduceWith": func() int {
			return src().ReduceWith(0, func(c, _ int) int { return c + 1 }, func(a, b int) int { return a + b })
		},
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			assertNoLeak(t, func() {
				if got := f(); got != n {
					t.Errorf("got %d, want %d", got, n)
				}
			})
		})
	}
}

func TestParallel_NoLeakAfterShortCircuit(t *testing.T) {
	const n = 1000
	src := func() Stream[int] { return Of(intRange(n)...).Parallel() }
	// An infinite source only terminates if the short-circuit is
	// propagated all the way upstream.
	infinite := func() Stream[int] { return Iterate(0, func(v int) int { return v + 1 }).Parallel() }
	isBig := func(v int) bool { return v >= n/2 }

	tests := map[string]func(t *testing.T){
		"AnyMatch": func(t *testing.T) {
			if !src().AnyMatch(isBig) {
				t.Error("AnyMatch = false")
			}
		},
		"Map.AnyMatch": func(t *testing.T) {
			if !src().Map(identity).AnyMatch(isBig) {
				t.Error("AnyMatch = false")
			}
		},
		"Map.AllMatch": func(t *testing.T) {
			if src().Map(identity).AllMatch(func(v int) bool { return v < 10 }) {
				t.Error("AllMatch = true")
			}
		},
		"Map.NoneMatch": func(t *testing.T) {
			if src().Map(identity).NoneMatch(isBig) {
				t.Error("NoneMatch = true")
			}
		},
		"Map.FindAny": func(t *testing.T) {
			if !src().Map(identity).FindAny().IsPresent() {
				t.Error("FindAny is empty")
			}
		},
		"Limit.Count": func(t *testing.T) {
			if got := src().Limit(5).Count(); got != 5 {
				t.Errorf("Count = %d, want 5", got)
			}
		},
		"Limit.Sorted.ToSlice": func(t *testing.T) {
			if got := len(src().Limit(5).Sorted(func(a, b int) int { return a - b }).ToSlice()); got != 5 {
				t.Errorf("len = %d, want 5", got)
			}
		},
		"TakeWhile.Count": func(t *testing.T) {
			src().TakeWhile(func(v int) bool { return v < 10 }).Count()
		},
		"Infinite.Limit.ToSlice": func(t *testing.T) {
			if got := len(infinite().Limit(5).ToSlice()); got != 5 {
				t.Errorf("len = %d, want 5", got)
			}
		},
		"Infinite.Map.Limit.ToSlice": func(t *testing.T) {
			if got := len(infinite().Map(identity).Limit(5).ToSlice()); got != 5 {
				t.Errorf("len = %d, want 5", got)
			}
		},
		"Infinite.MapMulti.Limit.Count": func(t *testing.T) {
			if got := infinite().MapMulti(func(v int, emit func(int)) { emit(v); emit(v) }).Limit(5).Count(); got != 5 {
				t.Errorf("Count = %d, want 5", got)
			}
		},
		"Infinite.FlatMap.Limit.Count": func(t *testing.T) {
			if got := infinite().FlatMap(func(v int) Stream[int] { return Of(v, v) }).Limit(5).Count(); got != 5 {
				t.Errorf("Count = %d, want 5", got)
			}
		},
		"Infinite.Map.AnyMatch": func(t *testing.T) {
			if !infinite().Map(identity).AnyMatch(isBig) {
				t.Error("AnyMatch = false")
			}
		},
		"Concat.Limit.Count": func(t *testing.T) {
			if got := Concat(src(), src()).Limit(3).Count(); got != 3 {
				t.Errorf("Count = %d, want 3", got)
			}
		},
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			assertNoLeak(t, func() { f(t) })
		})
	}
}

// --- 5. Concat keeps encounter order ---

func TestConcat_ParallelEncounterOrder(t *testing.T) {
	// a delivers orders 5, 0, 1 (orders need not be contiguous after a
	// Filter): the last arrival does not carry the largest order, so b's
	// offset must be computed from the maximum. An offset based on the
	// last arrival (2) would sort b's elements before a's element 12.
	a := fakeStream(
		orderedData[int]{order: 5, data: 12},
		orderedData[int]{order: 0, data: 10},
		orderedData[int]{order: 1, data: 11},
	)
	b := Of(20, 21, 22)

	assertNoLeak(t, func() {
		got := Concat(a, b).ToSlice()
		want := []int{10, 11, 12, 20, 21, 22}
		if !slices.Equal(got, want) {
			t.Errorf("Concat = %v, want %v", got, want)
		}
	})
}

// --- 6. Close on a parallel stream ---

func TestParallel_CloseAbandonedStream(t *testing.T) {
	tests := map[string]func() Stream[int]{
		"Parallel":          func() Stream[int] { return Of(intRange(100)...).Parallel() },
		"Parallel.Filter":   func() Stream[int] { return Of(intRange(100)...).Parallel().Filter(isEven) },
		"Parallel.Map":      func() Stream[int] { return Of(intRange(100)...).Parallel().Map(identity) },
		"Parallel.MapMulti": func() Stream[int] { return Of(1).Parallel().MapMulti(func(v int, emit func(int)) { emit(v) }) },
		"Parallel.FlatMap":  func() Stream[int] { return Of(1).Parallel().FlatMap(func(v int) Stream[int] { return Of(v) }) },
		"Parallel.Limit":    func() Stream[int] { return Of(intRange(100)...).Parallel().Limit(10) },
		"Infinite.Parallel": func() Stream[int] {
			return Iterate(0, func(v int) int { return v + 1 }).Parallel()
		},
		"Concat": func() Stream[int] { return Concat(Of(1).Parallel(), Of(2).Parallel()) },
		// Sorted reads and sorts its input when it is called (on several
		// goroutines for this size), then feeds a new parallel source.
		"Parallel.Sorted": func() Stream[int] {
			return Of(makeShuffledData(20_000)...).Parallel().Sorted(func(a, b int) int { return a - b })
		},
	}
	for name, s := range tests {
		t.Run(name, func(t *testing.T) {
			assertNoLeak(t, func() {
				closed := 0
				st := s().OnClose(func() { closed++ })
				st.Close()
				st.Close() // idempotent
				if closed != 1 {
					t.Errorf("close handler ran %d times, want 1", closed)
				}
			})
		})
	}
}

func TestParallel_CloseAfterTerminalOperation(t *testing.T) {
	assertNoLeak(t, func() {
		s := Of(intRange(100)...).Parallel()
		if got := s.Count(); got != 100 {
			t.Errorf("Count = %d, want 100", got)
		}
		s.Close() // must not panic
	})
}

func TestFileLines_ParallelCloseWithoutConsuming(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lines.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("line\n", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	assertNoLeak(t, func() {
		s, err := FileLines(path)
		if err != nil {
			t.Fatal(err)
		}
		s.Parallel().Close()
	})
}

func TestFileLines_ParallelShortCircuit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lines.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("line\n", 10000)), 0o644); err != nil {
		t.Fatal(err)
	}
	assertNoLeak(t, func() {
		s, err := FileLines(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if got := s.Parallel().Map(strings.ToUpper).Limit(3).Count(); got != 3 {
			t.Errorf("Count = %d, want 3", got)
		}
	})
}

// --- 8. FindFirst returns the first element in encounter order ---

func TestFindFirst_ParallelEncounterOrder(t *testing.T) {
	s := fakeStream(
		orderedData[int]{order: 5, data: 105},
		orderedData[int]{order: 3, data: 103},
		orderedData[int]{order: 0, data: 100},
		orderedData[int]{order: 7, data: 107},
	)
	assertNoLeak(t, func() {
		if got := s.FindFirst(); !got.IsPresent() || got.Get() != 100 {
			t.Errorf("FindFirst = %v, want Optional[100]", got)
		}
	})
}

func TestFindFirst_ParallelAfterMap(t *testing.T) {
	assertNoLeak(t, func() {
		got := Of(intRange(1000)...).Parallel().Map(identity).Filter(func(v int) bool { return v >= 300 }).FindFirst()
		if !got.IsPresent() || got.Get() != 300 {
			t.Errorf("FindFirst = %v, want Optional[300]", got)
		}
	})
}

// --- 10. Reusing a consumed parallel stream panics with a clear message ---

func TestParallel_ReuseIsDetected(t *testing.T) {
	const want = "stream has already been operated upon or closed"
	tests := map[string]func(s Stream[int]){
		"Count":    func(s Stream[int]) { s.Count() },
		"Filter":   func(s Stream[int]) { s.Filter(isEven) },
		"Map":      func(s Stream[int]) { s.Map(identity) },
		"Parallel": func(s Stream[int]) { s.Parallel() },
	}
	for name, second := range tests {
		t.Run("after Count/"+name, func(t *testing.T) {
			s := Of(1, 2, 3).Parallel()
			s.Count()
			assertPanicsWith(t, want, func() { second(s) })
		})
		t.Run("after Close/"+name, func(t *testing.T) {
			s := Of(1, 2, 3).Parallel()
			s.Close()
			assertPanicsWith(t, want, func() { second(s) })
		})
		t.Run("after Filter/"+name, func(t *testing.T) {
			s := Of(1, 2, 3).Parallel()
			derived := s.Filter(isEven)
			assertPanicsWith(t, want, func() { second(s) })
			derived.Count()
		})
	}
}

func assertPanicsWith(t *testing.T, want string, f func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Errorf("did not panic, want %q", want)
			return
		}
		if msg, ok := r.(string); !ok || msg != want {
			t.Errorf("panic = %v, want %q", r, want)
		}
	}()
	f()
}

// --- A single requester downstream of a multi-worker stage ---

// Stages such as Limit, Sequential, Distinct and Concat send one request
// at a time. When upstream is exhausted, the worker of the stage above
// that takes the last request must not leave its sibling workers waiting
// for requests that will never come.
func TestParallel_SingleRequesterAfterMultiWorkerStage(t *testing.T) {
	const n = 10
	mapped := func() Stream[int] { return Of(intRange(n)...).Parallel().Map(identity) }
	filtered := func() Stream[int] { return Of(intRange(n)...).Parallel().Filter(func(int) bool { return true }) }
	tests := map[string]func() int{
		"Map.Limit":            func() int { return len(mapped().Limit(100).ToSlice()) },
		"Map.Skip":             func() int { return mapped().Skip(0).Count() },
		"Map.TakeWhile":        func() int { return mapped().TakeWhile(func(int) bool { return true }).Count() },
		"Map.DropWhile":        func() int { return mapped().DropWhile(func(int) bool { return false }).Count() },
		"Map.Sequential":       func() int { return len(mapped().Sequential().ToSlice()) },
		"Map.Filter.Limit":     func() int { return mapped().Filter(func(int) bool { return true }).Limit(100).Count() },
		"Map.Distinct":         func() int { return Distinct(mapped()).Count() },
		"Map.Sorted":           func() int { return Sorted(mapped()).Count() },
		"Map.Concat":           func() int { return Concat(mapped(), Of[int]()).Count() },
		"Map.MapMulti":         func() int { return mapped().MapMulti(func(v int, emit func(int)) { emit(v) }).Count() },
		"Map.FlatMap":          func() int { return mapped().FlatMap(func(v int) Stream[int] { return Of(v) }).Count() },
		"Filter.Limit":         func() int { return filtered().Limit(100).Count() },
		"Filter.Sequential":    func() int { return filtered().Sequential().Count() },
		"Map.Map.Limit":        func() int { return mapped().Map(identity).Limit(100).Count() },
		"Peek.Limit":           func() int { return Of(intRange(n)...).Parallel().Peek(func(int) {}).Limit(100).Count() },
		"FlatMap.inner.Map":    func() int { return Of(1).Parallel().FlatMap(func(int) Stream[int] { return mapped() }).Count() },
		"Parallel.Map.Limit.2": func() int { return mapped().Limit(n).Count() },
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			done := make(chan int, 1)
			assertNoLeak(t, func() {
				go func() { done <- f() }()
				select {
				case got := <-done:
					if got != n {
						t.Errorf("got %d, want %d", got, n)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("deadlock: the operation did not finish")
				}
			})
		})
	}
}

func TestConcat_SameParallelStreamTwicePanicsWithoutLeak(t *testing.T) {
	assertNoLeak(t, func() {
		s := Of(1, 2, 3).Parallel()
		assertPanicsWith(t, consumedMessage, func() { Concat(s, s) })
		s.Close() // s was not consumed by the failed Concat
	})
}

func TestConcat_ConsumedSecondInputPanicsWithoutLeak(t *testing.T) {
	assertNoLeak(t, func() {
		b := Of(4, 5).Parallel()
		b.Count()
		assertPanicsWith(t, consumedMessage, func() { Concat(Of(1, 2, 3), b) })
	})
}

// FindFirst can stop early when the encounter orders reaching it have no
// gaps (no Filter-like stage upstream): the element with order 0 is then
// the first one. This keeps it usable on infinite parallel streams.
func TestFindFirst_ParallelShortCircuitsWithoutGaps(t *testing.T) {
	infinite := func() Stream[int] { return Iterate(0, func(v int) int { return v + 1 }) }
	tests := map[string]struct {
		s    func() Stream[int]
		want int
	}{
		"Parallel":          {func() Stream[int] { return infinite().Parallel() }, 0},
		"Parallel.Map":      {func() Stream[int] { return infinite().Parallel().Map(func(v int) int { return v + 100 }) }, 100},
		"Parallel.Peek":     {func() Stream[int] { return infinite().Parallel().Peek(func(int) {}) }, 0},
		"Parallel.Map.Map":  {func() Stream[int] { return infinite().Parallel().Map(identity).Map(identity) }, 0},
		"Parallel.MapMulti": {func() Stream[int] { return infinite().Parallel().MapMulti(func(v int, emit func(int)) { emit(v) }) }, 0},
		"Parallel.Sequential": {func() Stream[int] {
			return infinite().Parallel().Map(identity).Sequential()
		}, 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			done := make(chan *Optional[int], 1)
			assertNoLeak(t, func() {
				go func() { done <- tt.s().FindFirst() }()
				select {
				case got := <-done:
					if !got.IsPresent() || got.Get() != tt.want {
						t.Errorf("FindFirst = %v, want Optional[%d]", got, tt.want)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("FindFirst did not stop on an infinite stream")
				}
			})
		})
	}
}

// The source must not evaluate an element before downstream requests it.
// Evaluating ahead runs user callbacks after the terminal operation has
// returned, and can panic or block on an element nobody asked for.
func TestParallel_SourceEvaluatesOnlyRequestedElements(t *testing.T) {
	t.Run("short-circuit", func(t *testing.T) {
		var evaluated atomic.Int64
		assertNoLeak(t, func() {
			got := Of(1, 2, 3).
				Peek(func(int) { evaluated.Add(1) }).
				Parallel().Limit(1).ToSlice()
			if !slices.Equal(got, []int{1}) {
				t.Errorf("got %v, want [1]", got)
			}
		})
		if n := evaluated.Load(); n != 1 {
			t.Errorf("evaluated %d elements, want 1", n)
		}
	})

	t.Run("closed without consuming", func(t *testing.T) {
		var evaluated atomic.Int64
		assertNoLeak(t, func() {
			Of(1, 2, 3).Peek(func(int) { evaluated.Add(1) }).Parallel().Close()
		})
		if n := evaluated.Load(); n != 0 {
			t.Errorf("evaluated %d elements, want 0", n)
		}
	})

	t.Run("panic on an element not requested", func(t *testing.T) {
		for range 100 {
			got := Of(1, 2).Map(func(v int) int {
				if v == 2 {
					panic("element 2 was not requested")
				}
				return v
			}).Parallel().Limit(1).ToSlice()
			if !slices.Equal(got, []int{1}) {
				t.Fatalf("got %v, want [1]", got)
			}
		}
	})

	t.Run("supplier blocks on the next element", func(t *testing.T) {
		c := make(chan int, 1)
		c <- 1
		defer close(c) // releases the source if the test fails
		assertNoLeak(t, func() {
			got := Generate(func() int { return <-c }).Parallel().Limit(1).ToSlice()
			if !slices.Equal(got, []int{1}) {
				t.Errorf("got %v, want [1]", got)
			}
		})
	})

	// A single requester that short-circuits requests one element at a
	// time even after cheap elements, which make chunks grow elsewhere.
	t.Run("TakeWhile with a supplier that blocks", func(t *testing.T) {
		c := make(chan int, 3)
		c <- 1
		c <- 2
		c <- 3
		defer close(c)
		assertNoLeak(t, func() {
			got := Generate(func() int { return <-c }).Parallel().
				TakeWhile(func(v int) bool { return v < 3 }).ToSlice()
			if !slices.Equal(got, []int{1, 2}) {
				t.Errorf("got %v, want [1 2]", got)
			}
		})
	})

	t.Run("TakeWhile with a panic on an element not needed", func(t *testing.T) {
		got := Of(1, 2, 3, 4).Map(func(v int) int {
			if v == 4 {
				panic("element 4 was not needed")
			}
			return v
		}).Parallel().TakeWhile(func(v int) bool { return v < 3 }).ToSlice()
		if !slices.Equal(got, []int{1, 2}) {
			t.Fatalf("got %v, want [1 2]", got)
		}
	})

	// MapMulti and FlatMap emit several elements per upstream element, so
	// the number of elements requested from them says nothing about the
	// number of upstream elements needed.
	fourTimes := map[string]func(Stream[int]) Stream[int]{
		"MapMulti": func(s Stream[int]) Stream[int] {
			return s.MapMulti(func(v int, emit func(int)) {
				for range 4 {
					emit(v)
				}
			})
		},
		"FlatMap": func(s Stream[int]) Stream[int] {
			return s.FlatMap(func(v int) Stream[int] { return Of(v, v, v, v) })
		},
	}
	for name, op := range fourTimes {
		t.Run(name+" with a supplier that blocks", func(t *testing.T) {
			c := make(chan int, 2)
			c <- 1
			c <- 2
			defer close(c)
			assertNoLeak(t, func() {
				got := op(Generate(func() int { return <-c }).Parallel()).Limit(8).ToSlice()
				if want := []int{1, 1, 1, 1, 2, 2, 2, 2}; !slices.Equal(got, want) {
					t.Errorf("got %v, want %v", got, want)
				}
			})
		})
	}

	t.Run("parallel inner stream of a sequential FlatMap", func(t *testing.T) {
		c := make(chan int, 3)
		c <- 1
		c <- 2
		c <- 3
		defer close(c)
		assertNoLeak(t, func() {
			got := Of(0).FlatMap(func(int) Stream[int] {
				return Generate(func() int { return <-c }).Parallel()
			}).Limit(3).ToSlice()
			if !slices.Equal(got, []int{1, 2, 3}) {
				t.Errorf("got %v, want [1 2 3]", got)
			}
		})
	})
}

// A rejected argument must leave the stream unconsumed, so that Close can
// still release the pipeline.
func TestParallel_NegativeArgumentDoesNotLeak(t *testing.T) {
	tests := map[string]struct {
		op   func(Stream[int])
		want string
	}{
		"Limit": {func(s Stream[int]) { s.Limit(-1) }, "maxSize must not be negative: -1"},
		"Skip":  {func(s Stream[int]) { s.Skip(-1) }, "n must not be negative: -1"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assertNoLeak(t, func() {
				s := Of(1, 2, 3).Parallel()
				assertPanicsWith(t, tt.want, func() { tt.op(s) })
				s.Close()
			})
		})
	}
}

// assertReturns fails the test if f does not return in time.
func assertReturns(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the terminal operation did not return")
	}
}

// Once a terminal operation knows its result, it must stop workers that are
// still searching for an element that may never come.
func TestParallel_ShortCircuitStopsSearchingWorkers(t *testing.T) {
	naturals := func() Stream[int] { return Iterate(0, func(v int) int { return v + 1 }) }
	is5 := func(v int) bool { return v == 5 }
	want5 := func(t *testing.T, o *Optional[int]) {
		t.Helper()
		if !o.IsPresent() || o.Get() != 5 {
			t.Errorf("got %v, want 5", o)
		}
	}
	wantBool := func(t *testing.T, got, want bool) {
		t.Helper()
		if got != want {
			t.Errorf("got %v, want %v", got, want)
		}
	}

	tests := map[string]func(t *testing.T){
		"FindAny": func(t *testing.T) { want5(t, naturals().Parallel().Filter(is5).FindAny()) },
		"AnyMatch": func(t *testing.T) {
			wantBool(t, naturals().Parallel().Filter(is5).AnyMatch(is5), true)
		},
		"AllMatch": func(t *testing.T) {
			wantBool(t, naturals().Parallel().Filter(is5).AllMatch(func(int) bool { return false }), false)
		},
		"NoneMatch": func(t *testing.T) {
			wantBool(t, naturals().Parallel().Filter(is5).NoneMatch(is5), false)
		},
		"through Map": func(t *testing.T) {
			want5(t, naturals().Parallel().Filter(is5).Map(identity).FindAny())
		},
		"through MapMulti": func(t *testing.T) {
			want5(t, naturals().Parallel().MapMulti(func(v int, yield func(int)) {
				if is5(v) {
					yield(v)
				}
			}).Parallel().FindAny())
		},
		// A parallel Distinct reads every element first, as Java's does for
		// an ordered stream, so its input must be finite.
		"through Limit and Distinct": func(t *testing.T) {
			want5(t, Distinct(naturals().Parallel().Filter(is5).Limit(1)).Parallel().FindAny())
		},
		"through Sequential": func(t *testing.T) {
			want5(t, naturals().Parallel().Filter(is5).Sequential().Parallel().FindAny())
		},
		"Concat input": func(t *testing.T) {
			want5(t, Concat(naturals().Parallel().Filter(is5), Of(1)).Parallel().FindAny())
		},
		"nested Concat input": func(t *testing.T) {
			inner := Concat(naturals().Parallel().Filter(is5), Of(1))
			want5(t, Concat(inner, Of(2)).Parallel().FindAny())
		},
		"FlatMap inner stream": func(t *testing.T) {
			want5(t, Of(1, 2).Parallel().FlatMap(func(int) Stream[int] {
				return naturals().Parallel().Filter(is5)
			}).Parallel().FindAny())
		},
		// The source itself is searching, so only one element may be requested.
		"FindFirst, filter before Parallel": func(t *testing.T) {
			want5(t, naturals().Filter(is5).Parallel().FindFirst())
		},
		"FindAny, filter before Parallel": func(t *testing.T) {
			want5(t, naturals().Filter(is5).Parallel().Map(identity).FindAny())
		},
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			assertNoLeak(t, func() { assertReturns(t, func() { f(t) }) })
		})
	}
}

// Callbacks must not run after a short-circuiting operation has returned:
// the caller may read what they wrote.
func TestParallel_NoCallbackAfterShortCircuit(t *testing.T) {
	for range 200 {
		var returned, late atomic.Bool
		Iterate(0, func(v int) int { return v + 1 }).Parallel().
			Filter(func(v int) bool {
				if returned.Load() {
					late.Store(true)
				}
				return v == 5
			}).FindAny()
		returned.Store(true)
		runtime.Gosched()
		if late.Load() {
			t.Fatal("the predicate ran after FindAny returned")
		}
	}
}

// A sequential FlatMap reads a parallel inner stream one element at a time,
// as Java does: it must not wait for an infinite inner stream to end.
func TestFlatMap_SequentialOverParallelInnerStream(t *testing.T) {
	naturals := func() Stream[int] { return Iterate(0, func(v int) int { return v + 1 }) }
	odd := func(v int) bool { return v%2 == 1 }

	t.Run("infinite inner stream", func(t *testing.T) {
		assertNoLeak(t, func() {
			assertReturns(t, func() {
				got := Of(1, 2).FlatMap(func(int) Stream[int] {
					return naturals().Parallel().Filter(odd)
				}).Limit(3).ToSlice()
				if want := []int{1, 3, 5}; !slices.Equal(got, want) {
					t.Errorf("got %v, want %v", got, want)
				}
			})
		})
	})

	t.Run("encounter order", func(t *testing.T) {
		assertNoLeak(t, func() {
			got := Of(10, 20).FlatMap(func(base int) Stream[int] {
				return Range(base, base+5).Parallel().Filter(odd).Map(identity)
			}).ToSlice()
			if want := []int{11, 13, 21, 23}; !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	})

	t.Run("panic in inner stream", func(t *testing.T) {
		assertNoLeak(t, func() {
			assertPanicsOnCaller(t, isBoom, func() {
				Of(1).FlatMap(func(int) Stream[int] {
					return Of(intRange(1000)...).Parallel().Map(boomAt)
				}).Count()
			})
		})
	})

	t.Run("panic downstream", func(t *testing.T) {
		assertNoLeak(t, func() {
			assertPanicsOnCaller(t, isBoom, func() {
				Of(1).FlatMap(func(int) Stream[int] {
					return naturals().Parallel()
				}).ForEach(func(v int) { boomAt(v) })
			})
		})
	})
}

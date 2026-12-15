// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"testing"
)

const noGoroutineLabelKey = "gostream_nogoroutine_test"

// labeledGoroutines returns the number of goroutines carrying the given
// label value. Goroutines inherit pprof labels from their creator, so any
// goroutine started (directly or indirectly) inside pprof.Do is counted.
func labeledGoroutines(t *testing.T, value string) int {
	t.Helper()
	var buf bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&buf, 1); err != nil {
		t.Fatal(err)
	}
	needle := `"` + noGoroutineLabelKey + `":"` + value + `"`
	count := 0
	for line := range strings.SplitSeq(buf.String(), "\n") {
		if strings.HasPrefix(line, "# labels:") && strings.Contains(line, needle) {
			// Lines in debug=1 output are grouped by stack; the group
			// header ("N @ ...") carries the count, but every distinct
			// stack has its own labels line, so counting lines is a
			// sufficient lower bound for detecting any goroutine.
			count++
		}
	}
	return count
}

// assertNoGoroutines runs f with a unique pprof label and fails if any
// goroutine other than the calling one carries that label, either while f
// is running (checked through the probe callback) or after it returns.
func assertNoGoroutines(t *testing.T, f func(probe func())) {
	t.Helper()
	value := t.Name()
	labels := pprof.Labels(noGoroutineLabelKey, value)
	maxSeen := 0
	calls := 0
	probe := func() {
		// Taking a goroutine profile is expensive; the pipeline's
		// goroutines (if any) exist from the first element on.
		if calls++; calls > 3 {
			return
		}
		// The calling goroutine itself carries the label.
		if n := labeledGoroutines(t, value) - 1; n > maxSeen {
			maxSeen = n
		}
	}
	pprof.Do(context.Background(), labels, func(context.Context) {
		f(probe)
		calls = 0
		probe()
	})
	if maxSeen > 0 {
		t.Errorf("goroutines were started without Parallel(): %d", maxSeen)
	}
}

func TestNoGoroutines_FileLines(t *testing.T) {
	open := func(t *testing.T) Stream[string] {
		s, err := FileLines("testdata/alice.txt")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	t.Run("FilterMapCount", func(t *testing.T) {
		assertNoGoroutines(t, func(probe func()) {
			n := open(t).
				Filter(func(s string) bool { return len(s) > 0 }).
				Map(func(s string) int { probe(); return len(s) }).
				Count()
			if n == 0 {
				t.Errorf("Count() = 0")
			}
		})
	})
	t.Run("Limit", func(t *testing.T) {
		assertNoGoroutines(t, func(probe func()) {
			got := open(t).Peek(func(string) { probe() }).Limit(3).ToSlice()
			if len(got) != 3 {
				t.Errorf("len = %d, want 3", len(got))
			}
		})
	})
	t.Run("FindFirst", func(t *testing.T) {
		assertNoGoroutines(t, func(probe func()) {
			if !open(t).Peek(func(string) { probe() }).FindFirst().IsPresent() {
				t.Errorf("FindFirst() is empty")
			}
		})
	})
	t.Run("CollectByCollector", func(t *testing.T) {
		assertNoGoroutines(t, func(probe func()) {
			got := CollectByCollector(open(t).Peek(func(string) { probe() }),
				ToSliceCollector[string]())
			if len(got) == 0 {
				t.Errorf("empty result")
			}
		})
	})
	t.Run("FlatMapInnerFileLines", func(t *testing.T) {
		assertNoGoroutines(t, func(probe func()) {
			n := Of(1, 2).
				FlatMap(func(int) Stream[string] { return open(t) }).
				Peek(func(string) { probe() }).
				Count()
			if n == 0 {
				t.Errorf("Count() = 0")
			}
		})
	})
	t.Run("ConcatWithOf", func(t *testing.T) {
		assertNoGoroutines(t, func(probe func()) {
			n := Concat(open(t), Of("x")).Peek(func(string) { probe() }).Count()
			if n == 0 {
				t.Errorf("Count() = 0")
			}
		})
	})
}

func TestNoGoroutines_Sequential(t *testing.T) {
	sq := func(n int) int { return n * n }
	tests := map[string]func(probe func()){
		"Map":     func(p func()) { Range(0, 100).Map(func(n int) int { p(); return n }).Count() },
		"FlatMap": func(p func()) { Range(0, 10).FlatMap(func(n int) Stream[int] { p(); return Of(n, n) }).Count() },
		"MapMulti": func(p func()) {
			Range(0, 10).MapMulti(func(n int, emit func(int)) { p(); emit(n) }).Count()
		},
		"Distinct":   func(p func()) { Distinct(Of(1, 1, 2).Peek(func(int) { p() })).Count() },
		"Sorted":     func(p func()) { Sorted(Of(3, 1, 2).Peek(func(int) { p() })).ToSlice() },
		"Concat":     func(p func()) { Concat(Of(1), Of(2)).Peek(func(int) { p() }).Count() },
		"Sum":        func(p func()) { Sum(RangeClosed(1, 10).Peek(func(int) { p() })) },
		"ReduceWith": func(p func()) { Of(1, 2).ReduceWith(0, func(a, b int) int { p(); return a + b }, nil) },
		"Collect": func(p func()) {
			CollectByCollector(Of(1, 2).Map(sq).Peek(func(int) { p() }), ToSliceCollector[int]())
		},
		"Iterate":  func(p func()) { Iterate(1, func(n int) int { p(); return n + 1 }).Limit(5).Count() },
		"Generate": func(p func()) { Generate(func() int { p(); return 1 }).Limit(5).Count() },
		"Builder": func(p func()) {
			var b Builder[int]
			b.Add(1)
			b.Build().Peek(func(int) { p() }).AnyMatch(func(int) bool { return true })
		},
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) { assertNoGoroutines(t, f) })
	}
}

func TestFileLines_ClosedAfterShortCircuit(t *testing.T) {
	s, err := FileLines("testdata/alice.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !s.FindFirst().IsPresent() {
		t.Fatal("FindFirst() is empty")
	}
	// The stream is single-use: once traversed (and the file closed by
	// the short-circuit), a second traversal yields nothing.
	if n := s.Count(); n != 0 {
		t.Errorf("second traversal Count() = %d, want 0", n)
	}
}

func TestFileLines_CloseWithoutConsuming(t *testing.T) {
	s, err := FileLines("testdata/alice.txt")
	if err != nil {
		t.Fatal(err)
	}
	called := false
	s = s.OnClose(func() { called = true })
	s.Close()
	if !called {
		t.Error("OnClose handler was not called")
	}
	// A closed stream yields nothing (and must not panic on reading the
	// closed file).
	if n := s.Count(); n != 0 {
		t.Errorf("Count() after Close = %d, want 0", n)
	}
}

func TestFileLines_LongLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "long.txt")
	// Longer than bufio.Scanner's default 64 KiB token limit.
	long := strings.Repeat("x", 4*bufio.MaxScanTokenSize)
	if err := os.WriteFile(path, []byte("first\n"+long+"\nlast\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := FileLines(path)
	if err != nil {
		t.Fatal(err)
	}
	got := s.ToSlice()
	if len(got) != 3 || got[0] != "first" || got[1] != long || got[2] != "last" {
		t.Errorf("got %d lines (lengths %v), want [first, %d x's, last]", len(got), lineLengths(got), len(long))
	}
}

func lineLengths(lines []string) []int {
	lengths := make([]int, len(lines))
	for i, l := range lines {
		lengths[i] = len(l)
	}
	return lengths
}

func TestFileLines_PanicsOnReadError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "too_long.txt")
	long := strings.Repeat("x", maxLineLength+1)
	if err := os.WriteFile(path, []byte("first\n"+long+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := FileLines(path)
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	defer func() {
		r := recover()
		err, ok := r.(error)
		if !ok {
			t.Fatalf("recover() = %v, want an error", r)
		}
		if !errors.Is(err, bufio.ErrTooLong) {
			t.Errorf("panic error = %v, want wrapping bufio.ErrTooLong", err)
		}
		if len(got) != 1 || got[0] != "first" {
			t.Errorf("lines before panic = %q, want [\"first\"]", got)
		}
	}()
	s.ForEach(func(line string) { got = append(got, line) })
	t.Fatal("ForEach did not panic")
}

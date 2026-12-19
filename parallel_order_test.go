// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// As in Java, a parallel reduction needs only an associative function, not a
// commutative one: it must give the same result as a sequential stream.
// String concatenation is associative but not commutative.
func TestParallel_ReductionsKeepEncounterOrder(t *testing.T) {
	const n = 1000
	words := func() Stream[string] {
		return Range(0, n).Map[string](strconv.Itoa)
	}
	want := words().ReduceWith("", func(a, b string) string { return a + b }, func(a, b string) string { return a + b })
	concat := func(a, b string) string { return a + b }

	tests := map[string]func(s Stream[string]) string{
		"Reduce": func(s Stream[string]) string { return s.Reduce("", concat) },
		"ReduceToOptional": func(s Stream[string]) string {
			return s.ReduceToOptional(concat).Get()
		},
		"ReduceWith": func(s Stream[string]) string { return s.ReduceWith("", concat, concat) },
		"Collect": func(s Stream[string]) string {
			b := s.Collect(
				func() *strings.Builder { return new(strings.Builder) },
				func(b *strings.Builder, v string) { b.WriteString(v) },
				func(a, b *strings.Builder) { a.WriteString(b.String()) })
			return b.String()
		},
		"JoiningCollector": func(s Stream[string]) string {
			return CollectByCollector(s, JoiningCollector(""))
		},
		"ReducingCollector": func(s Stream[string]) string {
			return CollectByCollector(s, ReducingCollector("", concat))
		},
		"after Filter": func(s Stream[string]) string {
			return s.Filter(func(string) bool { return true }).Reduce("", concat)
		},
	}
	for name, reduce := range tests {
		t.Run(name, func(t *testing.T) {
			for range 20 {
				if got := reduce(words().Parallel()); got != want {
					t.Fatalf("got %.40q..., want %.40q...", got, want)
				}
			}
		})
	}

	t.Run("empty", func(t *testing.T) {
		if got := Of[string]().Parallel().Reduce("x", concat); got != "x" {
			t.Errorf("Reduce: got %q, want %q", got, "x")
		}
		if o := Of[string]().Parallel().ReduceToOptional(concat); o.IsPresent() {
			t.Errorf("ReduceToOptional: got %v, want empty", o)
		}
		got := Of[string]().Parallel().Collect(
			func() []string { return []string{} },
			func(s []string, v string) {},
			func(a, b []string) {})
		if got == nil || len(got) != 0 {
			t.Errorf("Collect: got %#v, want an empty container from supplier", got)
		}
	})
}

// Like Java's Stream.min and max, a parallel Min or Max returns the first of
// several equal elements in encounter order.
func TestParallel_MinMaxReturnTheFirstOfEqualElements(t *testing.T) {
	type item struct{ key, index int }
	byKey := func(a, b item) int { return a.key - b.key }
	items := make([]item, 1000)
	for i := range items {
		items[i] = item{key: i % 3, index: i} // keys 0, 1, 2 repeat
	}
	for range 20 {
		if got := Of(items...).Parallel().Min(byKey).Get(); got.index != 0 {
			t.Fatalf("Min: got index %d, want 0", got.index)
		}
		if got := Of(items...).Parallel().Max(byKey).Get(); got.index != 2 {
			t.Fatalf("Max: got index %d, want 2", got.index)
		}
		if got := CollectByCollector(Of(items...).Parallel(), MinByCollector(byKey)).Get(); got.index != 0 {
			t.Fatalf("MinByCollector: got index %d, want 0", got.index)
		}
		if got := CollectByCollector(Of(items...).Parallel(), MaxByCollector(byKey)).Get(); got.index != 2 {
			t.Fatalf("MaxByCollector: got index %d, want 2", got.index)
		}
	}
	if !slices.Equal(Of(items[:3]...).Parallel().Sorted(byKey).ToSlice(), items[:3]) {
		t.Fatal("sanity check")
	}
}

// combineTree may bracket the partials in any way, but must keep them in
// encounter order, whatever their number.
func TestCombineTree_KeepsEncounterOrder(t *testing.T) {
	for n := 1; n <= 17; n++ {
		partials := make([]string, n)
		for i := range n {
			partials[i] = strconv.Itoa(i) + ","
		}
		want := strings.Join(partials, "")
		if got := combineTree(partials, func(a, b string) string { return a + b }); got != want {
			t.Errorf("n=%d: got %q, want %q", n, got, want)
		}
	}
}

// A panic in a combine that runs on a goroutine of combineTree reaches the
// caller.
func TestCombineTree_PanicReachesCaller(t *testing.T) {
	defer func() {
		if r := recover(); r != "boom" {
			t.Errorf("recovered %v, want boom", r)
		}
	}()
	partials := []int{1, 2, 3, 4, 5, 6, 7, 8}
	combineTree(partials, func(a, b int) int {
		if a == 3 {
			panic("boom")
		}
		return a + b
	})
	t.Error("combineTree did not panic")
}

// reduceTree may bracket the values in any way, but must keep them in
// encounter order, whatever their number.
func TestReduceTree_KeepsEncounterOrder(t *testing.T) {
	for n := 1; n <= 4*reduceTreeLeaf+3; n++ {
		values := make([]string, n)
		for i := range n {
			values[i] = strconv.Itoa(i) + ","
		}
		want := strings.Join(values, "")
		if got := reduceTree(values, func(a, b string) string { return a + b }); got != want {
			t.Errorf("n=%d: got %q, want %q", n, got, want)
		}
	}
}

// Reduce combines big.Int factorials in a balanced tree after Parallel(); the
// result must equal a sequential left fold and a plain divide-and-conquer.
func TestFactorialImplementationsAgree(t *testing.T) {
	for _, n := range []int64{0, 1, 20, 1000, 10000} {
		want := factorialSeq(n)
		if got := factorialPar(n); got.Cmp(want) != 0 {
			t.Fatalf("factorial(%d): parallel and sequential results differ", n)
		}
		if got := factorialTree(n); got.Cmp(want) != 0 {
			t.Fatalf("factorial(%d): tree and sequential results differ", n)
		}
	}
	if got := factorialSeq(20); got.String() != "2432902008176640000" {
		t.Fatalf("factorial(20) = %s, want 2432902008176640000", got)
	}
}

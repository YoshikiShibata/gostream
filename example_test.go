// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream_test

import (
	"cmp"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/YoshikiShibata/gostream"
)

// These examples mirror the README. Each one is checked by its // Output:
// comment, so the README snippets stay in sync with the API.

func ExampleRangeClosed() {
	// Sum of squares of even numbers in 1..10.
	sum := gostream.RangeClosed(1, 10).
		Filter(func(n int) bool { return n%2 == 0 }).
		Map(func(n int) int { return n * n }).
		Reduce(0, func(a, b int) int { return a + b })
	fmt.Println(sum)
	// Output: 220
}

func ExampleStream_Map() {
	words := []string{"alpha", "beta", "gamma"}

	lengths := gostream.Of(words...).
		Map(func(s string) int { return len(s) }). // Stream[string] -> Stream[int]
		ToSlice()
	fmt.Println(lengths)
	// Output: [5 4 5]
}

func ExampleStream_FlatMap() {
	runeStream := func(s string) gostream.Stream[rune] {
		return gostream.Of([]rune(s)...)
	}

	runes := gostream.Of("your", "boat").
		FlatMap(runeStream).
		ToSlice()
	fmt.Printf("%c\n", runes)
	// Output: [y o u r b o a t]
}

func ExampleStream_MapMulti() {
	// Duplicate every element (one-to-many).
	got := gostream.Of(1, 2, 3).
		MapMulti(func(v int, emit func(int)) {
			emit(v)
			emit(v * 10)
		}).
		ToSlice()
	fmt.Println(got)

	// Filter via 0-or-1 emission (many-to-0-or-1).
	odd := gostream.Of(1, 2, 3, 4, 5).
		MapMulti(func(v int, emit func(int)) {
			if v%2 == 1 {
				emit(v)
			}
		}).
		ToSlice()
	fmt.Println(odd)
	// Output:
	// [1 10 2 20 3 30]
	// [1 3 5]
}

func ExampleBuilder() {
	var b gostream.Builder[string]
	b.Add("x")
	b.Add("y")
	fmt.Println(b.Build().ToSlice())
	// Output: [x y]
}

func ExampleStream_OnClose() {
	// Close handlers run in registration order when Close() is called.
	s := gostream.Of(1, 2, 3).
		OnClose(func() { fmt.Println("first") }).
		OnClose(func() { fmt.Println("second") })

	fmt.Println(s.Filter(func(v int) bool { return v > 1 }).Count())
	s.Close()
	// Output:
	// 2
	// first
	// second
}

func ExampleStream_TakeWhile() {
	prefix := gostream.Of(1, 2, 3, 4, 5, 1, 2).
		TakeWhile(func(v int) bool { return v < 4 }).
		ToSlice()
	fmt.Println(prefix)
	// Output: [1 2 3]
}

func ExampleStream_DropWhile() {
	rest := gostream.Of(1, 2, 3, 4, 5, 1, 2).
		DropWhile(func(v int) bool { return v < 4 }).
		ToSlice()
	fmt.Println(rest)
	// Output: [4 5 1 2]
}

func ExampleStream_Parallel() {
	// Count primes up to 10,000 in parallel.
	primes := gostream.RangeClosed[int64](2, 10_000).
		Parallel().
		Map(func(i int64) *big.Int { return big.NewInt(i) }).
		Filter(func(i *big.Int) bool { return i.ProbablyPrime(1) }).
		Count()
	fmt.Println(primes)
	// Output: 1229
}

func ExampleStream_Sequential() {
	s := gostream.Of(1, 2, 3).Parallel()
	fmt.Println(s.IsParallel())

	// Switch back to sequential when a downstream operation must run in
	// encounter order.
	fmt.Println(s.Sequential().IsParallel())
	// Output:
	// true
	// false
}

func ExampleStream_ReduceWith() {
	words := []string{"alpha", "beta", "gamma"}

	// Total length of all words, computed in parallel.
	totalLen := gostream.Of(words...).
		Parallel().
		ReduceWith(
			0, // identity of type int
			func(u int, s string) int { return u + len(s) }, // accumulator
			func(a, b int) int { return a + b },             // combiner
		)
	fmt.Println(totalLen)
	// Output: 14
}

func ExampleStream_Collect() {
	// Collect elements into a slice (via a *[]int container).
	slice := gostream.Of(1, 2, 3, 4, 5).
		Collect(
			func() *[]int { return &[]int{} },
			func(r *[]int, v int) { *r = append(*r, v) },
			func(a, b *[]int) { *a = append(*a, *b...) },
		)
	fmt.Println(*slice)
	// Output: [1 2 3 4 5]
}

func ExampleCollectByCollector() {
	// Join integers as space-separated strings.
	joined := gostream.CollectByCollector(
		gostream.Of(1, 2, 3).Map(strconv.Itoa),
		gostream.JoiningCollector(" "),
	)
	fmt.Printf("%q\n", joined)
	// Output: "1 2 3"
}

func ExampleStream_Max() {
	type person struct {
		name string
		age  int
	}
	people := gostream.Of(person{"alice", 31}, person{"bob", 25}, person{"carol", 31})

	oldest := people.Max(func(a, b person) int { return cmp.Compare(a.age, b.age) })
	fmt.Println(oldest.Get().name) // the first of the maximal elements

	fmt.Println(gostream.Max(gostream.Of("pear", "fig")).Get())
	// Output:
	// alice
	// pear
}

func ExampleSummarizingFloat64Collector() {
	stats := gostream.CollectByCollector(
		gostream.Of(1.5, 2.25, -0.75),
		gostream.SummarizingFloat64Collector(func(v float64) float64 { return v }))
	fmt.Println(stats)
	// Output: Float64SummaryStatistics{count=3, sum=3.000000, min=-0.750000, average=1.000000, max=2.250000}
}

func ExampleOptional() {
	name := gostream.Of("alice", "bob", "carol").
		Filter(func(s string) bool { return len(s) > 3 }).
		FindFirst().
		Filter(func(s string) bool { return s != "alice" }).
		OrElse("nobody")
	fmt.Println(name)
	// Output: nobody
}

func ExampleOptionalMap() {
	n := gostream.OptionalMap(gostream.OptionalOf("42"), func(s string) int {
		v, _ := strconv.Atoi(s)
		return v
	})
	fmt.Println(n.Get())
	// Output: 42
}

func ExampleOptionalFlatMap() {
	inverse := func(x float64) *gostream.Optional[float64] {
		if x == 0 {
			return gostream.OptionalEmpty[float64]()
		}
		return gostream.OptionalOf(1 / x)
	}

	fmt.Println(gostream.OptionalFlatMap(gostream.OptionalOf(4.0), inverse))
	fmt.Println(gostream.OptionalFlatMap(gostream.OptionalOf(0.0), inverse))
	// Output:
	// Optional[0.25]
	// Optional.empty
}

func ExampleGenerate() {
	// Generate the same value repeatedly.
	echoes := gostream.Generate(func() string { return "Echo" }).Limit(3).ToSlice()
	fmt.Println(echoes)
	// Output: [Echo Echo Echo]
}

func ExampleIterate() {
	// Generate 0, 1, 2, 3, ...
	fmt.Println(gostream.Iterate(0, func(n int) int { return n + 1 }).Limit(10).ToSlice())
	// Output: [0 1 2 3 4 5 6 7 8 9]
}

// A sequential stream is lazy: each element goes through the whole
// pipeline before the next one is generated.
func ExampleStream_Peek() {
	gostream.Iterate(1.0, func(v float64) float64 { return v * 2 }).
		Peek(func(v float64) { fmt.Println("fetching", v) }).
		Limit(3).
		ForEach(func(v float64) { fmt.Println("got", v) })
	// Output:
	// fetching 1
	// got 1
	// fetching 2
	// got 2
	// fetching 4
	// got 4
}

func ExampleFileLines() {
	s, err := gostream.FileLines("testdata/alice.txt")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer s.Close()

	s.Skip(2).Limit(2).ForEach(func(line string) { fmt.Println(strings.TrimSpace(line)) })
	// Output:
	// This eBook is for the use of anyone anywhere at no cost and with
	// almost no restrictions whatsoever.  You may copy it, give it away or
}

func ExampleDistinct() {
	fmt.Println(gostream.Distinct(gostream.Of("merrily", "merrily", "merrily", "gently")).ToSlice())
	// Output: [merrily gently]
}

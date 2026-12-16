// Copyright © 2020, 2021 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"bufio"
	"cmp"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// The tests in this file are use cases taken from books on Java streams
// (Core Java for the Impatient, Effective Java, ...). Each result is
// checked against a plain Go computation of the same thing. The README
// snippets live in example_test.go as Example functions.

func readWords(t *testing.T) []string {
	t.Helper()
	f, err := os.Open("testdata/alice.txt")
	if err != nil {
		t.Fatalf("os.Open failed: %v", err)
	}
	defer f.Close()
	input := bufio.NewScanner(f)
	input.Split(bufio.ScanWords)

	var words []string
	for input.Scan() {
		words = append(words, input.Text())
	}
	if err := input.Err(); err != nil {
		t.Fatalf("reading testdata/alice.txt failed: %v", err)
	}
	return words
}

func TestUseCase_AliceWords(t *testing.T) {
	words := readWords(t)

	t.Run("Filter", func(t *testing.T) {
		long := func(w string) bool { return len(w) > 12 }
		want := 0
		for _, w := range words {
			if long(w) {
				want++
			}
		}
		if got := Of(words...).Parallel().Filter(long).Count(); got != want {
			t.Errorf("parallel Filter.Count() = %d, want %d", got, want)
		}
	})

	t.Run("Map", func(t *testing.T) {
		got := Of(words...).Map(strings.ToLower).Limit(10).ToSlice()
		for i, w := range got {
			if w != strings.ToLower(words[i]) {
				t.Fatalf("got[%d] = %q, want %q", i, w, strings.ToLower(words[i]))
			}
		}
		if len(got) != 10 {
			t.Errorf("len = %d, want 10", len(got))
		}
	})

	t.Run("first runes", func(t *testing.T) {
		got := Of(words...).Map(func(w string) rune {
			for _, r := range w {
				return r
			}
			panic("empty string")
		}).Limit(10).ToSlice()
		for i, r := range got {
			if want := []rune(words[i])[0]; r != want {
				t.Errorf("got[%d] = %c, want %c", i, r, want)
			}
		}
	})

	runeStream := func(s string) Stream[rune] {
		return Of([]rune(s)...)
	}

	t.Run("FlatMap", func(t *testing.T) {
		got := Of("your", "boat").FlatMap(runeStream).ToSlice()
		if string(got) != "yourboat" {
			t.Errorf("got %q, want %q", string(got), "yourboat")
		}
	})

	t.Run("Skip", func(t *testing.T) {
		first100 := Of(words...).Limit(100).ToSlice()
		skip10 := Of(words...).Skip(10).Limit(90).ToSlice()

		if !slices.Equal(skip10, first100[10:]) {
			t.Errorf("skip10 is %v, \nwant %v", skip10, first100[10:])
		}
	})

	t.Run("Concat", func(t *testing.T) {
		got := Concat(runeStream("Hello"), runeStream("World")).ToSlice()
		if string(got) != "HelloWorld" {
			t.Errorf("got %q, want %q", string(got), "HelloWorld")
		}
	})

	t.Run("Sorted", func(t *testing.T) {
		reversed := func(a, b string) int { return cmp.Compare(b, a) }
		got := Of(words...).Sorted(reversed).Limit(10).ToSlice()

		want := slices.Clone(words)
		slices.SortFunc(want, reversed)
		if !slices.Equal(got, want[:10]) {
			t.Errorf("got %v, want %v", got, want[:10])
		}
	})

	t.Run("Max", func(t *testing.T) {
		if got, want := Of(words...).Max(strings.Compare).Get(), slices.Max(words); got != want {
			t.Errorf("Max = %q, want %q", got, want)
		}
	})

	t.Run("FindFirst", func(t *testing.T) {
		startsWithQ := func(w string) bool { return strings.HasPrefix(w, "Q") }
		i := slices.IndexFunc(words, startsWithQ)
		if i < 0 {
			t.Fatal("no word starts with Q")
		}

		if got := Of(words...).Filter(startsWithQ).FindFirst().Get(); got != words[i] {
			t.Errorf("FindFirst = %q, want %q", got, words[i])
		}
		if got := Of(words...).Parallel().Filter(startsWithQ).FindFirst().Get(); got != words[i] {
			t.Errorf("parallel FindFirst = %q, want %q", got, words[i])
		}
		if got := Of(words...).Parallel().Filter(startsWithQ).FindAny().Get(); !startsWithQ(got) {
			t.Errorf("parallel FindAny = %q, want a word starting with Q", got)
		}
		if !Of(words...).Parallel().AnyMatch(startsWithQ) {
			t.Error("parallel AnyMatch = false, want true")
		}
	})

	t.Run("Reduce", func(t *testing.T) {
		want := 0
		for _, w := range words {
			want += len(w)
		}

		result1 := Sum(Of(words...).Parallel().Map(func(s string) int { return len(s) }))
		result2 := Of(words...).Parallel().ReduceWith(
			0, // identity
			func(t int, s string) int { return t + len(s) }, // accumulator
			func(t1, t2 int) int { return t1 + t2 },         // combiner
		)
		if result1 != want || result2 != want {
			t.Errorf("Sum = %d, ReduceWith = %d, want %d", result1, result2, want)
		}
	})

	t.Run("Joining", func(t *testing.T) {
		got := CollectByCollector(Of(words...).Limit(10), JoiningCollector(" "))
		if want := strings.Join(words[:10], " "); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("ToMapCollector", func(t *testing.T) {
		got := CollectByCollector(
			Of(words...).Parallel(),
			ToMapCollector(
				Identity[string],
				func(string) int { return 1 },
				func(v1, v2 int) int { return v1 + v2 },
			),
		)

		want := make(map[string]int)
		for _, w := range words {
			want[w]++
		}
		if !maps.Equal(got, want) {
			t.Errorf("word counts differ: got %d keys, want %d", len(got), len(want))
		}
	})

	t.Run("js8ri ch02_ex13", func(t *testing.T) {
		shortWords := Of(words...).Filter(func(w string) bool { return len(w) < 12 })
		got := CollectByCollector(
			shortWords,
			GroupingByCollector(
				func(w string) int { return len(w) },
				CountingCollector[string](),
			),
		)

		want := make(map[int]int)
		for _, w := range words {
			if len(w) < 12 {
				want[len(w)]++
			}
		}
		if !maps.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("Effective Java, 3rd p.212", func(t *testing.T) {
		freq := CollectByCollector(
			Of(words...),
			GroupingByCollector(
				func(w string) string { return strings.ToLower(w) },
				CountingCollector[string](),
			))
		byFreq := func(k1, k2 string) int { return cmp.Compare(freq[k2], freq[k1]) }
		got := Of(slices.Collect(maps.Keys(freq))...).Sorted(byFreq).Limit(10).ToSlice()

		if len(got) != 10 {
			t.Fatalf("len = %d, want 10", len(got))
		}
		if !slices.IsSortedFunc(got, byFreq) {
			t.Errorf("not in descending frequency order: %v", got)
		}
		maxFreq := slices.Max(slices.Collect(maps.Values(freq)))
		if freq[got[0]] != maxFreq {
			t.Errorf("most frequent word %q has %d occurrences, want %d", got[0], freq[got[0]], maxFreq)
		}
	})
}

func TestUseCase_RandomStreams(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, seed))

	ints := Generate(r.Int).Limit(10).ToSlice()
	floats := Generate(r.Float64).Limit(10).ToSlice()
	if len(ints) != 10 || len(floats) != 10 {
		t.Errorf("len(ints) = %d, len(floats) = %d, want 10, 10", len(ints), len(floats))
	}
	for _, f := range floats {
		if f < 0 || f >= 1 {
			t.Errorf("Float64() = %g, not in [0, 1)", f)
		}
	}
}

// A linear congruential generator expressed as Iterate (from "Java SE 8
// for the Really Impatient").
func TestUseCase_LinearCongruentialGenerator(t *testing.T) {
	random := func(a, c, m, seed int64) Stream[int64] {
		return Iterate(seed, func(x int64) int64 {
			return (a*x + c) % m
		})
	}

	t.Run("Simple Generation", func(t *testing.T) {
		const noOfRandoms = 100

		randoms := random(25214903917, 11, 1<<48, 0).Limit(noOfRandoms).ToSlice()
		if len(randoms) != noOfRandoms {
			t.Errorf("len(randoms) is %d, want %d", len(randoms), noOfRandoms)
		}
	})

	t.Run("Negative Values", func(t *testing.T) {
		const noOfRandoms = 100

		randoms := random(25214903917, 11, 1<<48, 0).Limit(noOfRandoms).ToSlice()
		if !slices.ContainsFunc(randoms, func(v int64) bool { return v < 0 }) {
			t.Errorf("No negative value found")
		}
	})

	t.Run("Million Values", func(t *testing.T) {
		const noOfRandoms = 1_000_000

		randomStream := random(25214903917, 11, math.MinInt64, 0).Limit(noOfRandoms)

		const length = 20
		interval := int64(math.MaxInt64 / (length / 2))
		classifier := func(value int64) int {
			for i := range length {
				lower := math.MinInt64 + int64(i)*interval
				upper := lower + interval

				if lower <= value && value < upper {
					return i
				}
			}
			panic("Impossible")
		}

		result := CollectByCollector(
			randomStream,
			GroupingByCollector(classifier, CountingCollector[int64]()),
		)

		total := 0
		for class, n := range result {
			if class < 0 || class >= length {
				t.Errorf("class %d out of range", class)
			}
			total += n
		}
		if total != noOfRandoms {
			t.Errorf("classified %d values, want %d", total, noOfRandoms)
		}
	})
}

// Leibniz formula for π, summed in parallel.
func TestUseCase_Pi(t *testing.T) {
	const n = 100_000
	result := CollectByCollector(
		RangeClosed(0, n).Parallel(),
		SummingCollector(
			func(k int) float64 {
				return 4 * math.Pow(-1, float64(k)) / (2*float64(k) + 1)
			}),
	)
	// The error of the partial sum is below 4/(2n+3).
	if math.Abs(result-math.Pi) > 4.0/(2*n+3) {
		t.Errorf("result = %.10f, want π within %g", result, 4.0/(2*n+3))
	}
}

func TestUseCase_LanguageNames(t *testing.T) {
	en := display.English.Tags()

	result := CollectByCollector(
		Of(display.Supported.Tags()...),
		ToMapCollector(
			func(tag language.Tag) string {
				return en.Name(tag) // key: English name
			},
			func(tag language.Tag) string {
				return display.Self.Name(tag) // value: its own language
			},
			func(existingValue, newValue string) string {
				return existingValue
			},
		),
	)

	if got := result["Japanese"]; got != "日本語" {
		t.Errorf(`result["Japanese"] = %q, want "日本語"`, got)
	}
}

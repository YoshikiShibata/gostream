// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCollectors_ToSliceCollector(t *testing.T) {
	for _, tc := range [...]struct {
		dataSize int
	}{
		{dataSize: 0},
		{dataSize: 1},
		{dataSize: 1000},
	} {

		var data []int
		var want []int
		for i := 0; i < tc.dataSize; i++ {
			data = append(data, i)
			want = append(want, i)
		}

		for _, parallel := range [...]bool{false, true} {
			s := Of(data...)
			if parallel {
				s = s.Parallel()
			}

			result := CollectByCollector(s, ToSliceCollector[int]())
			if parallel {
				slices.Sort(result)
			}
			if !slices.Equal(result, data) {
				t.Errorf("result is %v, want %v", result, data)
			}
		}
	}
}

func TestCollectors_ToSetCollector(t *testing.T) {
	for _, tc := range [...]struct {
		dataSize int
	}{
		{dataSize: 0},
		{dataSize: 1},
		{dataSize: 1000},
	} {

		var data []int
		var want = make(map[int]bool)
		for i := 0; i < tc.dataSize; i++ {
			data = append(data, i, i, i)
			want[i] = true
		}

		for _, parallel := range [...]bool{false, true} {
			s := Of(data...)
			if parallel {
				s = s.Parallel()
			}

			result := CollectByCollector(s, ToSetCollector[int]())
			if len(result) != tc.dataSize {
				t.Errorf("len(result) is %d, want %d", len(result), tc.dataSize)
			}
			for i := 0; i < tc.dataSize; i++ {
				if !result[i] {
					t.Errorf("result[%d] is false, want true", i)
				}
			}
		}

	}
}

func TestCollectors_JoiningCollector(t *testing.T) {
	data := []string{"hello", "world", "こんにちは", "世界"}
	result := CollectByCollector(Of(data...), JoiningCollector(" "))
	want := strings.Join(data, " ")
	if result != want {
		t.Errorf("result is %q, want %q", result, want)
	}
}

func TestCollectors_MappingCollector(t *testing.T) {
	data := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	result := CollectByCollector(Of(data...),
		MappingCollector(
			strconv.Itoa,
			JoiningCollector(" ")))

	want := CollectByCollector(
		Of(data...).Map(strconv.Itoa),
		JoiningCollector(" "))

	if result != want {
		t.Errorf("result is %q, want %q", result, want)
	}
}

func TestCollectors_FlatMappingCollector(t *testing.T) {
	data := []int{0, 10, 20}
	result := CollectByCollector(
		Of(data...),
		FlatMappingCollector(
			func(t int) Stream[string] {
				return Iterate(t, func(v int) int { return v + 1 }).
					Limit(10).
					Map(strconv.Itoa)
			},
			JoiningCollector(" "),
		),
	)

	var data2 []string
	for i := range 30 {
		data2 = append(data2, strconv.Itoa(i))
	}
	want := strings.Join(data2, " ")

	if result != want {
		t.Errorf("result is %q, want %q", result, want)
	}
}

func TestCollectors_FilteringCollector(t *testing.T) {
	data := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

	result := CollectByCollector(
		Of(data...),
		FilteringCollector(
			func(t int) bool { return t&1 == 0 },
			ToSliceCollector[int](),
		),
	)

	want := []int{2, 4, 6, 8, 10}
	if !slices.Equal(result, want) {
		t.Errorf("result is %v, want %v", result, want)
	}
}

func TestCollectors_GroupingByToSliceCollector(t *testing.T) {
	data := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	result := CollectByCollector(
		Of(data...),
		GroupingByToSliceCollector(
			func(t int) string {
				if t&1 == 0 {
					return "even"
				}
				return "odd"
			},
		),
	)
	want := "map[even:[2 4 6 8 10] odd:[1 3 5 7 9]]"
	resultStr := fmt.Sprintf("%v", result)
	if resultStr != want {
		t.Errorf("resultStr is %q, but want %q", resultStr, want)
	}
}

func TestCollectors_GroupingByCollector(t *testing.T) {
	data := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

	t.Run("Set", func(t *testing.T) {
		result := CollectByCollector(
			Of(data...),
			GroupingByCollector(
				func(t int) string {
					if t&1 == 0 {
						return "even"
					}
					return "odd"
				},
				ToSetCollector[int]()),
		)

		want := "map[even:map[2:true 4:true 6:true 8:true 10:true] odd:map[1:true 3:true 5:true 7:true 9:true]]"
		resultStr := fmt.Sprintf("%v", result)
		if resultStr != want {
			t.Errorf("resultStr is %q, but want %q", resultStr, want)
		}
	})

	t.Run("Slice", func(t *testing.T) {
		result := CollectByCollector(
			Of(data...),
			GroupingByCollector(
				func(t int) string {
					if t&1 == 0 {
						return "even"
					}
					return "odd"
				},
				ToSliceCollector[int]()),
		)
		want := "map[even:[2 4 6 8 10] odd:[1 3 5 7 9]]"
		resultStr := fmt.Sprintf("%v", result)
		if resultStr != want {
			t.Errorf("resultStr is %q, but want %q", resultStr, want)
		}
	})

	t.Run("Counting", func(t *testing.T) {
		result := CollectByCollector(
			Of(data...),
			GroupingByCollector(
				func(t int) string {
					if t&1 == 0 {
						return "even"
					}
					return "odd"
				},
				CountingCollector[int]()),
		)
		want := "map[even:5 odd:5]"
		resultStr := fmt.Sprintf("%v", result)
		if resultStr != want {
			t.Errorf("resultStr is %q, but want %q", resultStr, want)
		}
	})

	t.Run("MaxBy", func(t *testing.T) {
		result := CollectByCollector(
			Of(data...),
			GroupingByCollector(
				func(t int) string {
					if t&1 == 0 {
						return "even"
					}
					return "odd"
				},
				MaxByCollector(func(x, y int) bool {
					return x < y
				})),
		)
		want := "map[even:Optional[10] odd:Optional[9]]"
		resultStr := fmt.Sprintf("%v", result)
		if resultStr != want {
			t.Errorf("resultStr is %q, but want %q", resultStr, want)
		}
	})

	t.Run("MinBy", func(t *testing.T) {
		result := CollectByCollector(
			Of(data...),
			GroupingByCollector(
				func(t int) string {
					if t&1 == 0 {
						return "even"
					}
					return "odd"
				},
				MinByCollector(func(x, y int) bool {
					return x < y
				})),
		)
		want := "map[even:Optional[2] odd:Optional[1]]"
		resultStr := fmt.Sprintf("%v", result)
		if resultStr != want {
			t.Errorf("resultStr is %q, but want %q", resultStr, want)
		}
	})
}

func TestCollectors_PartitioningByToSliceCollector(t *testing.T) {
	data := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

	t.Run("Slice", func(t *testing.T) {
		result := CollectByCollector(
			Of(data...),
			PartitioningByToSliceCollector(
				func(t int) bool { return t&1 == 0 },
			),
		)
		want := "map[false:[1 3 5 7 9] true:[2 4 6 8 10]]"
		resultStr := fmt.Sprintf("%v", result)
		if resultStr != want {
			t.Errorf("resultStr is %q, but want %q", resultStr, want)
		}
	})
}
func TestCollectors_PartitioningByCollector(t *testing.T) {
	data := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

	t.Run("Slice", func(t *testing.T) {
		result := CollectByCollector(
			Of(data...),
			PartitioningByCollector(
				func(t int) bool { return t&1 == 0 },
				ToSliceCollector[int]()),
		)
		want := "map[false:[1 3 5 7 9] true:[2 4 6 8 10]]"
		resultStr := fmt.Sprintf("%v", result)
		if resultStr != want {
			t.Errorf("resultStr is %q, but want %q", resultStr, want)
		}
	})
}

func TestCollectors_ToMapCollector(t *testing.T) {
	data := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

	result := CollectByCollector(
		Of(data...),
		ToMapCollector(
			func(t int) string {
				if t&1 == 0 {
					return "even"
				}
				return "odd"
			},
			Identity[int],
			func(v1, v2 int) int { return v1 + v2 },
		),
	)
	evenSum := 2 + 4 + 6 + 8 + 10
	oddSum := 1 + 3 + 5 + 7 + 9
	if result["even"] != evenSum {
		t.Errorf("result[even] is %d, want %d", result["even"], evenSum)
	}
	if result["odd"] != oddSum {
		t.Errorf("result[odd] is %d, want %d", result["odd"], oddSum)
	}
}

func TestCollectors_SummarizingCollector(t *testing.T) {
	count := 1000
	s := Iterate(1, func(t int) int {
		return t + 1
	}).Limit(count).Parallel()

	result := CollectByCollector(
		s,
		SummarizingCollector(func(i int) int {
			return i
		}),
	)

	if result.GetCount() != int64(count) {
		t.Errorf("result.GetCount() is %d, want %d", result.GetCount(), count)
	}
	if result.GetMin() != 1 {
		t.Errorf("result.GetMin() is %d, want 1", result.GetMin())
	}
	if result.GetMax() != int64(count) {
		t.Errorf("result.GetMax() is %d, want %d", result.GetMax(), count)
	}
	wantSum := (1 + count) * count / 2
	if result.GetSum() != int64(wantSum) {
		t.Errorf("result.GetSum() is %d, want %d", result.GetSum(), wantSum)
	}
	wantAverage := float64(wantSum) / float64(count)
	if result.GetAverage() != wantAverage {
		t.Errorf("result.GetAverage() is %e, want %e", result.GetAverage(), wantAverage)
	}
	t.Logf("result : %v\n", result)
}

func TestCollectors_SummingCollector(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		s := Empty[string]()
		sum := CollectByCollector(s,
			SummingCollector(func(t string) int {
				return len(t)
			}),
		)

		if sum != 0 {
			t.Errorf("sum is %d, want 0", sum)
		}
	})

	t.Run("file lines", func(t *testing.T) {
		s, err := FileLines("testdata/alice.txt")
		if err != nil {
			t.Fatalf("FileLines failed: %v", err)
		}
		count := s.Count()

		s, err = FileLines("testdata/alice.txt")
		if err != nil {
			t.Fatalf("FileLines failed: %v", err)
		}
		count2 := CollectByCollector(s,
			SummingCollector(func(t string) int {
				return 1
			}),
		)

		if count2 != count {
			t.Errorf("count2 is %d, want %d", count2, count)
		}
	})
}

func TestCollectors_AveragingInt64Collector(t *testing.T) {
	start := -777
	end := 9999
	average := CollectByCollector(
		RangeClosed(start, end).Parallel(),
		AveragingInt64Collector(func(t int) int64 {
			return int64(t)
		}),
	)

	sum := 0
	for i := start; i <= end; i++ {
		sum += i
	}
	count := end - start + 1
	wantAverage := float64(sum) / float64(count)
	if average != wantAverage {
		t.Errorf("average is %e, want %e", average, wantAverage)
	}
}

func TestCollectors_AveragingFloat64Collector(t *testing.T) {
	start := -777
	end := 9999
	average := CollectByCollector(
		RangeClosed(start, end).Parallel(),
		AveragingFloat64Collector(func(t int) float64 {
			return float64(t)
		}),
	)

	sum := 0
	for i := start; i <= end; i++ {
		sum += i
	}
	count := end - start + 1
	wantAverage := float64(sum) / float64(count)
	if average != wantAverage {
		t.Errorf("average is %e, want %e", average, wantAverage)
	}
}

// TestCollectors_AveragingFloat64Collector_Compensation checks that Kahan
// compensation actually improves the result: with 1.0 followed by values
// below half an ulp of 1.0, naive summation loses every small term, while
// compensated summation yields the correctly rounded sum. Applying the
// compensation with the wrong sign moves the result away from the exact
// value instead (see JDK-8214761).
func TestCollectors_AveragingFloat64Collector_Compensation(t *testing.T) {
	for _, n := range []int{1, 1000} {
		data := make([]float64, 0, n+1)
		data = append(data, 1.0)
		for range n {
			data = append(data, 1e-16)
		}

		// The best a compensated sum can do is the correctly rounded
		// exact sum; dividing it by the count rounds once more.
		exactSum := new(big.Float).SetPrec(256)
		for _, v := range data {
			exactSum.Add(exactSum, new(big.Float).SetPrec(256).SetFloat64(v))
		}
		sum, _ := exactSum.Float64()
		want := sum / float64(len(data))

		for _, parallel := range []bool{false, true} {
			s := Of(data...)
			name := fmt.Sprintf("n=%d/serial", n)
			if parallel {
				s = s.Parallel()
				name = fmt.Sprintf("n=%d/parallel", n)
			}
			t.Run(name, func(t *testing.T) {
				got := CollectByCollector(s, AveragingFloat64Collector(func(v float64) float64 { return v }))
				// How a parallel stream splits many elements into
				// partial sums is nondeterministic, and combining
				// compensated partial sums is not exactly rounded, so
				// allow one ulp there. With n=1 the result is exact
				// for every split; the uncompensated or wrong-signed
				// result is one ulp off, so n=1 still detects it.
				tolerance := 0.0
				if parallel && n > 1 {
					tolerance = ulp(want)
				}
				if diff := math.Abs(got - want); diff > tolerance {
					t.Errorf("average = %.20g, want %.20g (diff %g, tolerance %g)", got, want, diff, tolerance)
				}
			})
		}
	}
}

// TestCollectors_AveragingFloat64Collector_CombinerCompensation drives the
// combiner directly, so that both partial results carry a non-zero
// compensation term regardless of how a parallel stream splits its input.
func TestCollectors_AveragingFloat64Collector_CombinerCompensation(t *testing.T) {
	c := AveragingFloat64Collector(func(v float64) float64 { return v })
	partial := func(values ...float64) *[4]float64 {
		a := c.Supplier()()
		for _, v := range values {
			c.Accumulator()(a, v)
		}
		return a
	}
	// b carries a compensation term of 1.5e-16 that the combiner must
	// subtract, not add. The exact sum 3 + 1.5e-16 rounds to 3.0, so the
	// average is 0.75; adding the compensation yields 0.7500000000000001.
	got := c.Finisher()(c.Combiner()(partial(1.0, 1.0), partial(1.0, 1.5e-16)))

	if want := 0.75; got != want {
		t.Errorf("average = %.20g, want %.20g", got, want)
	}
}

func TestCollectors_ToUniqueKeysMapCollector(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		s := Of("a", "bb", "ccc")
		name := "serial"
		if parallel {
			s = s.Parallel()
			name = "parallel"
		}
		t.Run(name, func(t *testing.T) {
			got := CollectByCollector(s, ToUniqueKeysMapCollector(
				func(s string) string { return s },
				func(s string) int { return len(s) },
			))
			want := map[string]int{"a": 1, "bb": 2, "ccc": 3}
			if len(got) != len(want) {
				t.Fatalf("got %v, want %v", got, want)
			}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("got[%q] = %d, want %d", k, got[k], v)
				}
			}
		})
	}
}

// Only the sequential case is tested: on a parallel stream the panic is
// raised inside a pipeline goroutine and cannot be recovered yet.
func TestCollectors_ToUniqueKeysMapCollector_PanicsOnDuplicateKey(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("did not panic on a duplicate key")
		}
	}()
	CollectByCollector(Of("a", "b", "a"), ToUniqueKeysMapCollector(
		func(s string) string { return s },
		func(s string) int { return len(s) },
	))
}

func TestCollectors_ReducingToOptionalCollector(t *testing.T) {
	add := func(a, b int) int { return a + b }
	for _, parallel := range []bool{false, true} {
		name := "serial"
		if parallel {
			name = "parallel"
		}
		t.Run(name, func(t *testing.T) {
			source := func(data ...int) Stream[int] {
				s := Of(data...)
				if parallel {
					s = s.Parallel()
				}
				return s
			}

			got := CollectByCollector(source(makeIntData(100)...), ReducingToOptionalCollector(add))
			if !got.IsPresent() || got.Get() != 4950 {
				t.Errorf("sum of 0..99 = %v, want Optional[4950]", got)
			}

			got = CollectByCollector(source(7), ReducingToOptionalCollector(add))
			if !got.IsPresent() || got.Get() != 7 {
				t.Errorf("single element = %v, want Optional[7]", got)
			}

			got = CollectByCollector(source(), ReducingToOptionalCollector(add))
			if got.IsPresent() {
				t.Errorf("empty stream = %v, want empty", got)
			}
		})
	}
}

func ulp(x float64) float64 {
	return math.Nextafter(x, math.Inf(1)) - x
}

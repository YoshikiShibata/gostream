// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"math"
	"testing"
)

func TestInt64SummaryStatistics(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		var s Int64SummaryStatistics
		if s.Count() != 0 || s.Sum() != 0 || s.Average() != 0 {
			t.Errorf("empty: count=%d sum=%d average=%g, want 0, 0, 0", s.Count(), s.Sum(), s.Average())
		}
		if s.Min() != math.MaxInt64 || s.Max() != math.MinInt64 {
			t.Errorf("empty: min=%d max=%d, want MaxInt64, MinInt64", s.Min(), s.Max())
		}
	})
	t.Run("values", func(t *testing.T) {
		var s Int64SummaryStatistics
		for _, v := range []int64{3, -1, 4} {
			s.Accept(v)
		}
		if s.Count() != 3 || s.Sum() != 6 || s.Min() != -1 || s.Max() != 4 || s.Average() != 2 {
			t.Errorf("got %v", &s)
		}
	})
	t.Run("combine", func(t *testing.T) {
		var a, b, empty Int64SummaryStatistics
		a.Accept(5)
		b.Accept(-7)
		b.Accept(9)
		a.Combine(&b)
		a.Combine(&empty)
		if a.Count() != 3 || a.Sum() != 7 || a.Min() != -7 || a.Max() != 9 {
			t.Errorf("got %v", &a)
		}
	})
	t.Run("String", func(t *testing.T) {
		var s Int64SummaryStatistics
		s.Accept(1)
		s.Accept(2)
		want := "Int64SummaryStatistics{count=2, sum=3, min=1, average=1.500000, max=2}"
		if got := s.String(); got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	})
}

func TestFloat64SummaryStatistics(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		var s Float64SummaryStatistics
		if s.Count() != 0 || s.Sum() != 0 || s.Average() != 0 {
			t.Errorf("empty: count=%d sum=%g average=%g, want 0, 0, 0", s.Count(), s.Sum(), s.Average())
		}
		if !math.IsInf(s.Min(), 1) || !math.IsInf(s.Max(), -1) {
			t.Errorf("empty: min=%g max=%g, want +Inf, -Inf", s.Min(), s.Max())
		}
	})
	t.Run("values are not truncated", func(t *testing.T) {
		var s Float64SummaryStatistics
		for _, v := range []float64{1.5, -0.25, 2.25} {
			s.Accept(v)
		}
		if s.Count() != 3 || s.Sum() != 3.5 || s.Min() != -0.25 || s.Max() != 2.25 {
			t.Errorf("got %v", &s)
		}
		if want := 3.5 / 3; s.Average() != want {
			t.Errorf("Average() = %g, want %g", s.Average(), want)
		}
	})
	t.Run("compensated sum", func(t *testing.T) {
		// 1e-16 is below half an ulp of 1.0: a naive sum stays at 1.0.
		var s Float64SummaryStatistics
		s.Accept(1.0)
		for range 10 {
			s.Accept(1e-16)
		}
		if want := 1.000000000000001; s.Sum() != want {
			t.Errorf("Sum() = %.17g, want %.17g", s.Sum(), want)
		}
	})
	t.Run("NaN propagates to min and max", func(t *testing.T) {
		var s Float64SummaryStatistics
		s.Accept(1)
		s.Accept(math.NaN())
		if !math.IsNaN(s.Min()) || !math.IsNaN(s.Max()) {
			t.Errorf("min=%g max=%g, want NaN, NaN", s.Min(), s.Max())
		}
	})
	t.Run("infinities", func(t *testing.T) {
		var s Float64SummaryStatistics
		s.Accept(math.Inf(1))
		s.Accept(math.Inf(1))
		if !math.IsInf(s.Sum(), 1) {
			t.Errorf("Sum() = %g, want +Inf", s.Sum())
		}
	})
	t.Run("combine", func(t *testing.T) {
		var a, b, empty Float64SummaryStatistics
		a.Accept(0.5)
		b.Accept(-1.5)
		b.Accept(4)
		a.Combine(&b)
		a.Combine(&empty)
		if a.Count() != 3 || a.Sum() != 3 || a.Min() != -1.5 || a.Max() != 4 {
			t.Errorf("got %v", &a)
		}
	})
	t.Run("String", func(t *testing.T) {
		var s Float64SummaryStatistics
		s.Accept(0.5)
		s.Accept(2)
		want := "Float64SummaryStatistics{count=2, sum=2.500000, min=0.500000, average=1.250000, max=2.000000}"
		if got := s.String(); got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	})
}

func TestSummarizingCollectors(t *testing.T) {
	const n = 1000
	for _, parallel := range []bool{false, true} {
		src := func() Stream[int] {
			s := RangeClosed(1, n)
			if parallel {
				s = s.Parallel()
			}
			return s
		}
		t.Run(map[bool]string{false: "serial", true: "parallel"}[parallel], func(t *testing.T) {
			is := CollectByCollector(src(), SummarizingInt64Collector(func(v int) int64 { return int64(v) }))
			if is.Count() != n || is.Sum() != n*(n+1)/2 || is.Min() != 1 || is.Max() != n {
				t.Errorf("SummarizingInt64Collector = %v", is)
			}

			fs := CollectByCollector(src(), SummarizingFloat64Collector(func(v int) float64 { return float64(v) / 2 }))
			if fs.Count() != n || fs.Sum() != n*(n+1)/4 || fs.Min() != 0.5 || fs.Max() != n/2 {
				t.Errorf("SummarizingFloat64Collector = %v", fs)
			}
		})
	}
}

func TestCountingCollector_ReturnsInt(t *testing.T) {
	var got int = CollectByCollector(Of("a", "b", "c").Parallel(), CountingCollector[string]())
	if got != 3 {
		t.Errorf("CountingCollector = %d, want 3", got)
	}
}

// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"fmt"
	"math"
)

// Int64SummaryStatistics collects statistics such as count, sum, min, max
// and average of int64 values, like Java's LongSummaryStatistics. The zero
// value is ready to use. It is produced by SummarizingInt64Collector.
type Int64SummaryStatistics struct {
	count int
	sum   int64
	min   int64
	max   int64
}

// Accept records a new value into the summary information.
func (s *Int64SummaryStatistics) Accept(value int64) {
	if s.count == 0 {
		s.min, s.max = value, value
	} else {
		s.min = min(s.min, value)
		s.max = max(s.max, value)
	}
	s.count++
	s.sum += value
}

// Combine combines the state of other into this one.
func (s *Int64SummaryStatistics) Combine(other *Int64SummaryStatistics) {
	if other.count == 0 {
		return
	}
	if s.count == 0 {
		*s = *other
		return
	}
	s.count += other.count
	s.sum += other.sum
	s.min = min(s.min, other.min)
	s.max = max(s.max, other.max)
}

// Count returns the number of values recorded.
func (s *Int64SummaryStatistics) Count() int { return s.count }

// Sum returns the sum of values recorded, or zero if none.
func (s *Int64SummaryStatistics) Sum() int64 { return s.sum }

// Min returns the minimum value recorded, or math.MaxInt64 if none.
func (s *Int64SummaryStatistics) Min() int64 {
	if s.count == 0 {
		return math.MaxInt64
	}
	return s.min
}

// Max returns the maximum value recorded, or math.MinInt64 if none.
func (s *Int64SummaryStatistics) Max() int64 {
	if s.count == 0 {
		return math.MinInt64
	}
	return s.max
}

// Average returns the arithmetic mean of values recorded, or zero if none.
func (s *Int64SummaryStatistics) Average() float64 {
	if s.count == 0 {
		return 0
	}
	return float64(s.sum) / float64(s.count)
}

// String returns a string representation of the statistics, in the format
// of Java's LongSummaryStatistics.
func (s *Int64SummaryStatistics) String() string {
	return fmt.Sprintf("Int64SummaryStatistics{count=%d, sum=%d, min=%d, average=%f, max=%d}",
		s.Count(), s.Sum(), s.Min(), s.Average(), s.Max())
}

// Float64SummaryStatistics collects statistics such as count, sum, min,
// max and average of float64 values, like Java's DoubleSummaryStatistics.
// The sum is computed with compensated (Kahan) summation. The zero value
// is ready to use. It is produced by SummarizingFloat64Collector.
type Float64SummaryStatistics struct {
	count int
	sum   compensatedSum
	min   float64
	max   float64
}

// Accept records a new value into the summary information. If the value
// is NaN, Min and Max return NaN.
func (s *Float64SummaryStatistics) Accept(value float64) {
	if s.count == 0 {
		s.min, s.max = value, value
	} else {
		s.min = min(s.min, value)
		s.max = max(s.max, value)
	}
	s.count++
	s.sum.add(value)
}

// Combine combines the state of other into this one.
func (s *Float64SummaryStatistics) Combine(other *Float64SummaryStatistics) {
	if other.count == 0 {
		return
	}
	if s.count == 0 {
		*s = *other
		return
	}
	s.count += other.count
	s.sum.combine(&other.sum)
	s.min = min(s.min, other.min)
	s.max = max(s.max, other.max)
}

// Count returns the number of values recorded.
func (s *Float64SummaryStatistics) Count() int { return s.count }

// Sum returns the sum of values recorded, or zero if none.
func (s *Float64SummaryStatistics) Sum() float64 { return s.sum.value() }

// Min returns the minimum value recorded, +Inf if none, or NaN if any
// recorded value was NaN.
func (s *Float64SummaryStatistics) Min() float64 {
	if s.count == 0 {
		return math.Inf(1)
	}
	return s.min
}

// Max returns the maximum value recorded, -Inf if none, or NaN if any
// recorded value was NaN.
func (s *Float64SummaryStatistics) Max() float64 {
	if s.count == 0 {
		return math.Inf(-1)
	}
	return s.max
}

// Average returns the arithmetic mean of values recorded, or zero if none.
func (s *Float64SummaryStatistics) Average() float64 {
	if s.count == 0 {
		return 0
	}
	return s.Sum() / float64(s.count)
}

// String returns a string representation of the statistics, in the format
// of Java's DoubleSummaryStatistics.
func (s *Float64SummaryStatistics) String() string {
	return fmt.Sprintf("Float64SummaryStatistics{count=%d, sum=%f, min=%f, average=%f, max=%f}",
		s.Count(), s.Sum(), s.Min(), s.Average(), s.Max())
}

// compensatedSum is a sum of float64 values computed with Kahan summation,
// as in Java's Collectors and DoubleSummaryStatistics.
type compensatedSum struct {
	high float64 // high-order bits of the sum
	comp float64 // negated low-order bits of the sum
	// simple is the naive sum, used when the compensated sum is
	// spuriously NaN after adding same-signed infinities.
	simple float64
}

func (s *compensatedSum) add(value float64) {
	s.addCompensated(value)
	s.simple += value
}

func (s *compensatedSum) addCompensated(value float64) {
	tmp := value - s.comp
	sum := s.high + tmp
	s.comp = (sum - s.high) - tmp
	s.high = sum
}

func (s *compensatedSum) combine(other *compensatedSum) {
	s.addCompensated(other.high)
	// Subtract the negated compensation of other (JDK-8214761).
	s.addCompensated(-other.comp)
	s.simple += other.simple
}

func (s *compensatedSum) value() float64 {
	// Subtracting the negated low-order bits gives better error bounds
	// (JDK-8214761).
	sum := s.high - s.comp
	if math.IsNaN(sum) && math.IsInf(s.simple, 0) {
		return s.simple
	}
	return sum
}

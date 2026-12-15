// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"fmt"
	"math"
)

// SummaryStatistics collects statistics such as count, sum, min, max and
// average of Number values. It is produced by SummarizingCollector.
//
// Values are accumulated as int64, so floating-point values are truncated
// toward zero. For an empty set of values, GetMin returns math.MaxInt64 and
// GetMax returns math.MinInt64.
type SummaryStatistics[T Number] struct {
	count int64
	sum   int64
	min   int64
	max   int64
}

// NewSummaryStatistics returns an empty SummaryStatistics.
func NewSummaryStatistics[T Number]() *SummaryStatistics[T] {
	return &SummaryStatistics[T]{
		count: 0,
		sum:   0,
		min:   math.MaxInt64,
		max:   math.MinInt64,
	}
}

func (i *SummaryStatistics[T]) accept(value T) {
	i.count++
	i.sum += int64(value)
	i.min = min(i.min, int64(value))
	i.max = max(i.max, int64(value))
}

func (i *SummaryStatistics[T]) combine(other *SummaryStatistics[T]) {
	i.count += other.count
	i.sum += other.sum
	i.min = min(i.min, other.min)
	i.max = max(i.max, other.max)
}

// GetCount returns the number of values recorded.
func (i *SummaryStatistics[T]) GetCount() int64 {
	return i.count
}

// GetSum returns the sum of values recorded, or zero if none.
func (i *SummaryStatistics[T]) GetSum() int64 {
	return i.sum
}

// GetMin returns the minimum value recorded, or math.MaxInt64 if none.
func (i *SummaryStatistics[T]) GetMin() int64 {
	return i.min
}

// GetMax returns the maximum value recorded, or math.MinInt64 if none.
func (i *SummaryStatistics[T]) GetMax() int64 {
	return i.max
}

// GetAverage returns the arithmetic mean of values recorded, or zero if none.
func (i *SummaryStatistics[T]) GetAverage() float64 {
	if i.count > 0 {
		return float64(i.sum) / float64(i.count)
	}
	return 0.0
}

// String returns a string representation of the statistics for debugging.
func (i *SummaryStatistics[T]) String() string {
	return fmt.Sprintf("%#v", i)
}

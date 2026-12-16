// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"fmt"
	"strings"

	"github.com/YoshikiShibata/gostream/function"
)

// ToSliceCollector returns a Collector that accumulates the input elements
// into a new slice.
func ToSliceCollector[T any]() *Collector[T, *[]T, []T] {
	return &Collector[T, *[]T, []T]{
		supplier: func() *[]T {
			var t []T
			return &t
		},
		accumulator: func(t1 *[]T, t2 T) {
			*t1 = append(*t1, t2)
		},
		combiner: func(left, right *[]T) *[]T {
			*left = append(*left, *right...)
			return left
		},
		finisher: func(t *[]T) []T {
			return *t
		},
	}
}

// ToSetCollector returns a Collector that accumulates the input elements
// into a new map[T]bool.
func ToSetCollector[T comparable]() *Collector[T, map[T]bool, map[T]bool] {
	return &Collector[T, map[T]bool, map[T]bool]{
		supplier: func() map[T]bool {
			return make(map[T]bool)
		},
		accumulator: func(m map[T]bool, k T) {
			m[k] = true
		},
		combiner: func(left, right map[T]bool) map[T]bool {
			for k := range right {
				left[k] = true
			}
			return left
		},
		finisher: func(t map[T]bool) map[T]bool {
			return t
		},
	}
}

// JoiningCollector returns a Collector that concatenates the input elements
// into a string, in encounter order.
func JoiningCollector(
	sep string,
) *Collector[string, *[]string, string] {
	return &Collector[string, *[]string, string]{
		supplier: func() *[]string {
			var s []string
			return &s
		},
		accumulator: func(b *[]string, s string) {
			*b = append(*b, s)
		},
		combiner: func(left, right *[]string) *[]string {
			*left = append(*left, *right...)
			return left
		},
		finisher: func(b *[]string) string {
			return strings.Join(*b, sep)
		},
	}
}

// MappingCollector adapts a Collector accepting elements of type U
// to one accepting elements of type T by appling a mapping function
// to each input element before accumulation.
func MappingCollector[T, U, A, R any](
	mapper function.Function[T, U],
	downstream *Collector[U, A, R]) *Collector[T, A, R] {
	downstreamAccumulator := downstream.Accumulator()

	return &Collector[T, A, R]{
		supplier: downstream.Supplier(),
		accumulator: func(r A, t T) {
			downstreamAccumulator(r, mapper(t))
		},
		combiner: downstream.Combiner(),
		finisher: downstream.Finisher(),
	}
}

// FlatMappingCollector adapts Collector accepting elements of type U to one
// accepting elements of type T by applying a flat mapping function to each
// input element before accumulation. The flat mapping function maps an input
// elements to a Stream covering zero or more output elements that are then
// accumulated downstream.
func FlatMappingCollector[T, U, A, R any](
	mapper function.Function[T, Stream[U]],
	downstream *Collector[U, A, R]) *Collector[T, A, R] {
	downstreamAccumulator := downstream.Accumulator()

	return &Collector[T, A, R]{
		supplier: downstream.Supplier(),
		accumulator: func(r A, t T) {
			mapper(t).ForEach(func(u U) {
				downstreamAccumulator(r, u)
			})
		},
		combiner: downstream.Combiner(),
		finisher: downstream.Finisher(),
	}
}

// FilteringCollector adapts a Collector to one accepting elements of the same
// type T by applying the predicate to each input element and only accumulating
// if the predicate returns true
func FilteringCollector[T, A, R any](
	predicate function.Predicate[T],
	downstream *Collector[T, A, R],
) *Collector[T, A, R] {
	downstreamAccumulator := downstream.Accumulator()

	return &Collector[T, A, R]{
		supplier: downstream.Supplier(),
		accumulator: func(r A, t T) {
			if predicate(t) {
				downstreamAccumulator(r, t)
			}
		},
		combiner: downstream.Combiner(),
		finisher: downstream.Finisher(),
	}
}

// GroupingByToSliceCollector returns a Collector implementing a "group by"
// operation on input elements of type T, grouping elements according to a
// classification function, and returning the results in a map.
//
// The classification function maps elements to some key type K.
// The collector produces a map[K][]T whoses keys are value resulting from
// applying the classification function to the input elements which map to
// the associated key under the classification function.
func GroupingByToSliceCollector[T any, K comparable](
	classifer function.Function[T, K],
) *Collector[T, map[K]*[]T, map[K][]T] {
	return GroupingByCollector(classifer, ToSliceCollector[T]())
}

// GroupingByCollector returns a Collector implementing a cascaded "group by"
// opertion on input elements of type T, grouping elements according to a
// classifier function, and then performing a reduction operation on the values
// associated with a give key using the specified downstream Collector.
func GroupingByCollector[T any, K comparable, A, D any](
	classifier function.Function[T, K],
	downstream *Collector[T, A, D],
) *Collector[T, map[K]A, map[K]D] {

	downstreamSupplier := downstream.Supplier()
	downstreamAccumulator := downstream.Accumulator()

	return &Collector[T, map[K]A, map[K]D]{
		supplier: func() map[K]A {
			return make(map[K]A)
		},
		accumulator: func(m map[K]A, t T) {
			key := classifier(t)
			a, ok := m[key]
			if !ok {
				a = downstreamSupplier()
				m[key] = a
			}
			downstreamAccumulator(a, t)
		},
		combiner: func(m1, m2 map[K]A) map[K]A {
			for k, a := range m2 {
				_, ok := m1[k]
				if ok {
					a = downstream.Combiner()(m1[k], a)
				}
				m1[k] = a
			}
			return m1
		},
		finisher: func(a map[K]A) map[K]D {
			result := make(map[K]D)
			for k, v := range a {
				result[k] = downstream.Finisher()(v)
			}
			return result
		},
	}
}

// PartitioningByToSliceCollector returns a Collector which partitions the
// input elements according to a Predicated, and organizes them into
// a map[bool][]T.
func PartitioningByToSliceCollector[T any](
	predicate function.Predicate[T],
) *Collector[T, *[2]*[]T, map[bool][]T] {
	return PartitioningByCollector(predicate, ToSliceCollector[T]())
}

// PartitioningByCollector returs a Collector which partitions the input
// elements according to a Predicate, reduces the values in each partition
// according to antoher Collector, and organizes them into map[bool]D whose
// values are the result of the downstream reducation.
func PartitioningByCollector[T, D, A any](
	predicate function.Predicate[T],
	downstream *Collector[T, A, D],
) *Collector[T, *[2]A, map[bool]D] {
	downstreamAccumulator := downstream.Accumulator()

	return &Collector[T, *[2]A, map[bool]D]{
		supplier: func() *[2]A {
			var partition [2]A
			partition[0] = downstream.Supplier()()
			partition[1] = downstream.Supplier()()
			return &partition
		},
		accumulator: func(partition *[2]A, t T) {
			if predicate(t) {
				downstreamAccumulator((*partition)[1], t) // true
			} else {
				downstreamAccumulator((*partition)[0], t) // false
			}
		},
		combiner: func(p1, p2 *[2]A) *[2]A {
			var partition [2]A

			partition[0] = downstream.Combiner()((*p1)[0], (*p2)[0])
			partition[1] = downstream.Combiner()((*p1)[1], (*p2)[1])
			return &partition
		},
		finisher: func(partition *[2]A) map[bool]D {
			result := make(map[bool]D)
			result[false] = downstream.Finisher()((*partition)[0])
			result[true] = downstream.Finisher()((*partition)[1])
			return result
		},
	}
}

// ToUniqueKeysMapCollector returns a Collector that accumulates elements into
// a map[K]U whose keys and values are the result of applying the provided
// mapping functions to the input elements.
//
// If the mapped keys contains duplicates, this function panics.
func ToUniqueKeysMapCollector[T any, K comparable, U any](
	keyMapper function.Function[T, K],
	valueMapper function.Function[T, U],
) *Collector[T, map[K]U, map[K]U] {
	return &Collector[T, map[K]U, map[K]U]{
		supplier: func() map[K]U {
			return make(map[K]U)
		},
		accumulator: func(m map[K]U, t T) {
			key := keyMapper(t)
			value := valueMapper(t)

			if _, ok := m[key]; ok {
				panic(fmt.Sprintf("duplicated key: %v", key))
			}
			m[key] = value
		},
		combiner: func(m1, m2 map[K]U) map[K]U {
			for key, v2 := range m2 {
				if _, ok := m1[key]; ok {
					panic(fmt.Sprintf("duplicated key: %v", key))
				}

				m1[key] = v2
			}
			return m1
		},
		finisher: func(m map[K]U) map[K]U {
			return m
		},
	}
}

// ToMapCollector returns a Collector that accumulates elements into a map[K]U
// whose keys and values are the result of applying the provided mapping
// functions to the input elements.
//
// If mapped keys contains duplicates, the value mapping function is applied
// to each equal element, and the results are merged using the provided
// merging function.
func ToMapCollector[T any, K comparable, U any](
	keyMapper function.Function[T, K],
	valueMapper function.Function[T, U],
	mergeFunction function.BinaryOperator[U],
) *Collector[T, map[K]U, map[K]U] {
	return &Collector[T, map[K]U, map[K]U]{
		supplier: func() map[K]U {
			return make(map[K]U)
		},
		accumulator: func(m map[K]U, t T) {
			key := keyMapper(t)
			value := valueMapper(t)

			v, ok := m[key]
			if ok {
				value = mergeFunction(v, value)
			}
			m[key] = value
		},
		combiner: func(m1, m2 map[K]U) map[K]U {
			for key, v2 := range m2 {
				var value U

				v1, ok := m1[key]
				if ok {
					value = mergeFunction(v1, v2)
				} else {
					value = v2
				}
				m1[key] = value
			}
			return m1
		},
		finisher: func(m map[K]U) map[K]U {
			return m
		},
	}
}

// SummarizingInt64Collector returns a Collector which applies an
// int64-producing mapping function to each input element, and returns
// summary statistics for the resulting values.
func SummarizingInt64Collector[T any](
	mapper function.Function[T, int64],
) *Collector[T, *Int64SummaryStatistics, *Int64SummaryStatistics] {
	return &Collector[T, *Int64SummaryStatistics, *Int64SummaryStatistics]{
		supplier: func() *Int64SummaryStatistics {
			return new(Int64SummaryStatistics)
		},
		accumulator: func(s *Int64SummaryStatistics, t T) {
			s.Accept(mapper(t))
		},
		combiner: func(l, r *Int64SummaryStatistics) *Int64SummaryStatistics {
			l.Combine(r)
			return l
		},
		finisher: Identity[*Int64SummaryStatistics],
	}
}

// SummarizingFloat64Collector returns a Collector which applies a
// float64-producing mapping function to each input element, and returns
// summary statistics for the resulting values.
func SummarizingFloat64Collector[T any](
	mapper function.Function[T, float64],
) *Collector[T, *Float64SummaryStatistics, *Float64SummaryStatistics] {
	return &Collector[T, *Float64SummaryStatistics, *Float64SummaryStatistics]{
		supplier: func() *Float64SummaryStatistics {
			return new(Float64SummaryStatistics)
		},
		accumulator: func(s *Float64SummaryStatistics, t T) {
			s.Accept(mapper(t))
		},
		combiner: func(l, r *Float64SummaryStatistics) *Float64SummaryStatistics {
			l.Combine(r)
			return l
		},
		finisher: Identity[*Float64SummaryStatistics],
	}
}

// SummingCollector returns a Collector that produces the sum of a
// number-valued function applied to the input elements. If no elements are
// present, the result is 0.
func SummingCollector[T any, R Number](
	mapper function.Function[T, R],
) *Collector[T, *R, R] {
	return &Collector[T, *R, R]{
		supplier: func() *R {
			return new(R)
		},
		accumulator: func(a *R, t T) {
			*a += mapper(t)
		},
		combiner: func(a, b *R) *R {
			*a += *b
			return a
		},
		finisher: func(a *R) R {
			return *a
		},
	}
}

// CountingCollector returns a Collector accepting elements of type T that
// counts the number of input elements. If no elements are present, the result
// is 0.
func CountingCollector[T any]() *Collector[T, *int, int] {
	return SummingCollector[T, int](
		func(t T) int { return 1 },
	)
}

// ReducingCollector returns a Collector which performs a reduction of its
// input elements under a specified BinaryOperator using the provided
// identity.
func ReducingCollector[T any](
	identity T,
	op function.BinaryOperator[T],
) *Collector[T, *T, T] {
	return &Collector[T, *T, T]{
		supplier: func() *T {
			var t = identity
			return &t
		},
		accumulator: func(a *T, t T) {
			*a = op(*a, t)
		},
		combiner: func(a, b *T) *T {
			*a = op(*a, *b)
			return a
		},
		finisher: func(a *T) T {
			return *a
		},
	}
}

// ReducingToOptionalCollector returns a Collector that performs a reduction
// of its input elements under the specified BinaryOperator. The result is
// described as an Optional, which is empty if there are no input elements.
func ReducingToOptionalCollector[T any](
	op function.BinaryOperator[T],
) *Collector[T, *Optional[T], *Optional[T]] {
	accept := func(o *Optional[T], t T) {
		if o.present {
			o.value = op(o.value, t)
		} else {
			o.value = t
			o.present = true
		}
	}

	return &Collector[T, *Optional[T], *Optional[T]]{
		supplier: func() *Optional[T] {
			return OptionalEmpty[T]()
		},
		accumulator: func(a *Optional[T], t T) {
			accept(a, t)
		},
		combiner: func(a, b *Optional[T]) *Optional[T] {
			if b.present {
				accept(a, b.value)
			}
			return a
		},
		finisher: Identity[*Optional[T]],
	}
}

// MaxByCollector returns a Collector that produces the maximal element
// according to a given comparison function (see Stream.Max), described as
// an *Optional[T].
func MaxByCollector[T any](
	cmp func(a, b T) int,
) *Collector[T, *Optional[T], *Optional[T]] {
	return ReducingToOptionalCollector[T](
		func(a, b T) T {
			if cmp(a, b) >= 0 {
				return a
			}
			return b
		},
	)
}

// MinByCollector returns a Collector that produces the minimal element
// according to a given comparison function (see Stream.Min), described as
// an *Optional[T].
func MinByCollector[T any](
	cmp func(a, b T) int,
) *Collector[T, *Optional[T], *Optional[T]] {
	return ReducingToOptionalCollector[T](
		func(a, b T) T {
			if cmp(a, b) <= 0 {
				return a
			}
			return b
		},
	)
}

// AveragingInt64Collector returns a Collector that produces the arithmetic
// mean of an int64-valued function applied to the input elements. If no
// elements are present, the result is 0.
func AveragingInt64Collector[T any](
	mapper function.Function[T, int64],
) *Collector[T, *Int64SummaryStatistics, float64] {
	return averaging(SummarizingInt64Collector(mapper), (*Int64SummaryStatistics).Average)
}

// AveragingFloat64Collector returns a Collector that produces the arithmetic
// mean of a float64-valued function applied to the input elements. If no
// elements are present, the result is 0. The sum is computed with Kahan
// (compensated) summation to reduce the accumulated rounding error.
func AveragingFloat64Collector[T any](
	mapper function.Function[T, float64],
) *Collector[T, *Float64SummaryStatistics, float64] {
	return averaging(SummarizingFloat64Collector(mapper), (*Float64SummaryStatistics).Average)
}

// averaging replaces the finisher of a summarizing collector with average.
func averaging[T, A any](c *Collector[T, A, A], average func(A) float64) *Collector[T, A, float64] {
	return &Collector[T, A, float64]{
		supplier:    c.supplier,
		accumulator: c.accumulator,
		combiner:    c.combiner,
		finisher:    average,
	}
}

// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import "github.com/YoshikiShibata/gostream/function"

// OptionalOf returns an Optional describing the given value.
func OptionalOf[T any](value T) *Optional[T] {
	return &Optional[T]{
		value:   value,
		present: true,
	}
}

// OptionalEmpty returns an empty Optional instance. No value is present for
// this Optional.
func OptionalEmpty[T any]() *Optional[T] {
	return &Optional[T]{}
}

// OptionalMap returns an Optional describing the result of applying the
// given mapping function to a value if the value is present, otherwise
// returns an empty Optional.
func OptionalMap[U, T any](
	o *Optional[T],
	mapper function.Function[T, U],
) *Optional[U] {
	if !o.IsPresent() {
		return &Optional[U]{} // empty
	}
	return &Optional[U]{
		value:   mapper(o.value),
		present: true,
	}
}

// OptionalFlatMap returns the result of applying the given Optional-bearing
// mapping function to a value if the value is present, otherwise returns an
// empty Optional. It panics if the mapping function returns nil.
func OptionalFlatMap[U, T any](
	o *Optional[T],
	mapper function.Function[T, *Optional[U]],
) *Optional[U] {
	if !o.IsPresent() {
		return &Optional[U]{} // empty
	}
	r := mapper(o.value)
	if r == nil {
		panic("mapper returns nil")
	}
	return r
}

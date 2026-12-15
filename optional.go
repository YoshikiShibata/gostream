// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"fmt"

	"github.com/YoshikiShibata/gostream/function"
)

// Optional is a container object which may or may not contain a value.
// If a value is present, IsPresent() returns true, if no value is present,
// the object is considered empty and IsPresent() returns false.
// The zero value for Optional is an empty object ready to use.
type Optional[T any] struct {
	value   T
	present bool
}

// Get returns the value if it is present. Otherwise, Get panics.
func (o *Optional[T]) Get() T {
	if o.present {
		return o.value
	}
	panic("value is not present")
}

// IsPresent returns true if a value is present, otherwise false.
func (o *Optional[T]) IsPresent() bool {
	return o.present
}

// IsEmpty returns true if a value is not present, otherwise false.
func (o *Optional[T]) IsEmpty() bool {
	return !o.present
}

// IfPresent performs the given action with a value if the value is present,
// otherwise does nothing.
func (o *Optional[T]) IfPresent(action function.Consumer[T]) {
	if o.present {
		action(o.value)
	}
}

// IfPresentOrElse performs the given action with a value if the value is
// present, otherwise performs the given emptyAction.
func (o *Optional[T]) IfPresentOrElse(
	action function.Consumer[T],
	emptyAction func(),
) {
	if o.present {
		action(o.value)
	} else {
		emptyAction()
	}
}

// Filter returns an Optional describing a value if the value is present and
// the value matches the given predicate, otherwise returns an empty Optional.
func (o *Optional[T]) Filter(predicate function.Predicate[T]) *Optional[T] {
	if !o.present {
		return o // o is empty
	}
	if predicate(o.value) {
		return o // this value.
	}
	return &Optional[T]{} // empty
}

// Or returns an Optional describing a value if the value is present,
// otherwise returns an Optional produced by the supplying function.
func (o *Optional[T]) Or(supplier function.Supplier[*Optional[T]]) *Optional[T] {
	if o.present {
		return o
	}
	r := supplier()
	if r == nil {
		panic("supplier.Get returns nil")
	}
	return r
}

// Stream returns a Stream containing only a value if the value is present,
// Otherwise returns an empty Stream.
func (o *Optional[T]) Stream() Stream[T] {
	if o.present {
		return Of(o.value)
	}
	return Empty[T]()
}

// OrElse returns a value if the value is present, otherwise returns other.
func (o *Optional[T]) OrElse(other T) T {
	if o.present {
		return o.value
	}
	return other
}

// OrElseGet returns a value if the value is present, otherwise returns
// the result produced by the supplying function.
func (o *Optional[T]) OrElseGet(supplier function.Supplier[T]) T {
	if o.present {
		return o.value
	}
	return supplier()
}

// OrElsePanic returns a value if the value is present, otherwise panics.
func (o *Optional[T]) OrElsePanic() T {
	if o.present {
		return o.value
	}
	panic("no value is present")
}

// String returns a non-empty string representation of this Optional
// suitable for debugging. The exact presentation format is unspecified
// and may vary between implementations and versions.
func (o *Optional[T]) String() string {
	if o.present {
		return fmt.Sprintf("Optional[%v]", o.value)
	}
	return "Optional.empty"
}

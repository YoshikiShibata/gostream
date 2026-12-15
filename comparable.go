// Copyright © 2021 Yoshiki Shibata. All rights reserved.

package gostream

// Comparable is implemented by types that define a total order on their
// values, like Java's Comparable. CompareTo returns a negative integer, zero
// or a positive integer as the receiver is less than, equal to, or greater
// than o.
type Comparable[T any] interface {
	CompareTo(o T) int
}

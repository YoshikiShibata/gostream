// Copyright © 2021 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"testing"
)

func index[T Comparable[T]](s []T, e T) int {
	for i, v := range s {
		if e.CompareTo(v) == 0 {
			return i
		}
	}
	return -1
}

type equalInt int

func (a equalInt) CompareTo(b equalInt) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	case a == b:
		return 0
	}
	panic("Not Reachable")
}

// A type implementing Comparable can be used with a function constrained
// by Comparable[T].
func TestComparable(t *testing.T) {
	s := []equalInt{3, 1, 4, 1, 5}
	if got := index(s, 1); got != 1 {
		t.Errorf("index(s, 1) = %d, want 1", got)
	}
	if got := index(s, 9); got != -1 {
		t.Errorf("index(s, 9) = %d, want -1", got)
	}
}

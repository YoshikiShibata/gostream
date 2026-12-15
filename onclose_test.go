// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"slices"
	"testing"
)

func TestStream_OnClose_RunsHandlerOnce(t *testing.T) {
	count := 0
	s := Of(1, 2, 3).OnClose(func() { count++ })
	s.Close()
	s.Close() // second call is a no-op
	if count != 1 {
		t.Errorf("handler ran %d times, want 1", count)
	}
}

func TestStream_OnClose_RunsHandlersInOrder(t *testing.T) {
	var order []int
	s := Of(1, 2, 3).
		OnClose(func() { order = append(order, 1) }).
		OnClose(func() { order = append(order, 2) }).
		OnClose(func() { order = append(order, 3) })
	s.Close()
	want := []int{1, 2, 3}
	if !slices.Equal(order, want) {
		t.Errorf("order %v, want %v", order, want)
	}
}

func TestStream_OnClose_HandlersSharedAcrossIntermediates(t *testing.T) {
	// A handler registered before intermediate operations should still
	// fire when close is called on the derived Stream.
	closed := false
	derived := Of(1, 2, 3, 4).
		OnClose(func() { closed = true }).
		Filter(func(v int) bool { return v > 1 }).
		Map(func(v int) int { return v * 2 })
	_ = derived.ToSlice()
	derived.Close()
	if !closed {
		t.Errorf("handler did not run when derived stream closed")
	}
}

func TestStream_OnClose_NoHandlerIsFine(t *testing.T) {
	// Close on a stream with no handlers should not panic.
	Of(1, 2, 3).Close()
}

func TestStream_OnClose_PropagatedByTopLevelFunctions(t *testing.T) {
	tests := map[string]func(s Stream[int]) Stream[int]{
		"Distinct":        func(s Stream[int]) Stream[int] { return Distinct(s) },
		"Sorted":          func(s Stream[int]) Stream[int] { return Sorted(s) },
		"Sorted/parallel": func(s Stream[int]) Stream[int] { return Sorted(s.Parallel()) },
	}
	for name, derive := range tests {
		t.Run(name, func(t *testing.T) {
			count := 0
			derived := derive(Of(3, 1, 2, 1).OnClose(func() { count++ }))
			_ = derived.ToSlice()
			derived.Close()
			if count != 1 {
				t.Errorf("handler ran %d times, want 1", count)
			}
		})
	}
}

func TestStream_OnClose_ConcatClosesBothInputs(t *testing.T) {
	var order []string
	a := Of(1, 2).OnClose(func() { order = append(order, "a") })
	b := Of(3, 4).OnClose(func() { order = append(order, "b") })

	c := Concat(a, b).OnClose(func() { order = append(order, "c") })
	if got, want := c.ToSlice(), []int{1, 2, 3, 4}; !slices.Equal(got, want) {
		t.Fatalf("Concat = %v, want %v", got, want)
	}
	c.Close()
	c.Close() // second call is a no-op

	if want := []string{"a", "b", "c"}; !slices.Equal(order, want) {
		t.Errorf("close order %v, want %v", order, want)
	}

	// Closing the inputs afterwards must not run their handlers again.
	a.Close()
	b.Close()
	if len(order) != 3 {
		t.Errorf("input handlers ran again: %v", order)
	}
}

func TestStream_OnClose_ConcatWithoutHandlers(t *testing.T) {
	Concat(Of(1), Of(2)).Close()

	closed := false
	Concat(Of(1), Of(2).OnClose(func() { closed = true })).Close()
	if !closed {
		t.Error("handler of the second input did not run")
	}
}

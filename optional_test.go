// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"strconv"
	"testing"
)

func isEven(n int) bool { return n%2 == 0 }

func TestOptional_Filter(t *testing.T) {
	tests := map[string]struct {
		o           *Optional[int]
		wantPresent bool
		wantValue   int
	}{
		"present and matches":   {OptionalOf(4), true, 4},
		"present and no match":  {OptionalOf(3), false, 0},
		"empty":                 {OptionalEmpty[int](), false, 0},
		"present zero, matches": {OptionalOf(0), true, 0},
		"zero value is empty":   {&Optional[int]{}, false, 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := tt.o.Filter(isEven)
			if got.IsPresent() != tt.wantPresent {
				t.Fatalf("IsPresent() = %v, want %v", got.IsPresent(), tt.wantPresent)
			}
			if tt.wantPresent && got.Get() != tt.wantValue {
				t.Errorf("Get() = %d, want %d", got.Get(), tt.wantValue)
			}
		})
	}
}

func TestOptional_FilterDoesNotCallPredicateWhenEmpty(t *testing.T) {
	called := false
	OptionalEmpty[int]().Filter(func(int) bool { called = true; return true })
	if called {
		t.Error("predicate was called on an empty Optional")
	}
}

func TestOptionalMap(t *testing.T) {
	t.Run("present", func(t *testing.T) {
		got := OptionalMap(OptionalOf(42), strconv.Itoa)
		if !got.IsPresent() || got.Get() != "42" {
			t.Errorf("OptionalMap(Optional[42], Itoa) = %v, want Optional[42]", got)
		}
	})
	t.Run("empty", func(t *testing.T) {
		called := false
		got := OptionalMap(OptionalEmpty[*int](), func(p *int) int { called = true; return *p })
		if got.IsPresent() {
			t.Errorf("OptionalMap(empty) = %v, want empty", got)
		}
		if called {
			t.Error("mapper was called on an empty Optional")
		}
	})
}

func TestOptionalFlatMap(t *testing.T) {
	half := func(n int) *Optional[int] {
		if n%2 != 0 {
			return OptionalEmpty[int]()
		}
		return OptionalOf(n / 2)
	}
	if got := OptionalFlatMap(OptionalOf(8), half); !got.IsPresent() || got.Get() != 4 {
		t.Errorf("FlatMap(8) = %v, want Optional[4]", got)
	}
	if got := OptionalFlatMap(OptionalOf(3), half); got.IsPresent() {
		t.Errorf("FlatMap(3) = %v, want empty", got)
	}
	if got := OptionalFlatMap(OptionalEmpty[int](), half); got.IsPresent() {
		t.Errorf("FlatMap(empty) = %v, want empty", got)
	}
}

func TestOptional_Accessors(t *testing.T) {
	present := OptionalOf(7)
	empty := OptionalEmpty[int]()

	if !present.IsPresent() || present.IsEmpty() {
		t.Error("present Optional: IsPresent/IsEmpty wrong")
	}
	if empty.IsPresent() || !empty.IsEmpty() {
		t.Error("empty Optional: IsPresent/IsEmpty wrong")
	}
	if got := present.OrElse(1); got != 7 {
		t.Errorf("present.OrElse(1) = %d, want 7", got)
	}
	if got := empty.OrElse(1); got != 1 {
		t.Errorf("empty.OrElse(1) = %d, want 1", got)
	}
	if got := present.OrElseGet(func() int { return 1 }); got != 7 {
		t.Errorf("present.OrElseGet = %d, want 7", got)
	}
	if got := empty.OrElseGet(func() int { return 1 }); got != 1 {
		t.Errorf("empty.OrElseGet = %d, want 1", got)
	}
	if got := present.OrElsePanic(); got != 7 {
		t.Errorf("present.OrElsePanic() = %d, want 7", got)
	}
	if got := present.Or(func() *Optional[int] { return OptionalOf(1) }).Get(); got != 7 {
		t.Errorf("present.Or = %d, want 7", got)
	}
	if got := empty.Or(func() *Optional[int] { return OptionalOf(1) }).Get(); got != 1 {
		t.Errorf("empty.Or = %d, want 1", got)
	}
	if got := present.Stream().ToSlice(); len(got) != 1 || got[0] != 7 {
		t.Errorf("present.Stream() = %v, want [7]", got)
	}
	if got := empty.Stream().Count(); got != 0 {
		t.Errorf("empty.Stream().Count() = %d, want 0", got)
	}
	if got := present.String(); got != "Optional[7]" {
		t.Errorf("present.String() = %q", got)
	}
	if got := empty.String(); got != "Optional.empty" {
		t.Errorf("empty.String() = %q", got)
	}
}

func TestOptional_IfPresent(t *testing.T) {
	var got []string
	OptionalOf(1).IfPresent(func(int) { got = append(got, "present") })
	OptionalEmpty[int]().IfPresent(func(int) { got = append(got, "empty") })
	OptionalOf(1).IfPresentOrElse(func(int) { got = append(got, "action") }, func() { got = append(got, "else") })
	OptionalEmpty[int]().IfPresentOrElse(func(int) { got = append(got, "action2") }, func() { got = append(got, "else2") })

	want := []string{"present", "action", "else2"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestOptional_PanicsWhenEmpty(t *testing.T) {
	for name, f := range map[string]func(){
		"Get":         func() { OptionalEmpty[int]().Get() },
		"OrElsePanic": func() { OptionalEmpty[int]().OrElsePanic() },
		"Or nil":      func() { OptionalEmpty[int]().Or(func() *Optional[int] { return nil }) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("did not panic")
				}
			}()
			f()
		})
	}
}

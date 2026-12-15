// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"testing"
)

// assertPanicsAtCallSite checks that f panics on the calling goroutine.
// A panic raised inside a pipeline goroutine would crash the test binary
// instead of being recovered here.
func assertPanicsAtCallSite(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Error("did not panic")
		}
	}()
	f()
}

func TestStream_NegativeArgumentsPanic(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		name := "serial"
		if parallel {
			name = "parallel"
		}
		source := func() Stream[int] {
			s := Of(1, 2, 3)
			if parallel {
				s = s.Parallel()
			}
			return s
		}
		t.Run(name+"/Limit", func(t *testing.T) {
			assertPanicsAtCallSite(t, func() { source().Limit(-1) })
		})
		t.Run(name+"/Skip", func(t *testing.T) {
			assertPanicsAtCallSite(t, func() { source().Skip(-1) })
		})
	}
}

func TestStream_SkipZeroAndBeyond(t *testing.T) {
	if got := Of(1, 2, 3).Skip(0).Count(); got != 3 {
		t.Errorf("Skip(0).Count() = %d, want 3", got)
	}
	if got := Of(1, 2, 3).Skip(5).Count(); got != 0 {
		t.Errorf("Skip(5).Count() = %d, want 0", got)
	}
}

func TestRange_EmptyWhenEndNotAfterStart(t *testing.T) {
	tests := map[string]Stream[int]{
		"Range(5, 3)":       Range(5, 3),
		"Range(3, 3)":       Range(3, 3),
		"RangeClosed(5, 3)": RangeClosed(5, 3),
	}
	for name, s := range tests {
		t.Run(name, func(t *testing.T) {
			if got := s.Count(); got != 0 {
				t.Errorf("Count() = %d, want 0", got)
			}
		})
	}
	if got := RangeClosed(3, 3).ToSlice(); len(got) != 1 || got[0] != 3 {
		t.Errorf("RangeClosed(3, 3) = %v, want [3]", got)
	}
}

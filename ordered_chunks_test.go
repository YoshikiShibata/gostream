// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"slices"
	"strconv"
	"testing"
)

func od(order uint64, data int) orderedData[int] {
	return orderedData[int]{order: order, data: data}
}

// ToSlice and the reductions put chunks back in encounter order by sorting
// them by their first order. Chunks that interleave, which no stage
// produces, must still give the elements in encounter order.
func TestParallel_OrderedChunks(t *testing.T) {
	tests := map[string][][]orderedData[int]{
		"chunks out of order": {
			{od(4, 4), od(5, 5)},
			{od(0, 0), od(1, 1)},
			{od(2, 2), od(3, 3)},
		},
		"chunks with gaps": {
			{od(7, 4), od(9, 5)},
			{od(0, 0), od(2, 1)},
			{od(3, 2), od(6, 3)},
		},
		"chunks that interleave": {
			{od(1, 1), od(4, 4)},
			{od(0, 0), od(5, 5)},
			{od(2, 2), od(3, 3)},
		},
	}
	want := []int{0, 1, 2, 3, 4, 5}
	for name, chunks := range tests {
		t.Run(name, func(t *testing.T) {
			assertNoLeak(t, func() {
				if got := fakeChunkStream(chunks...).ToSlice(); !slices.Equal(got, want) {
					t.Errorf("ToSlice() = %v, want %v", got, want)
				}
			})
			assertNoLeak(t, func() {
				// String concatenation is associative but not commutative.
				got := fakeChunkStream(chunks...).Map(func(v int) string {
					return strconv.Itoa(v)
				}).Reduce("", func(a, b string) string { return a + b })
				if got != "012345" {
					t.Errorf("Reduce() = %q, want %q", got, "012345")
				}
			})
		})
	}
}

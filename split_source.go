// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"math"
	"sync/atomic"
)

// sizedSource describes the elements of a source whose size is known and
// whose elements can be computed from their index without side effects:
// a slice (Of) or a range of integers (Range, RangeClosed). If ok, either
// data or at is set. It is a value, not a pointer, so that Of pays no
// extra allocation for it; Range and RangeClosed pay one, for at.
type sizedSource[T any] struct {
	ok   bool
	n    int
	data []T
	at   func(i int) T
}

func sliceSource[T any](data []T) sizedSource[T] {
	return sizedSource[T]{ok: true, n: len(data), data: data}
}

// maxSplitSize bounds the size of a split source, far below math.MaxInt64,
// so that its int64 cursor cannot overflow: every reader may advance it once
// more, by at most maxChunkSize, after the source is exhausted.
const maxSplitSize = math.MaxInt64 - 1<<32

// rangeSource returns the sizedSource of the n integers from start, not ok
// if n does not fit in an int or exceeds maxSplitSize. Integer arithmetic wraps, so start + T(i) is
// right for every type, even when the difference between two values of a
// signed type does not fit in it.
func rangeSource[T Integer](start T, n uint64) sizedSource[T] {
	if n > math.MaxInt || n > maxSplitSize {
		return sizedSource[T]{}
	}
	return sizedSource[T]{ok: true, n: int(n), at: func(i int) T { return start + T(i) }}
}

// splitSource is the source stage of a parallel stream made from a
// sizedSource. It runs no goroutine and has no channel: the goroutines that
// read it (the workers of the next stage, of a custom stage or of the
// terminal operation, which also run the stages fused after it) take
// the next range of indexes from an atomic counter and build the chunk
// themselves (see genericStream.take), as a Java Spliterator hands each
// thread a part of an array. This saves the source goroutine, which handles
// every element on its own, and a hand-off per chunk.
type splitSource[T any] struct {
	src  sizedSource[T]
	next atomic.Int64
}

// take returns the elements with the next n indexes (at least one, at most
// maxChunkSize), tagged with their index as encounter order, or false if
// there are none left. The ranges taken concurrently never overlap, so the
// orders of two chunks never interleave.
func (s *splitSource[T]) take(n int) ([]orderedData[T], bool) {
	n = min(max(n, 1), maxChunkSize)
	end := s.next.Add(int64(n))
	start := end - int64(n)
	if start >= int64(s.src.n) {
		return nil, false
	}
	end = min(end, int64(s.src.n))

	chunk := make([]orderedData[T], end-start)
	if s.src.data != nil {
		for i, v := range s.src.data[start:end] {
			chunk[i] = orderedData[T]{order: uint64(start) + uint64(i), data: v}
		}
	} else {
		for i := range chunk {
			index := int(start) + i
			chunk[i] = orderedData[T]{order: uint64(index), data: s.src.at(index)}
		}
	}
	return chunk, true
}

// newSplitStream returns a parallel source stage that reads src.
func newSplitStream[T any](src sizedSource[T], parallelCount int) *genericStream[T] {
	return &genericStream[T]{
		parallel:      true,
		parallelCount: parallelCount,
		gapless:       true,
		// nextReq is never read: closing it (Close, or the next stage
		// finishing) only has to be harmless. nextData stays nil, so a
		// reader that does not go through take would block forever.
		nextReq: make(chan int),
		split:   &splitSource[T]{src: src},
		fail:    newPipelineFailure(),
	}
}

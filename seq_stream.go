// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"fmt"
	"iter"
	"time"

	"github.com/YoshikiShibata/gostream/function"
)

// seqStream is a sequential stream implementation backed by iter.Seq[T].
// It avoids channel and goroutine overhead for sequential operations.
type seqStream[T any] struct {
	seq iter.Seq[T]

	// sized is ok for the sources whose size is known (Of, Range,
	// RangeClosed), and only for them: every operation returns a seqStream
	// without it. Parallel() then splits the source instead of feeding it
	// from one goroutine.
	sized sizedSource[T]
}

func (s *seqStream[T]) Close() {}

func (s *seqStream[T]) Sequential() streamImpl[T] { return s }

func (s *seqStream[T]) IsParallel() bool { return false }

func (s *seqStream[T]) Parallel() streamImpl[T] {
	return s.parallelStream(goMaxProcs)
}

// parallelStream returns a parallel genericStream with parallelCount
// workers per stage that reads s: a split source if the size of s is
// known, otherwise a source goroutine that iterates s. Either way there are
// no intermediate drain goroutines, which genericStream.Parallel() would
// create.
func (s *seqStream[T]) parallelStream(parallelCount int) *genericStream[T] {
	if s.sized.ok {
		return newSplitStream(s.sized, parallelCount)
	}
	return s.newSource(true, parallelCount)
}

// toGenericStream converts a seqStream to a non-parallel channel-based
// genericStream.
func (s *seqStream[T]) toGenericStream() *genericStream[T] {
	return s.newSource(false, 1)
}

// newSource starts a goroutine that feeds the elements of s, tagged with
// their encounter order, into a source stage of a genericStream: one chunk
// of as many elements as requested per request on nextReq. The goroutine stops iterating s as soon
// as nextReq is closed, which happens when the pipeline finishes or is
// cancelled (e.g. by Close or a short-circuiting operation).
func (s *seqStream[T]) newSource(parallel bool, parallelCount int) *genericStream[T] {
	nextReq := make(chan int, parallelCount)
	nextData := make(chan []orderedData[T], parallelCount*2)

	upstream := s.seq
	fail := newPipelineFailure()
	go func() {
		// User callbacks of the sequential stages (and FileLines read
		// errors) run here. A panic is recorded and ends the stream.
		defer func() {
			close(nextData)
			// Absorb requests until downstream closes nextReq.
			for range nextReq {
			}
		}()
		defer fail.recoverPanic()

		// requested waits for downstream to request elements and returns
		// how many. It returns false if the pipeline has finished or must
		// stop early. Wait before upstream evaluates an element, not after:
		// evaluating ahead would run user callbacks that nobody asked for.
		// A callback that is still running when the last element is taken
		// (e.g. the rest of a MapMulti mapper after emit) can finish after
		// the terminal operation has returned.
		requested := func() (int, bool) {
			n, ok := <-nextReq
			return n, ok && !fail.shouldStop()
		}
		n, ok := requested()
		if !ok {
			return
		}

		// A chunk is sent only when it is full, so a slow source (a pipe
		// read by FileLines, Generate reading a channel) would delay every
		// element by a whole chunk. size keeps chunks short when producing
		// the elements takes long.
		var size chunkSizer
		want := min(n, size.next())
		start := time.Now()

		order := uint64(0)
		var chunk []orderedData[T]
		upstream(func(v T) bool {
			chunk = append(chunk, orderedData[T]{order: order, data: v})
			order++
			if len(chunk) < want {
				return !fail.shouldStop()
			}
			size.observe(len(chunk), time.Since(start))
			nextData <- chunk
			chunk = nil
			n, ok = requested()
			want = min(n, size.next())
			start = time.Now()
			return ok
		})
		// Answer the pending request with the last elements, if any;
		// closing nextData answers it otherwise.
		if len(chunk) > 0 && !fail.shouldStop() {
			nextData <- chunk
		}
	}()

	return &genericStream[T]{
		parallel:      parallel,
		parallelCount: parallelCount,
		gapless:       true,
		nextReq:       nextReq,
		nextData:      nextData,
		fail:          fail,
	}
}

// asGenericStream converts a streamImpl to a *genericStream, converting
// seqStream to genericStream if necessary.
func asGenericStream[T any](s streamImpl[T]) *genericStream[T] {
	if ss, ok := s.(*seqStream[T]); ok {
		return ss.toGenericStream()
	}
	return s.(*genericStream[T])
}

// --- Intermediate operations ---

func (s *seqStream[T]) Filter(predicate function.Predicate[T]) streamImpl[T] {
	upstream := s.seq
	return &seqStream[T]{
		seq: func(yield func(T) bool) {
			upstream(func(v T) bool {
				if predicate(v) {
					return yield(v)
				}
				return true
			})
		},
	}
}

func (s *seqStream[T]) Sorted(cmp func(a, b T) int) streamImpl[T] {
	upstream := s.seq
	return &seqStream[T]{
		seq: func(yield func(T) bool) {
			var data []T
			upstream(func(v T) bool {
				data = append(data, v)
				return true
			})
			sortStableFunc(data, cmp)
			for _, v := range data {
				if !yield(v) {
					return
				}
			}
		},
	}
}

func (s *seqStream[T]) Peek(action function.Consumer[T]) streamImpl[T] {
	upstream := s.seq
	return &seqStream[T]{
		seq: func(yield func(T) bool) {
			upstream(func(v T) bool {
				action(v)
				return yield(v)
			})
		},
	}
}

func (s *seqStream[T]) Limit(maxSize int) streamImpl[T] {
	if maxSize < 0 {
		panic(fmt.Sprintf("maxSize must not be negative: %v", maxSize))
	}
	if maxSize == 0 {
		return &seqStream[T]{
			seq: func(yield func(T) bool) {},
		}
	}
	upstream := s.seq
	return &seqStream[T]{
		seq: func(yield func(T) bool) {
			count := 0
			upstream(func(v T) bool {
				count++
				if !yield(v) {
					return false
				}
				return count < maxSize
			})
		},
	}
}

func (s *seqStream[T]) Skip(n int) streamImpl[T] {
	if n < 0 {
		panic(fmt.Sprintf("n must not be negative: %v", n))
	}
	upstream := s.seq
	return &seqStream[T]{
		seq: func(yield func(T) bool) {
			skipped := 0
			upstream(func(v T) bool {
				if skipped < n {
					skipped++
					return true
				}
				return yield(v)
			})
		},
	}
}

func (s *seqStream[T]) TakeWhile(predicate function.Predicate[T]) streamImpl[T] {
	upstream := s.seq
	return &seqStream[T]{
		seq: func(yield func(T) bool) {
			upstream(func(v T) bool {
				if !predicate(v) {
					return false
				}
				return yield(v)
			})
		},
	}
}

func (s *seqStream[T]) DropWhile(predicate function.Predicate[T]) streamImpl[T] {
	upstream := s.seq
	return &seqStream[T]{
		seq: func(yield func(T) bool) {
			dropping := true
			upstream(func(v T) bool {
				if dropping {
					if predicate(v) {
						return true
					}
					dropping = false
				}
				return yield(v)
			})
		},
	}
}

// --- Terminal operations ---

func (s *seqStream[T]) ForEach(action function.Consumer[T]) {
	s.seq(func(v T) bool {
		action(v)
		return true
	})
}

func (s *seqStream[T]) ToSlice() []T {
	var result []T
	s.seq(func(v T) bool {
		result = append(result, v)
		return true
	})
	return result
}

func (s *seqStream[T]) Reduce(
	identity T,
	accumulator function.BinaryOperator[T],
) T {
	result := identity
	s.seq(func(v T) bool {
		result = accumulator(result, v)
		return true
	})
	return result
}

func (s *seqStream[T]) ReduceToOptional(
	accumulator function.BinaryOperator[T],
) *Optional[T] {
	foundAny := false
	var result T
	s.seq(func(v T) bool {
		if !foundAny {
			foundAny = true
			result = v
		} else {
			result = accumulator(result, v)
		}
		return true
	})
	if foundAny {
		return OptionalOf(result)
	}
	return OptionalEmpty[T]()
}

func (s *seqStream[T]) Min(cmp func(a, b T) int) *Optional[T] {
	foundAny := false
	var result T
	s.seq(func(v T) bool {
		if !foundAny {
			foundAny = true
			result = v
		} else if cmp(v, result) < 0 {
			result = v
		}
		return true
	})
	if foundAny {
		return OptionalOf(result)
	}
	return OptionalEmpty[T]()
}

func (s *seqStream[T]) Max(cmp func(a, b T) int) *Optional[T] {
	foundAny := false
	var result T
	s.seq(func(v T) bool {
		if !foundAny {
			foundAny = true
			result = v
		} else if cmp(v, result) > 0 {
			result = v
		}
		return true
	})
	if foundAny {
		return OptionalOf(result)
	}
	return OptionalEmpty[T]()
}

func (s *seqStream[T]) Count() int {
	count := 0
	s.seq(func(T) bool {
		count++
		return true
	})
	return count
}

func (s *seqStream[T]) AnyMatch(predicate function.Predicate[T]) bool {
	found := false
	s.seq(func(v T) bool {
		if predicate(v) {
			found = true
			return false
		}
		return true
	})
	return found
}

func (s *seqStream[T]) AllMatch(predicate function.Predicate[T]) bool {
	allMatch := true
	s.seq(func(v T) bool {
		if !predicate(v) {
			allMatch = false
			return false
		}
		return true
	})
	return allMatch
}

func (s *seqStream[T]) NoneMatch(predicate function.Predicate[T]) bool {
	return !s.AnyMatch(predicate)
}

func (s *seqStream[T]) FindFirst() *Optional[T] {
	var result T
	found := false
	s.seq(func(v T) bool {
		result = v
		found = true
		return false
	})
	if found {
		return OptionalOf(result)
	}
	return OptionalEmpty[T]()
}

func (s *seqStream[T]) FindAny() *Optional[T] {
	return s.FindFirst()
}

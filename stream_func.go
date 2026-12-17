// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"cmp"
	"slices"

	"github.com/YoshikiShibata/gostream/function"
)

// newSeqStream constructs an internal *seqStream[T] from data.
// It is used to build the sequential implementation without wrapping
// it in the exported Stream[T] struct.
func newSeqStream[T any](data ...T) *seqStream[T] {
	return &seqStream[T]{
		seq: func(yield func(T) bool) {
			for _, v := range data {
				if !yield(v) {
					return
				}
			}
		},
	}
}

// mapImpl applies mapper to each element of impl and returns a new
// streamImpl[R]. It is used by the Stream[T].Map generic method and by
// the package-level Map function.
func mapImpl[T, R any](impl streamImpl[T], mapper function.Function[T, R]) streamImpl[R] {
	if ss, ok := impl.(*seqStream[T]); ok {
		upstream := ss.seq
		return &seqStream[R]{
			seq: func(yield func(R) bool) {
				upstream(func(v T) bool {
					return yield(mapper(v))
				})
			},
		}
	}

	gs := impl.(*genericStream[T])
	gs.markConsumed()

	newGS := newStage[R](gs)
	parallelCount := gs.parallelCount
	for range parallelCount {
		go transform(newGS, gs.nextData, func(c []orderedData[T]) []orderedData[R] {
			mapped := make([]orderedData[R], len(c))
			for i, od := range c {
				mapped[i] = orderedData[R]{order: od.order, data: mapper(od.data)}
			}
			return mapped
		})
	}
	return newGS
}

// mapMultiImpl applies mapper to each element of impl. The mapper emits
// zero or more R values via the provided emit callback, all of which
// appear in the resulting streamImpl[R]. It is used by the
// Stream[T].MapMulti generic method.
func mapMultiImpl[T, R any](
	impl streamImpl[T],
	mapper func(t T, emit func(R)),
) streamImpl[R] {
	if ss, ok := impl.(*seqStream[T]); ok {
		upstream := ss.seq
		return &seqStream[R]{
			seq: func(yield func(R) bool) {
				stopped := false
				upstream(func(v T) bool {
					mapper(v, func(r R) {
						if stopped {
							return
						}
						if !yield(r) {
							stopped = true
						}
					})
					return !stopped
				})
			},
		}
	}

	gs := impl.(*genericStream[T])
	gs.markConsumed()

	nextReq := make(chan int)
	nextData := make(chan []orderedData[R])
	fail := gs.failure()

	go func() {
		order := uint64(0)

		// Whether upstream is exhausted, mapper panicked, or downstream
		// closed nextReq early: finish this stage, stop upstream, and
		// absorb further requests until downstream closes nextReq.
		defer func() {
			close(nextData)
			close(gs.nextReq)
			for range nextReq {
			}
		}()
		defer fail.recoverPanic()

		// Each request is answered with every element that the mapper
		// emits for one element of upstream. Elements for which it emits
		// nothing are skipped. Upstream is asked for one element at a time:
		// the number of elements requested says nothing about the number
		// of upstream elements needed, and evaluating more of them could
		// block or panic on elements that nobody needs (Limit).
		for range nextReq {
			for {
				// The mapper may emit nothing for a long time, so check
				// before each element, not only for each request.
				if fail.shouldStop() {
					return
				}
				gs.nextReq <- 1
				c, ok := <-gs.nextData
				if !ok {
					return
				}
				var emitted []orderedData[R]
				for _, od := range c {
					mapper(od.data, func(r R) {
						emitted = append(emitted, orderedData[R]{order: order, data: r})
						order++
					})
				}
				if len(emitted) > 0 {
					nextData <- emitted
					break
				}
			}
		}
	}()

	return &genericStream[R]{
		parallelCount: 1,
		gapless:       true, // orders are assigned as 0, 1, 2, ...
		nextReq:       nextReq,
		nextData:      nextData,
		fail:          fail,
	}
}

// flatMapImpl applies mapper to each element of impl and flattens the resulting
// streams into a single streamImpl[R]. It is used by the Stream[T].FlatMap
// generic method and by the package-level FlatMap function.
func flatMapImpl[T, R any](
	impl streamImpl[T],
	mapper function.Function[T, Stream[R]],
) streamImpl[R] {
	if ss, ok := impl.(*seqStream[T]); ok {
		upstream := ss.seq
		return &seqStream[R]{
			seq: func(yield func(R) bool) {
				upstream(func(v T) bool {
					rStream := mapper(v)
					stopped := false
					if rss, ok := rStream.impl.(*seqStream[R]); ok {
						rss.seq(func(r R) bool {
							if !yield(r) {
								stopped = true
								return false
							}
							return true
						})
					} else {
						// Read a parallel inner stream one element at a
						// time, as Java does: it may be infinite.
						rStream.impl.(*genericStream[R]).forEachOrdered(func(r R) bool {
							if !yield(r) {
								stopped = true
								return false
							}
							return true
						})
					}
					return !stopped
				})
			},
		}
	}

	gs := impl.(*genericStream[T])
	gs.markConsumed()

	nextReq := make(chan int)
	nextData := make(chan []orderedData[R])

	var rgs *genericStream[R]
	fail := gs.failure()

	go func() {
		// pending holds the elements of upstream not mapped yet: upstream
		// may send more than requested.
		var pending []orderedData[T]

		// The elements of each inner stream are placed after those of the
		// previous ones: their orders are shifted past the largest order
		// seen so far. A parallel inner stream sends its chunks in any
		// order.
		offset := uint64(0)
		maxOrder := uint64(0)
		seen := false

		// Whether upstream is exhausted, a panic was recorded, or
		// downstream closed nextReq early: stop the current inner stream,
		// finish this stage, stop upstream, and absorb further requests
		// until downstream closes nextReq.
		defer func() {
			if rgs != nil {
				close(rgs.nextReq)
			}
			close(nextData)
			close(gs.nextReq)
			for range nextReq {
			}
		}()
		defer fail.recoverPanic()

		for n := range nextReq {
			for {
				if fail.shouldStop() {
					return
				}
				if rgs == nil {
					if len(pending) == 0 {
						// One element at a time, as in mapMultiImpl.
						gs.nextReq <- 1
						c, ok := <-gs.nextData
						if !ok {
							return
						}
						pending = c
					}
					od := pending[0]
					pending = pending[1:]

					r := mapper(od.data)
					inner := asGenericStream(r.impl)
					if _, isGen := r.impl.(*genericStream[R]); isGen {
						// The mapper may return a parallel stream that
						// has already been consumed (or returned
						// before); this panics with consumedMessage.
						inner.markConsumed()
					}
					inner.failure().parent.Store(fail)
					rgs = inner
				}

				rgs.nextReq <- n
				c, ok := <-rgs.nextData
				if !ok {
					inner := rgs
					close(rgs.nextReq)
					rgs = nil
					// A panic in the inner pipeline ends the inner
					// stream early; report it as a panic of this one.
					if fail.adopt(inner.fail) {
						return
					}
					if seen {
						offset += maxOrder + 1
						seen = false
					}
					continue
				}
				for i := range c {
					if !seen || c[i].order > maxOrder {
						maxOrder = c[i].order
						seen = true
					}
					c[i].order += offset
				}
				nextData <- c
				break
			}
		}
	}()

	// Always return non-parallel stream
	return &genericStream[R]{
		parallelCount: 1,
		nextReq:       nextReq,
		nextData:      nextData,
		fail:          fail,
	}
}

// Of returns a sequential ordered stream whose elements are the specified
// values.
func Of[T any](data ...T) Stream[T] {
	return Stream[T]{impl: newSeqStream(data...)}
}

// Distinct returns a stream consisting of the distinct elements
// (according to ==) of this stream.
func Distinct[T comparable](stream Stream[T]) Stream[T] {
	if ss, ok := stream.impl.(*seqStream[T]); ok {
		upstream := ss.seq
		return stream.with(&seqStream[T]{
			seq: func(yield func(T) bool) {
				seen := make(map[T]struct{})
				upstream(func(v T) bool {
					if _, exists := seen[v]; exists {
						return true
					}
					seen[v] = struct{}{}
					return yield(v)
				})
			},
		})
	}

	s := stream.impl.(*genericStream[T])
	s.markConsumed()

	gs := &genericStream[T]{
		parallelCount: 1,
		closeCount:    1,
		prevReq:       s.nextReq,
		nextReq:       make(chan int),
		nextData:      make(chan []orderedData[T]),
		fail:          s.failure(),
	}

	// Hashing an interface value whose dynamic type is not comparable
	// panics; transform recovers it.
	seen := make(map[T]bool)
	go transform(gs, s.nextData, func(c []orderedData[T]) []orderedData[T] {
		kept := c[:0]
		for _, od := range c {
			if !seen[od.data] {
				seen[od.data] = true
				kept = append(kept, od)
			}
		}
		return kept
	})

	return stream.with(gs)
}

// Sorted returns a stream consisting of the elements of stream, sorted
// according to natural order.
func Sorted[T cmp.Ordered](stream Stream[T]) Stream[T] {
	if ss, ok := stream.impl.(*seqStream[T]); ok {
		upstream := ss.seq
		return stream.with(&seqStream[T]{
			seq: func(yield func(T) bool) {
				var data []T
				upstream(func(v T) bool {
					data = append(data, v)
					return true
				})
				slices.Sort(data)
				for _, v := range data {
					if !yield(v) {
						return
					}
				}
			},
		})
	}

	s := stream.impl.(*genericStream[T])
	s.markConsumed()

	prevReq := s.nextReq
	prevData := s.nextData

	var dataSlice []T
	for {
		prevReq <- maxChunkSize
		c, ok := <-prevData
		if !ok {
			break
		}
		for _, od := range c {
			dataSlice = append(dataSlice, od.data)
		}
	}
	close(prevReq)
	s.failure().rethrow()

	slices.SortFunc(dataSlice, cmp.Compare[T])
	return stream.with(newSeqStream(dataSlice...))
}

// reduceWithImpl performs a reduction on impl into a value of type U, using
// the provided identity, accumulator and combiner. It is used by the
// Stream[T].ReduceWith generic method and by the package-level Reduce function.
func reduceWithImpl[T, U any](
	impl streamImpl[T],
	identity U,
	accumulator function.BiFunction[U, T, U],
	combiner function.BinaryOperator[U],
) U {
	if ss, ok := impl.(*seqStream[T]); ok {
		result := identity
		ss.seq(func(v T) bool {
			result = accumulator(result, v)
			return true
		})
		return result
	}

	s := impl.(*genericStream[T])
	partials := foldChunks(s.orderedElements(), s.parallelCount, func(chunk []orderedData[T]) U {
		result := identity
		for _, od := range chunk {
			result = accumulator(result, od.data)
		}
		return result
	})
	if len(partials) == 0 {
		return identity
	}
	result := partials[0]
	for _, partial := range partials[1:] {
		result = combiner(result, partial)
	}
	return result
}

// collectImpl performs mutable reduction on impl into a value of type R.
// It is used by the Stream[T].Collect generic method and by the
// package-level Collect function.
func collectImpl[T, R any](
	impl streamImpl[T],
	supplier function.Supplier[R],
	accumulator function.BiConsumer[R, T],
	combiner function.BiConsumer[R, R],
) R {
	if ss, ok := impl.(*seqStream[T]); ok {
		result := supplier()
		ss.seq(func(v T) bool {
			accumulator(result, v)
			return true
		})
		return result
	}

	s := impl.(*genericStream[T])
	containers := foldChunks(s.orderedElements(), s.parallelCount, func(chunk []orderedData[T]) R {
		container := supplier()
		for _, od := range chunk {
			accumulator(container, od.data)
		}
		return container
	})
	if len(containers) == 0 {
		return supplier()
	}
	for _, container := range containers[1:] {
		combiner(containers[0], container)
	}
	return containers[0]
}

// CollectByCollector performs mutable reduction operation on the elements of
// stream using a Collector. A Collector encapsulates the functions used as
// arguments to Stream[T].Collect(Supplier, BiConsumer, BiConsumer), allowing
// for reuse of collection strategies and composition of collect operations
// such as multiple-level grouping or partitioning.
func CollectByCollector[T, R, A any](
	stream Stream[T],
	collector *Collector[T, A, R],
) R {
	supplier := collector.Supplier()
	accumulator := collector.Accumulator()
	combiner := func(r, t A) {
		_ = collector.Combiner()(r, t)
	}

	a := stream.Collect(supplier, accumulator, combiner)
	return collector.Finisher()(a)
}

// Empty returns an empty sequential Stream.
func Empty[T any]() Stream[T] {
	return Stream[T]{impl: &seqStream[T]{
		seq: func(yield func(T) bool) {},
	}}
}

// Iterate returns an infinite sequential ordered Stream produced by iterative
// application of a function f to an initial element seed, producing a Stream
// consisting of seed, f(seed), f(f(seed)), etc.
func Iterate[T any](seed T, f function.UnaryOperator[T]) Stream[T] {
	return Stream[T]{impl: &seqStream[T]{
		seq: func(yield func(T) bool) {
			v := seed
			if !yield(v) {
				return
			}
			for {
				v = f(v)
				if !yield(v) {
					return
				}
			}
		},
	}}
}

// IterateN returns a sequential ordered Stream produced by iterative
// application of the given next function to an initial element,
// conditioned on satisfying the given code hasNext predicate.
// stream terminates as soon as the code hasNext predicate returns false.
func IterateN[T any](
	seed T,
	hasNext function.Predicate[T],
	next function.UnaryOperator[T]) Stream[T] {

	return Stream[T]{impl: &seqStream[T]{
		seq: func(yield func(T) bool) {
			v := seed
			for hasNext(v) {
				if !yield(v) {
					return
				}
				v = next(v)
			}
		},
	}}
}

// Generate returns an infinite sequential unordered stream where each element
// is generated by the provided Supplier.  This is suitable for generating
// constant streams, streams of random elements, etc.
func Generate[T any](s function.Supplier[T]) Stream[T] {
	return Stream[T]{impl: &seqStream[T]{
		seq: func(yield func(T) bool) {
			for {
				if !yield(s()) {
					return
				}
			}
		},
	}}
}

// Concat a lazily concatenated stream whose elements are all the elements of
// the first stream followed by all the elements of the second stream.
func Concat[T any](a, b Stream[T]) Stream[T] {
	if ass, aOk := a.impl.(*seqStream[T]); aOk {
		if bss, bOk := b.impl.(*seqStream[T]); bOk {
			aSeq := ass.seq
			bSeq := bss.seq
			return Stream[T]{
				impl: &seqStream[T]{
					seq: func(yield func(T) bool) {
						stopped := false
						aSeq(func(v T) bool {
							if !yield(v) {
								stopped = true
								return false
							}
							return true
						})
						if !stopped {
							bSeq(yield)
						}
					},
				},
				close: concatCloseState(a.close, b.close),
			}
		}
	}

	// Validate both inputs before starting a source goroutine or marking
	// anything consumed, so that a panic leaves nothing running.
	agen, aIsGen := a.impl.(*genericStream[T])
	bgen, bIsGen := b.impl.(*genericStream[T])
	if aIsGen && bIsGen && agen == bgen {
		panic(consumedMessage)
	}
	if aIsGen {
		agen.checkNotConsumed()
	}
	if bIsGen {
		bgen.checkNotConsumed()
	}

	ags := asGenericStream(a.impl)
	ags.markConsumed()

	// b is started only when a is exhausted, unless it is already a
	// running parallel pipeline.
	bss, _ := b.impl.(*seqStream[T])
	var bgs *genericStream[T]
	if bIsGen {
		bgs = bgen
		bgs.markConsumed()
	}

	// The concatenated stream is always not parallel.
	gs := &genericStream[T]{
		parallelCount: 1,
		closeCount:    1,
		nextReq:       make(chan int),
		nextData:      make(chan []orderedData[T]),
		fail:          newPipelineFailure(),
	}
	ags.failure().parent.Store(gs.fail)
	if bgs != nil {
		bgs.failure().parent.Store(gs.fail)
	}

	go func() {
		cur := ags
		switchedToB := false

		// Elements of b are placed after every element of a: their
		// orders are shifted past the largest order seen in a. In a
		// parallel a, the last element to arrive need not carry the
		// largest order.
		offset := uint64(0)
		maxOrder := uint64(0)
		seenA := false

		defer func() {
			close(gs.nextData)
			// Stop the input being read, and b if it was never read.
			close(cur.nextReq)
			if !switchedToB && bgs != nil {
				close(bgs.nextReq)
			}
			// Absorb requests until downstream closes gs.nextReq.
			for range gs.nextReq {
			}
		}()

		for n := range gs.nextReq {
			for {
				if gs.fail.shouldStop() {
					return
				}
				cur.nextReq <- n
				c, ok := <-cur.nextData
				if ok {
					for i := range c {
						if !switchedToB && (!seenA || c[i].order > maxOrder) {
							maxOrder = c[i].order
							seenA = true
						}
						c[i].order += offset
					}
					gs.nextData <- c
					break
				}
				// An input that panicked ends early; report its panic
				// instead of continuing with b.
				if gs.fail.adopt(cur.fail) || switchedToB {
					return
				}

				// a is exhausted: stop it and continue with b.
				close(ags.nextReq)
				if bgs == nil {
					bgs = bss.toGenericStream()
					bgs.failure().parent.Store(gs.fail)
				}
				cur = bgs
				switchedToB = true
				if seenA {
					offset = maxOrder + 1
				}
			}
		}
	}()

	return Stream[T]{impl: gs, close: concatCloseState(a.close, b.close)}
}

// Sum returns the sum of the elements of stream, or zero if it is empty.
func Sum[T Number](stream Stream[T]) T {
	if ss, ok := stream.impl.(*seqStream[T]); ok {
		var sum T
		ss.seq(func(v T) bool {
			sum += v
			return true
		})
		return sum
	}

	gs := stream.impl.(*genericStream[T])
	gs.startTerminal()
	defer gs.failure().rethrow()

	if !gs.parallel {
		var sum T
		gs.terminalOp(func(t T) {
			sum += t
		})
		return sum
	}

	sums := make(chan T)
	parallelCount := gs.parallelCount
	for range parallelCount {
		go func() {
			var sum T
			gs.terminalOp(func(t T) {
				sum += t
			})
			sums <- sum
		}()
	}

	var sum T
	for range parallelCount {
		sum += <-sums
	}
	return sum
}

// Range returns a sequential ordered Stream from startInclusive to
// endExclusive (exclusive) by an incremental step of 1. The stream is
// empty if endExclusive is not greater than startInclusive.
func Range[T Integer](startInclusive, endExclusive T) Stream[T] {
	return Stream[T]{impl: &seqStream[T]{
		seq: func(yield func(T) bool) {
			for v := startInclusive; v < endExclusive; v++ {
				if !yield(v) {
					return
				}
			}
		},
	}}
}

// RangeClosed returns a sequential ordered Stream from startInclusive to
// endInclusive (inclusive) by an incremental step of 1. The stream is
// empty if endInclusive is less than startInclusive. It stops at
// endInclusive even if that is the largest value of T.
func RangeClosed[T Integer](startInclusive, endInclusive T) Stream[T] {
	return Stream[T]{impl: &seqStream[T]{
		seq: func(yield func(T) bool) {
			if endInclusive < startInclusive {
				return
			}
			for v := startInclusive; ; v++ {
				if !yield(v) || v == endInclusive {
					return
				}
			}
		},
	}}
}

// Max returns the maximum element of stream, using the built-in max: for
// floating-point types, the result is NaN if any element is NaN.
func Max[T cmp.Ordered](stream Stream[T]) *Optional[T] {
	// The built-in max gives the same result in any order, so a parallel
	// stream need not hold the elements to combine them in encounter order.
	if gs, ok := stream.impl.(*genericStream[T]); ok {
		return gs.reduceUnordered(func(a, b T) T { return max(a, b) })
	}
	return stream.ReduceToOptional(func(a, b T) T { return max(a, b) })
}

// Min returns the minimum element of stream, using the built-in min: for
// floating-point types, the result is NaN if any element is NaN.
func Min[T cmp.Ordered](stream Stream[T]) *Optional[T] {
	// The built-in min gives the same result in any order, so a parallel
	// stream need not hold the elements to combine them in encounter order.
	if gs, ok := stream.impl.(*genericStream[T]); ok {
		return gs.reduceUnordered(func(a, b T) T { return min(a, b) })
	}
	return stream.ReduceToOptional(func(a, b T) T { return min(a, b) })
}

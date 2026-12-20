// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"cmp"
	"slices"
	"time"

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
		sized: sliceSource(data),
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
		go transform(newGS, gs, func(c []orderedData[T]) []orderedData[R] {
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

		// n is the size of the pending request. This goroutine always
		// holds one, until downstream closes nextReq.
		n, ok := <-nextReq
		if !ok {
			return
		}

		// want is the number of elements that the next chunk collects:
		// at most n, and fewer when collecting them has been slow (a slow
		// mapper), as in newSource. start is when collecting the next
		// chunk began.
		var size chunkSizer
		want := min(n, size.next())
		start := time.Now()

		// out collects the elements of the next chunk, from as many
		// elements of upstream as it takes.
		var out []orderedData[R]
		order := uint64(0)

		// inputs and outputs count the elements of upstream mapped so far
		// and the elements the mapper emitted for them. Upstream is asked
		// for as many elements as should fill the room left in out at the
		// rate seen so far (upstreamRequest), as in flatMapImpl.
		inputs, outputs := 0, 0

		// emit collects every element the mapper emits for one element of
		// upstream; they are sent once the mapper returns. The mapper
		// cannot be interrupted, so suspending it in emit would leave it
		// running after downstream has finished: its callbacks and panics
		// would come after the terminal op returned. Like Java, an
		// element's emissions are therefore buffered whole.
		emit := func(r R) {
			out = append(out, orderedData[R]{order: order, data: r})
			order++
			outputs++
		}

		// pending holds the elements of upstream not mapped yet: upstream
		// may send more than requested.
		var pending []orderedData[T]
		for {
			// The mapper may emit nothing for a long time, so check
			// before each element, not only for each request.
			if fail.shouldStop() {
				return
			}
			if len(pending) == 0 {
				c, ok := gs.take(upstreamRequest(want-len(out), inputs, outputs))
				if !ok {
					if len(out) > 0 {
						nextData <- out // answers the pending request
					}
					return
				}
				pending = c
			}
			od := pending[0]
			pending = pending[1:]
			inputs++
			mapper(od.data, emit)
			if len(out) >= want {
				size.observe(len(out), time.Since(start))
				nextData <- out
				out = nil
				if n, ok = <-nextReq; !ok {
					return
				}
				want = min(n, size.next())
				start = time.Now()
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

// upstreamRequest returns the number of elements of upstream that
// mapMultiImpl and flatMapImpl ask for to fill room more elements, after
// inputs elements of upstream gave outputs elements: as many as should fill
// room at that rate, and one before anything has been emitted. Asking for
// one element at a time would cost a hand-off per element of upstream,
// which dominates when each element gives few; asking for more would
// evaluate elements of upstream that may not be needed (Limit). Elements are
// still evaluated ahead when later elements give more than earlier ones.
//
// The result never exceeds room, like Filter, which reads at most as many
// elements as were requested: when elements give fewer than one element
// each, the rate alone would ask for elements that may block or panic
// although no downstream stage needs them.
func upstreamRequest(room, inputs, outputs int) int {
	if outputs == 0 {
		return 1
	}
	return max(1, min(room, room*inputs/outputs))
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
	fail := gs.failure()

	go func() {
		// rgs is the parallel inner stream being read, if any.
		var rgs *genericStream[R]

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

		// n is the size of the pending request. This goroutine always
		// holds one, until downstream closes nextReq.
		n, ok := <-nextReq
		if !ok {
			return
		}

		// want is the number of elements that the next chunk collects:
		// at most n, and fewer when collecting them has been slow (a
		// slow inner stream), as in newSource. start is when collecting
		// the next chunk began.
		var size chunkSizer
		want := min(n, size.next())
		start := time.Now()

		// answer sends c downstream and waits for the next request. It
		// returns false if downstream has finished.
		answer := func(c []orderedData[R]) bool {
			nextData <- c
			n, ok = <-nextReq
			want = min(n, size.next())
			start = time.Now()
			return ok
		}

		// out collects the elements of the next chunk, from as many inner
		// streams as it takes. order is the order of the next element.
		var out []orderedData[R]
		order := uint64(0)

		// inputs and outputs count the elements of upstream mapped so far
		// and the elements their inner streams had. Upstream is asked for
		// as many elements as should fill the room left in out at the
		// rate seen so far (upstreamRequest).
		inputs, outputs := 0, 0

		// emit adds r to out and answers the request once out holds want
		// elements. Called from the iteration of a
		// sequential inner stream, it suspends that iteration until the
		// next request: no element is evaluated before it is requested.
		// It returns false when the stage must end.
		emit := func(r R) bool {
			out = append(out, orderedData[R]{order: order, data: r})
			order++
			outputs++
			if len(out) >= want {
				size.observe(len(out), time.Since(start))
				c := out
				out = nil
				if !answer(c) {
					return false
				}
			}
			return !fail.shouldStop()
		}

		// pending holds the elements of upstream not mapped yet: upstream
		// may send more than requested.
		var pending []orderedData[T]
		for {
			if fail.shouldStop() {
				return
			}
			if len(pending) == 0 {
				c, ok := gs.take(upstreamRequest(want-len(out), inputs, outputs))
				if !ok {
					if len(out) > 0 {
						nextData <- out // answers the pending request
					}
					return
				}
				pending = c
			}
			od := pending[0]
			pending = pending[1:]
			inputs++

			r := mapper(od.data)

			// A sequential inner stream is iterated on this goroutine:
			// starting a source goroutine for each one would cost far
			// more than the elements of a small inner stream.
			if rss, isSeq := r.impl.(*seqStream[R]); isSeq {
				stopped := false
				rss.seq(func(v R) bool {
					if !emit(v) {
						stopped = true
						return false
					}
					return true
				})
				if stopped {
					return
				}
				continue
			}

			// A parallel inner stream sends its chunks in any order, so
			// each of them is sent on its own, after the elements
			// collected so far, with its orders shifted past them.
			inner := r.impl.(*genericStream[R])
			// The mapper may return a parallel stream that has already
			// been consumed (or returned before); this panics with
			// consumedMessage before rgs is set, so that the deferred
			// function does not close a channel this stage does not own.
			inner.markConsumed()
			inner.failure().parent.Store(fail)
			rgs = inner
			if len(out) > 0 {
				c := out
				out = nil
				if !answer(c) {
					return
				}
			}
			base := order
			maxOrder := uint64(0)
			seen := false
			for {
				if fail.shouldStop() {
					return
				}
				c, ok := rgs.take(n)
				if !ok {
					break
				}
				outputs += len(c)
				for i := range c {
					if !seen || c[i].order > maxOrder {
						maxOrder = c[i].order
						seen = true
					}
					c[i].order += base
				}
				if !answer(c) {
					return
				}
			}
			close(rgs.nextReq)
			rgs = nil
			// A panic in the inner pipeline ends the inner stream early;
			// report it as a panic of this one.
			if fail.adopt(inner.fail) {
				return
			}
			if seen {
				order = base + maxOrder + 1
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
// (according to ==) of this stream. Of duplicated elements, the element
// appearing first in the encounter order is preserved.
//
// After Parallel, as in Java for an ordered stream, it reads every element
// when it is called, so the stream must be finite. It then removes the
// duplicates on several goroutines and returns a parallel stream.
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
	if s.parallel {
		// As Java does for an ordered parallel stream, collect every
		// element in encounter order, then keep the first occurrence of
		// each value, in parallel. A stage that passed on elements as
		// they arrived would have to keep a single request in flight to
		// keep the first occurrence, which serialized the whole pipeline
		// before it. Like the parallel Sorted, it reads its input now,
		// and the result is a parallel stream.
		values := parallelDistinct(s.orderedValues(), s.parallelCount)
		return stream.with(newSeqStream(values...).parallelStream(s.parallelCount))
	}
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
	go transform(gs, s, func(c []orderedData[T]) []orderedData[T] {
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

	// Equal values of an ordered type are indistinguishable, except for
	// -0.0 and +0.0, so the faster unstable slices.Sort is used.
	gs := stream.impl.(*genericStream[T])
	return stream.with(gs.sorted(slices.Sort[[]T], cmp.Compare[T]))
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
	partials := foldChunks(s.orderedValues(), s.parallelCount, func(chunk []T) U {
		result := identity
		for _, v := range chunk {
			result = accumulator(result, v)
		}
		return result
	})
	if len(partials) == 0 {
		return identity
	}
	return combineTree(partials, combiner)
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
	containers := foldChunks(s.orderedValues(), s.parallelCount, func(chunk []T) R {
		container := supplier()
		for _, v := range chunk {
			accumulator(container, v)
		}
		return container
	})
	if len(containers) == 0 {
		return supplier()
	}
	// combiner merges its second argument into its first, so its cost
	// usually grows with the second one only. A left fold then moves each
	// element once, whereas a balanced tree (combineTree) would move half of
	// them again at every level.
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
				c, ok := cur.take(n)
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
	var n uint64
	if startInclusive < endExclusive {
		n = uint64(endExclusive) - uint64(startInclusive)
	}
	return Stream[T]{impl: &seqStream[T]{
		seq: func(yield func(T) bool) {
			for v := startInclusive; v < endExclusive; v++ {
				if !yield(v) {
					return
				}
			}
		},
		sized: rangeSource(startInclusive, n),
	}}
}

// RangeClosed returns a sequential ordered Stream from startInclusive to
// endInclusive (inclusive) by an incremental step of 1. The stream is
// empty if endInclusive is less than startInclusive. It stops at
// endInclusive even if that is the largest value of T.
func RangeClosed[T Integer](startInclusive, endInclusive T) Stream[T] {
	var sized sizedSource[T]
	if startInclusive <= endInclusive {
		// n is 0 when the range covers every uint64: it does not fit.
		if n := uint64(endInclusive) - uint64(startInclusive) + 1; n != 0 {
			sized = rangeSource(startInclusive, n)
		}
	} else {
		sized = rangeSource(startInclusive, 0)
	}
	return Stream[T]{impl: &seqStream[T]{
		sized: sized,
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

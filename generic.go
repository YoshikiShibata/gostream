// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"cmp"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YoshikiShibata/gostream/function"
)

type orderedData[T any] struct {
	order uint64
	data  T
}

// genericStream is the channel-based stream implementation used after
// Parallel(). Each stage runs parallelCount workers (see serve). A worker
// waits for a request from downstream (nextReq), requests a chunk of
// elements from upstream (prevReq), receives it and sends its result
// downstream (nextData). When the stage has no more elements, finish()
// closes nextData and prevReq, which tells the upstream stage to finish as
// well. A terminal operation closes nextReq via terminalClose() when done,
// which ends the workers of the last stage and, through them, the whole
// pipeline. A stage reads its upstream stage only through take, because a
// split source (see splitSource) and a fused stage (see fuse) have no
// worker and no channel: their readers build their chunks on their own
// goroutine.
//
// Elements travel in chunks ([]orderedData[T]): a hand-off between two
// goroutines costs hundreds of nanoseconds, far more than a cheap callback.
// A request carries the number of elements wanted, at least 1, and is
// answered by exactly one non-empty chunk, which may be smaller or larger,
// or by closing the data channel when there are no more elements. The
// elements of a chunk are in encounter order. A chunk belongs to its
// receiver, which may modify it.
//
// The orders of two chunks never interleave: every element of one chunk
// comes before every element of the other. The source assigns consecutive
// orders to each chunk, and the stages only drop elements from a chunk, cut
// it, or shift all of its orders past those of earlier chunks (Concat,
// FlatMap); MapMulti numbers its output afresh. orderedValues relies on it.
type genericStream[T any] struct {
	lock sync.Mutex

	// closed reports that finish() has closed nextData and prevReq.
	closed bool

	// inFlight is the number of requests that the workers of this stage
	// are serving. exhausted reports that this stage has no more elements:
	// a worker found upstream exhausted, the pipeline stopped, or the stage
	// is done (Limit). The stage finishes when it is exhausted and no
	// request is in flight.
	inFlight  int
	exhausted bool

	// consumed reports that an intermediate or terminal operation (or
	// Close) has been applied to this stage. A stage can be consumed
	// only once.
	consumed bool

	parallel      bool
	parallelCount int

	// gapless reports that the encounter orders produced by this stage
	// are exactly 0, 1, 2, ... with no gaps, i.e. no upstream stage has
	// dropped an element. FindFirst then knows that order 0 is the first
	// element without seeing the rest of the stream.
	gapless bool

	// closeCount is the number of workers of this stage that have not
	// exited yet. terminalCloseCount is the number of goroutines of
	// the terminal operation that have not finished yet; it is set by
	// startTerminal.
	closeCount         int
	terminalCloseCount int

	// terminalCount is the number of goroutines of the terminal operation,
	// set by startTerminal.
	terminalCount int

	prevReq chan int

	nextReq  chan int
	nextData chan []orderedData[T]

	// split is set on a source stage made from a sizedSource. Its readers
	// take ranges of elements from it directly (see take), so it has no
	// goroutine and no nextData.
	split *splitSource[T]

	// fused is set on a stage fused into its readers (see fuse): it has no
	// goroutine, and take calls fused on the reader's goroutine.
	fused func(n int) ([]orderedData[T], int, bool)

	// fail records the first panic raised by a user callback in any
	// goroutine of the pipeline, and tells producers to stop early. Stages
	// share it with the stages derived from them.
	fail *pipelineFailure
}

// pipelineFailure records the first panic raised in a goroutine of a
// parallel pipeline. A panic there cannot be recovered by the caller and
// would crash the program. Instead, the goroutine recovers it, and every
// stage then behaves as if upstream were exhausted: the pipeline drains
// and finishes through the normal close protocol. The terminal operation
// re-panics with the recorded value on the caller's goroutine.
//
// A short-circuiting terminal operation that knows its result ends the
// pipeline in the same way, with stop: otherwise it would wait for workers
// that are still searching for an element that may never come.
type pipelineFailure struct {
	once   sync.Once
	failed atomic.Bool
	value  any

	// stopped reports that the terminal operation needs no more elements.
	stopped atomic.Bool

	// parent belongs to the pipeline that reads this one as an input of
	// Concat or an inner stream of FlatMap. When it ends early, so does
	// this one.
	parent atomic.Pointer[pipelineFailure]
}

func newPipelineFailure() *pipelineFailure { return &pipelineFailure{} }

// record keeps the first panic value; later ones are dropped.
func (f *pipelineFailure) record(v any) {
	f.once.Do(func() {
		f.value = v
		f.failed.Store(true)
	})
}

// hasFailed reports whether a panic has been recorded. It is nil-safe for
// stages built without a pipelineFailure.
func (f *pipelineFailure) hasFailed() bool {
	return f != nil && f.failed.Load()
}

// stop tells every producer of the pipeline to finish.
func (f *pipelineFailure) stop() { f.stopped.Store(true) }

// shouldStop reports whether producers must act as if upstream were
// exhausted: a panic has been recorded, or the result is already known,
// here or in a pipeline that reads this one. It is nil-safe like hasFailed.
func (f *pipelineFailure) shouldStop() bool {
	for ; f != nil; f = f.parent.Load() {
		if f.failed.Load() || f.stopped.Load() {
			return true
		}
	}
	return false
}

// recoverPanic records a panic of the calling goroutine. It must be called
// directly by a deferred call.
func (f *pipelineFailure) recoverPanic() {
	if r := recover(); r != nil {
		f.record(r)
	}
}

// adopt records the panic of another pipeline (an input of Concat or an
// inner stream of FlatMap) as a panic of this one.
func (f *pipelineFailure) adopt(other *pipelineFailure) bool {
	if !other.hasFailed() {
		return false
	}
	f.record(other.value)
	return true
}

// rethrow re-panics with the recorded value, if any. Terminal operations
// call it on the caller's goroutine after the pipeline has finished.
func (f *pipelineFailure) rethrow() {
	if f.hasFailed() {
		panic(f.value)
	}
}

var (
	goMaxProcs = runtime.GOMAXPROCS(-1)
)

const (
	// maxChunkSize bounds the number of elements requested at once. It
	// also bounds how many elements a short-circuiting operation may
	// evaluate beyond the ones it needs, per worker.
	maxChunkSize = 1024

	// chunkWork is the time that a worker aims to spend running user
	// callbacks on one chunk. It is much longer than a hand-off, so that
	// hand-offs cost little, and short enough that a small stream of
	// expensive elements is still spread over all workers.
	chunkWork = 20 * time.Microsecond
)

// chunkSizer chooses the size of the chunks that a worker requests, from the
// time its callbacks took on earlier chunks. It starts at one element, so
// that the first request evaluates no more than a sequential stream would,
// and at most doubles per chunk.
type chunkSizer struct {
	n int
}

func (cs *chunkSizer) next() int {
	return max(cs.n, 1)
}

// observe records that the callbacks took elapsed on a chunk of n elements.
func (cs *chunkSizer) observe(n int, elapsed time.Duration) {
	limit := min(2*cs.next(), maxChunkSize)
	if elapsed <= 0 {
		cs.n = limit
		return
	}
	want := int64(n) * int64(chunkWork) / int64(elapsed)
	cs.n = int(max(1, min(want, int64(limit))))
}

func newGenericStream[T any](gs *genericStream[T]) *genericStream[T] {
	return newStage[T](gs)
}

// newStage returns a stage with elements of type R that reads gs.
func newStage[R, T any](gs *genericStream[T]) *genericStream[R] {
	return &genericStream[R]{
		parallel:      gs.parallel,
		parallelCount: gs.parallelCount,
		gapless:       gs.gapless,

		closeCount: gs.parallelCount,

		prevReq: gs.nextReq,

		nextReq:  make(chan int, gs.parallelCount),
		nextData: make(chan []orderedData[R], gs.parallelCount*2),

		fail: gs.failure(),
	}
}

// failure returns the pipelineFailure of gs, creating one for a stage
// built without it.
func (gs *genericStream[T]) failure() *pipelineFailure {
	gs.lock.Lock()
	defer gs.lock.Unlock()
	if gs.fail == nil {
		gs.fail = newPipelineFailure()
	}
	return gs.fail
}

const consumedMessage = "stream has already been operated upon or closed"

// markConsumed marks this stage as consumed by an operation. It panics if
// the stage has already been consumed, instead of letting the second
// operation fail later with a send on a closed channel.
func (gs *genericStream[T]) markConsumed() {
	gs.lock.Lock()
	defer gs.lock.Unlock()

	if gs.consumed {
		panic(consumedMessage)
	}
	gs.consumed = true
}

// checkNotConsumed panics if this stage has already been consumed. It is
// used by operations that may return the receiver itself.
func (gs *genericStream[T]) checkNotConsumed() {
	gs.lock.Lock()
	defer gs.lock.Unlock()

	if gs.consumed {
		panic(consumedMessage)
	}
}

// startTerminal marks this stage as consumed by a terminal operation that
// runs parallelCount goroutines, each of which calls terminalClose once
// when it is done.
func (gs *genericStream[T]) startTerminal() {
	gs.startTerminalN(gs.parallelCount)
}

// startTerminalN is startTerminal for an operation that runs n goroutines.
func (gs *genericStream[T]) startTerminalN(n int) {
	gs.lock.Lock()
	defer gs.lock.Unlock()

	if gs.consumed {
		panic(consumedMessage)
	}
	gs.consumed = true
	gs.terminalCloseCount = n
	gs.terminalCount = n
}

// serve runs one worker of the stage. For each request from downstream, it
// calls handle with the number of elements wanted. handle answers the request
// by sending one chunk downstream, or by sending nothing; it returns false
// when the stage has no more elements: upstream is exhausted, the pipeline
// must stop, or the stage is done (Limit, TakeWhile). It may send nothing
// only when it returns false. A panic in handle is recorded and treated as
// if it had returned false.
//
// Workers wait for requests with a plain receive on nextReq: a select on an
// additional channel makes every hand-off much slower. Instead of waking idle
// workers when the stage has no more elements, the worker that brings the
// in-flight count to zero closes nextData, which answers every pending
// request (including those of a single requester such as Limit) with "no
// more elements". Idle workers keep absorbing requests until downstream
// closes nextReq, and then exit. The last worker to exit finishes the stage if
// it has not finished yet: downstream may finish early, and then upstream
// must stop too.
func (gs *genericStream[T]) serve(handle func(n int) bool) {
	defer gs.exitWorker()

	for n := range gs.nextReq {
		if !gs.beginRequest() {
			continue // nextData is, or will soon be, closed
		}
		gs.endRequest(gs.handle(handle, n))
	}
}

// handle calls h, recording a panic. more is false after a panic.
func (gs *genericStream[T]) handle(h func(n int) bool, n int) (more bool) {
	defer gs.failure().recoverPanic()
	return h(n)
}

func (gs *genericStream[T]) beginRequest() bool {
	gs.lock.Lock()
	defer gs.lock.Unlock()

	if gs.exhausted {
		return false
	}
	gs.inFlight++
	return true
}

func (gs *genericStream[T]) endRequest(more bool) {
	gs.lock.Lock()
	defer gs.lock.Unlock()

	gs.inFlight--
	if !more {
		gs.exhausted = true
	}
	if gs.exhausted && gs.inFlight == 0 {
		gs.finish()
	}
}

func (gs *genericStream[T]) exitWorker() {
	gs.lock.Lock()
	defer gs.lock.Unlock()

	gs.closeCount--
	if gs.closeCount == 0 {
		gs.finish()
	}
}

// finish closes nextData and stops upstream. It must be called with lock
// held, when no request is in flight: only a request in flight sends on
// nextData or prevReq.
func (gs *genericStream[T]) finish() {
	if gs.closed {
		return
	}
	gs.closed = true
	close(gs.nextData)
	close(gs.prevReq)
}

func (gs *genericStream[T]) terminalClose() {
	gs.lock.Lock()
	defer gs.lock.Unlock()

	if gs.terminalCloseCount == 0 {
		return
	}

	gs.terminalCloseCount--
	if gs.terminalCloseCount > 0 {
		return
	}

	close(gs.nextReq)
}

// pull requests a chunk of about n elements from upstream and waits for it.
// It returns false when upstream is exhausted or the pipeline must stop early
// (see shouldStop). See take for claimed.
func pull[T, R any](gs *genericStream[R], upstream *genericStream[T], n int) (c []orderedData[T], claimed int, ok bool) {
	if gs.fail.shouldStop() {
		return nil, 0, false
	}
	return upstream.take(n)
}

// take requests a chunk of about n elements from this stage and waits for
// it, on the reader's goroutine. It returns false when the stage has no more
// elements.
//
// A local stage (see isLocal) builds the chunk on the reader's goroutine
// instead: a split source from the next range of indexes, a fused stage by
// taking chunks from its own upstream and applying its callback. Then
// claimed is the number of elements taken from the split source for the
// chunk, so that the reader can size its requests from the time spent on
// them (see chunkTimer); it is 0 for a stage that is not local. A split
// source checks shouldStop itself, since nothing else stops it.
func (gs *genericStream[T]) take(n int) (c []orderedData[T], claimed int, ok bool) {
	switch {
	case gs.split != nil:
		if gs.fail.shouldStop() {
			return nil, 0, false
		}
		c, ok := gs.split.take(n)
		return c, len(c), ok
	case gs.fused != nil:
		return gs.fused(n)
	}
	gs.nextReq <- n
	c, ok = <-gs.nextData
	return c, 0, ok
}

// isLocal reports whether gs runs on the goroutines of its readers: it is a
// split source, or a stage fused into them. Every stage above it is local
// too, so the pipeline up to gs has no goroutine.
func (gs *genericStream[T]) isLocal() bool {
	return gs.split != nil || gs.fused != nil
}

// takeRecovering is take for a reader that runs no user callback of its
// own and so does not recover panics (Concat): the callbacks of a fused
// stage run on the reader's goroutine. A panic in take, which can only come
// from them, is recorded in the pipeline of gs and ends gs, as if it had
// been raised on a goroutine of gs.
func (gs *genericStream[T]) takeRecovering(n int) (c []orderedData[T], ok bool) {
	defer func() {
		if r := recover(); r != nil {
			gs.failure().record(r)
			c, ok = nil, false
		}
	}()
	c, _, ok = gs.take(n)
	return c, ok
}

// transformStage returns a stage that applies f to the chunks of gs,
// dropping the chunks that f empties; gapless says whether f never drops an
// element. If gs is local, the stage is fused (see fuse). Otherwise it
// runs parallelCount workers (transform).
func transformStage[T, R any](
	gs *genericStream[T],
	gapless bool,
	f func(c []orderedData[T]) []orderedData[R],
) *genericStream[R] {
	if gs.isLocal() {
		return fuse(gs, gapless, f)
	}
	newGS := newStage[R](gs)
	newGS.gapless = gs.gapless && gapless
	for range gs.parallelCount {
		go transform(newGS, gs, f)
	}
	return newGS
}

// fuse returns a stage, with no goroutine and no channel, whose readers
// apply f themselves to the chunks they take from gs, which must be local.
// This is how Java runs a parallel pipeline: each thread takes a part of the
// source and runs every stateless operation on it, rather than handing each
// element from a thread per operation to the next. A hand-off between
// goroutines costs far more than a cheap callback, and a stage of workers
// costs their start and their close protocol, which dominate a short stream.
//
// Every reader recovers panics (serve, terminalChunkLoop, the custom stages,
// or takeRecovering), so a panic in f reaches the caller as one raised on a
// worker. The readers already run concurrently, as the workers of a stage
// would. nextReq is never read, like that of a split source: closing it
// only has to be harmless.
func fuse[T, R any](
	gs *genericStream[T],
	gapless bool,
	f func(c []orderedData[T]) []orderedData[R],
) *genericStream[R] {
	return &genericStream[R]{
		parallel:      gs.parallel,
		parallelCount: gs.parallelCount,
		gapless:       gs.gapless && gapless,
		nextReq:       make(chan int),
		fused: func(n int) ([]orderedData[R], int, bool) {
			claimed := 0
			for {
				c, k, ok := gs.take(n)
				claimed += k
				if !ok {
					return nil, claimed, false
				}
				if out := f(c); len(out) > 0 {
					return out, claimed, true
				}
			}
		},
		fail: gs.failure(),
	}
}

// chunkTimer measures the time that a reader spends on a chunk, for its
// chunkSizer: the time in its callbacks per element of the chunk, or, if
// upstream is local, the time in take and the callbacks per element taken
// from the split source (claimed), which includes the callbacks of the fused
// stages, run in take. It reads the clock only twice per chunk.
type chunkTimer struct {
	local bool
	start time.Time
}

// beforeTake is called before take, and afterTake after it, before the
// callbacks.
func (t *chunkTimer) beforeTake() {
	if t.local {
		t.start = time.Now()
	}
}

func (t *chunkTimer) afterTake() {
	if !t.local {
		t.start = time.Now()
	}
}

// observe records in size the time since the clock was read for a chunk of
// n elements, claimed of them from the split source.
func (t *chunkTimer) observe(size *chunkSizer, n, claimed int) {
	if t.local {
		n = claimed
	}
	size.observe(n, time.Since(t.start))
}

// transform runs one worker of stage gs, which reads the chunks of
// upstream. For each request, it pulls chunks and applies f to them until f
// returns a non-empty chunk, which it sends downstream. Each pull asks for no
// more elements than downstream did, and for fewer if f is expensive.
func transform[T, R any](
	gs *genericStream[R],
	upstream *genericStream[T],
	f func(c []orderedData[T]) []orderedData[R],
) {
	var size chunkSizer
	timer := chunkTimer{local: upstream.isLocal()}
	gs.serve(func(n int) bool {
		for {
			timer.beforeTake()
			c, claimed, ok := pull(gs, upstream, min(n, size.next()))
			if !ok {
				return false
			}
			timer.afterTake()
			out := f(c)
			timer.observe(&size, len(c), claimed)
			if len(out) > 0 {
				gs.nextData <- out
				return true
			}
		}
	})
}

func (gs *genericStream[T]) terminalOp(op function.Consumer[T]) {
	gs.terminalLoop(maxChunkSize, func(od orderedData[T]) bool {
		op(od.data)
		return true
	})
}

func (gs *genericStream[T]) terminalOpOrderedData(
	op function.Consumer[orderedData[T]]) {
	gs.terminalLoop(maxChunkSize, func(od orderedData[T]) bool {
		op(od)
		return true
	})
}

// terminalOpMatchOrdered is terminalOpMatch for an operation that needs
// the encounter order of each element. match returns false once the result
// is known, which stops the whole pipeline.
//
// A short-circuiting operation that runs a single goroutine requests one
// element at a time: it has the only request in flight, so the pipeline
// evaluates no element that it does not need. A source may block on the
// next element (Generate reading a channel) or panic on it. With more
// goroutines, the requests in flight already evaluate elements ahead, and
// chunks only evaluate more of them.
func (gs *genericStream[T]) terminalOpMatchOrdered(match func(od orderedData[T]) bool) {
	maxSize := maxChunkSize
	if gs.terminalCount == 1 {
		maxSize = 1
	}
	gs.terminalLoop(maxSize, match)
}

// terminalLoop requests chunks of at most maxSize elements and calls match
// for each element until it returns false, which stops the whole pipeline.
func (gs *genericStream[T]) terminalLoop(maxSize int, match func(od orderedData[T]) bool) {
	gs.terminalChunkLoop(maxSize, func(c []orderedData[T]) bool {
		for _, od := range c {
			if !match(od) {
				return false
			}
		}
		return true
	})
}

// terminalChunkLoop requests chunks of at most maxSize elements and calls f
// for each chunk until it returns false, which stops the whole pipeline. f
// owns the chunk and may keep it.
func (gs *genericStream[T]) terminalChunkLoop(maxSize int, f func(c []orderedData[T]) bool) {
	defer gs.terminalClose()
	defer gs.failure().recoverPanic()

	var size chunkSizer
	timer := chunkTimer{local: gs.isLocal()}
	for {
		timer.beforeTake()
		c, claimed, ok := gs.take(min(maxSize, size.next()))
		if !ok {
			return
		}
		timer.afterTake()
		more := f(c)
		timer.observe(&size, len(c), claimed)
		if !more {
			gs.failure().stop()
			return
		}
	}
}

// terminalOpMatch calls match for each element until it returns false, which
// means that the result is known and stops the whole pipeline.
func (gs *genericStream[T]) terminalOpMatch(match func(t T) bool) {
	gs.terminalOpMatchOrdered(func(od orderedData[T]) bool { return match(od.data) })
}

// forEachOrdered calls yield for each element in encounter order until it
// returns false, on the caller's goroutine. It keeps a single request of one
// element in flight, so every stage handles one element at a time and
// elements arrive in encounter order, even after a Filter. When yield returns false, the
// pipeline stops as after a short-circuit. A panic in the pipeline or in
// yield is re-raised once the pipeline has finished.
func (gs *genericStream[T]) forEachOrdered(yield func(T) bool) {
	gs.startTerminalN(1)
	gs.terminalOpMatchOrdered(func(od orderedData[T]) bool { return yield(od.data) })
	gs.failure().rethrow()
}

// searchCount returns the number of goroutines for FindFirst and FindAny. If
// no stage drops elements, the first element requested is the result. More
// requests would only evaluate elements that nobody needs, or wait for them.
func (gs *genericStream[T]) searchCount() int {
	if gs.gapless {
		return 1
	}
	return gs.parallelCount
}

func (gs *genericStream[T]) Parallel() streamImpl[T] {
	if gs.parallel {
		gs.checkNotConsumed()
		return gs
	}
	gs.markConsumed()

	newGS := newGenericStream(gs)
	newGS.parallel = true
	newGS.parallelCount = goMaxProcs
	newGS.closeCount = goMaxProcs
	newGS.nextReq = make(chan int, goMaxProcs)
	newGS.nextData = make(chan []orderedData[T], goMaxProcs*2)

	parallelCount := newGS.parallelCount
	for range parallelCount {
		go newGS.drain(gs)
	}

	return newGS
}

func (gs *genericStream[T]) Sequential() streamImpl[T] {
	if !gs.parallel {
		gs.checkNotConsumed()
		return gs
	}
	gs.markConsumed()

	newGS := newGenericStream(gs)
	newGS.parallel = false
	newGS.parallelCount = 1
	newGS.closeCount = 1
	newGS.nextReq = make(chan int, 1)
	newGS.nextData = make(chan []orderedData[T], 2)

	go newGS.drain(gs)

	return newGS
}

func (gs *genericStream[T]) IsParallel() bool {
	return gs.parallel
}

// drain passes chunks through unchanged, asking upstream for as many
// elements as downstream asked for.
func (gs *genericStream[T]) drain(upstream *genericStream[T]) {
	gs.serve(func(n int) bool {
		c, _, ok := pull(gs, upstream, n)
		if ok {
			gs.nextData <- c
		}
		return ok
	})
}

func (gs *genericStream[T]) Filter(predicate function.Predicate[T]) streamImpl[T] {
	gs.markConsumed()

	return transformStage(gs, false, func(c []orderedData[T]) []orderedData[T] {
		kept := c[:0]
		for _, od := range c {
			if predicate(od.data) {
				kept = append(kept, od)
			}
		}
		return kept
	})
}

// Close cancels the pipeline if no operation has been applied to this
// stage yet: closing nextReq makes the workers of this stage finish, which
// in turn finishes every upstream stage and stops the source. If the stage
// has already been consumed, the downstream operation is responsible for
// finishing the pipeline and Close does nothing. Close is idempotent.
func (gs *genericStream[T]) Close() {
	gs.lock.Lock()
	defer gs.lock.Unlock()

	if gs.consumed {
		return
	}
	gs.consumed = true
	close(gs.nextReq)
}

func (gs *genericStream[T]) ForEach(action function.Consumer[T]) {
	gs.startTerminal()

	defer gs.failure().rethrow()

	if !gs.parallel {
		gs.terminalOp(action)
		return
	}

	var wg sync.WaitGroup

	parallelCount := gs.parallelCount
	for range parallelCount {
		wg.Go(func() {
			gs.terminalOp(action)
		})
	}
	wg.Wait()
}

func (gs *genericStream[T]) Sorted(cmp func(a, b T) int) streamImpl[T] {
	return gs.sorted(func(s []T) { sortStableFunc(s, cmp) }, cmp)
}

// sorted collects the elements in encounter order, sorts each of up to
// parallelCount ranges with sortRange and merges them with cmp, in parallel
// (parallelSort). Collecting in encounter order rather than arrival order
// is what keeps the sort stable after Parallel(). Like the sequential Sorted,
// it reads every element before it can pass on the first one, but it does so
// now rather than when the terminal operation starts. The result is a
// parallel stream if gs is one, as in Java.
func (gs *genericStream[T]) sorted(sortRange func(s []T), cmp func(a, b T) int) streamImpl[T] {
	values := gs.orderedValues()
	if !gs.parallel {
		sortRange(values)
		return newSeqStream(values...)
	}
	parallelSort(values, gs.parallelCount, sortRange, cmp)
	return newSeqStream(values...).parallelStream(gs.parallelCount)
}

func (gs *genericStream[T]) Peek(action function.Consumer[T]) streamImpl[T] {
	gs.markConsumed()

	return transformStage(gs, true, func(c []orderedData[T]) []orderedData[T] {
		for _, od := range c {
			action(od.data)
		}
		return c
	})
}

func (gs *genericStream[T]) Limit(maxSize int) streamImpl[T] {
	// Validate before markConsumed: Close does nothing on a consumed stage,
	// so a panic after it would leave the pipeline running forever.
	if maxSize < 0 {
		panic(fmt.Sprintf("maxSize must not be negative: %v", maxSize))
	}
	gs.markConsumed()

	newGS := newGenericStream(gs)
	newGS.gapless = false // may drop elements

	// we don't process elements in parallel to limit the
	// number of elements.
	newGS.parallelCount = 1
	newGS.closeCount = 1
	go newGS.limit(gs, maxSize)
	return newGS
}

// limit asks upstream for no more elements than are still needed, but
// upstream may send more: a chunk is cut to the remaining count.
func (gs *genericStream[T]) limit(upstream *genericStream[T], maxSize int) {
	remaining := maxSize
	gs.serve(func(n int) bool {
		if remaining == 0 {
			return false
		}
		c, _, ok := pull(gs, upstream, min(n, remaining))
		if !ok {
			return false
		}
		c = c[:min(len(c), remaining)]
		remaining -= len(c)
		gs.nextData <- c
		return remaining > 0
	})
}

func (gs *genericStream[T]) Skip(n int) streamImpl[T] {
	// Validate before markConsumed, as in Limit.
	if n < 0 {
		panic(fmt.Sprintf("n must not be negative: %v", n))
	}
	gs.markConsumed()

	newGS := newGenericStream(gs)
	newGS.gapless = false // may drop elements

	// we don't process elements in parallel to limit the
	// number of elements.
	newGS.parallelCount = 1
	newGS.closeCount = 1

	toSkip := n
	go transform(newGS, gs, func(c []orderedData[T]) []orderedData[T] {
		skipped := min(toSkip, len(c))
		toSkip -= skipped
		return c[skipped:]
	})
	return newGS
}

func (gs *genericStream[T]) TakeWhile(predicate function.Predicate[T]) streamImpl[T] {
	gs.markConsumed()

	newGS := newGenericStream(gs)
	newGS.gapless = false // may drop elements

	// TakeWhile must be evaluated sequentially so that termination
	// respects encounter order.
	newGS.parallelCount = 1
	newGS.closeCount = 1

	go newGS.takeWhile(gs, predicate)
	return newGS
}

// takeWhile requests one element at a time, as a sequential stream would
// evaluate them: as the only requester of upstream, it must not make upstream
// evaluate elements after the one that ends the stream (see
// terminalOpMatchOrdered). Upstream may still send a larger chunk (MapMulti,
// FlatMap): at the first element that does not match, it sends the elements
// before it, if any, and finishes.
func (gs *genericStream[T]) takeWhile(upstream *genericStream[T], predicate function.Predicate[T]) {
	gs.serve(func(int) bool {
		c, _, ok := pull(gs, upstream, 1)
		if !ok {
			return false
		}
		taken := len(c)
		for i, od := range c {
			if !predicate(od.data) {
				taken = i
				break
			}
		}
		if taken > 0 {
			gs.nextData <- c[:taken]
		}
		return taken == len(c)
	})
}

func (gs *genericStream[T]) DropWhile(predicate function.Predicate[T]) streamImpl[T] {
	gs.markConsumed()

	newGS := newGenericStream(gs)
	newGS.gapless = false // may drop elements

	// DropWhile must be evaluated sequentially so that the boundary
	// between dropped and retained elements respects encounter order.
	newGS.parallelCount = 1
	newGS.closeCount = 1

	dropping := true
	go transform(newGS, gs, func(c []orderedData[T]) []orderedData[T] {
		if !dropping {
			return c
		}
		for i, od := range c {
			if !predicate(od.data) {
				dropping = false
				return c[i:]
			}
		}
		return nil
	})
	return newGS
}

func (gs *genericStream[T]) ToSlice() []T {
	return gs.orderedValues()
}

// orderedValues runs the pipeline to the end and returns its elements in
// encounter order. Chunks of a parallel pipeline arrive in any order, so
// they are put back in encounter order. ToSlice and the reductions use it;
// with it the reductions need, as in Java, only an associative function,
// not a commutative one.
//
// Since the orders of two chunks never interleave (see genericStream), it
// sorts the chunks by their first order instead of sorting every element.
// If chunks do interleave after all, it sorts every element.
func (gs *genericStream[T]) orderedValues() []T {
	gs.startTerminal()

	parallelCount := gs.parallelCount
	results := make(chan [][]orderedData[T], parallelCount)
	for range parallelCount {
		go func() {
			var chunks [][]orderedData[T]
			gs.terminalChunkLoop(maxChunkSize, func(c []orderedData[T]) bool {
				chunks = append(chunks, c)
				return true
			})
			results <- chunks
		}()
	}

	partials := receiveAll(results, parallelCount)
	gs.failure().rethrow()

	chunks := slices.Concat(partials...)
	slices.SortFunc(chunks, func(a, b []orderedData[T]) int {
		return cmp.Compare(a[0].order, b[0].order)
	})
	for i := 1; i < len(chunks); i++ {
		if chunks[i][0].order <= chunks[i-1][len(chunks[i-1])-1].order {
			return sortedValues(slices.Concat(chunks...))
		}
	}

	total := 0
	for _, c := range chunks {
		total += len(c)
	}
	values := make([]T, 0, total)
	for _, c := range chunks {
		for _, od := range c {
			values = append(values, od.data)
		}
	}
	return values
}

// sortedValues returns the elements of ods sorted by encounter order.
func sortedValues[T any](ods []orderedData[T]) []T {
	slices.SortFunc(ods, func(a, b orderedData[T]) int {
		return cmp.Compare(a.order, b.order)
	})
	values := make([]T, len(ods))
	for i, od := range ods {
		values[i] = od.data
	}
	return values
}

func (gs *genericStream[T]) Reduce(
	identity T,
	accumulator function.BinaryOperator[T],
) T {
	partials := foldChunks(gs.orderedValues(), gs.parallelCount, func(chunk []T) T {
		return accumulator(identity, reduceTree(chunk, accumulator))
	})
	if len(partials) == 0 {
		return identity
	}
	return combineTree(partials, accumulator)
}

func (gs *genericStream[T]) ReduceToOptional(
	accumulator function.BinaryOperator[T],
) *Optional[T] {
	partials := foldChunks(gs.orderedValues(), gs.parallelCount, func(chunk []T) T {
		return reduceTree(chunk, accumulator)
	})
	if len(partials) == 0 {
		return OptionalEmpty[T]()
	}
	return OptionalOf(combineTree(partials, accumulator))
}

// reduceUnordered is ReduceToOptional for an accumulator that is also
// commutative. It combines the elements in any order, so it does not need to
// hold them in memory.
func (gs *genericStream[T]) reduceUnordered(
	accumulator function.BinaryOperator[T],
) *Optional[T] {
	gs.startTerminal()

	parallelCount := gs.parallelCount
	results := make(chan *Optional[T], parallelCount)
	for range parallelCount {
		go func() {
			foundAny := false
			var result T

			gs.terminalOp(func(t T) {
				if !foundAny {
					foundAny = true
					result = t
				} else {
					result = accumulator(result, t)
				}
			})

			if foundAny {
				results <- OptionalOf(result)
			} else {
				results <- OptionalEmpty[T]()
			}
		}()
	}

	partials := receiveAll(results, parallelCount)
	gs.failure().rethrow()

	foundAny := false
	var result T
	for _, oResult := range partials {
		if !oResult.IsPresent() {
			continue
		}
		if !foundAny {
			foundAny = true
			result = oResult.Get()
		} else {
			result = accumulator(result, oResult.Get())
		}
	}

	if foundAny {
		return OptionalOf(result)
	}
	return OptionalEmpty[T]()
}

// foldChunks splits values into at most n contiguous chunks, none of them
// empty, and calls fold on each chunk in its own goroutine. It returns the
// results in encounter order. A panic in fold is re-raised on the caller's
// goroutine after every goroutine has finished.
func foldChunks[E, A any](values []E, n int, fold func(chunk []E) A) []A {
	k := min(n, len(values))
	results := make([]A, k)
	fail := newPipelineFailure()
	var wg sync.WaitGroup
	for i := range k {
		chunk := values[i*len(values)/k : (i+1)*len(values)/k]
		wg.Go(func() {
			defer fail.recoverPanic()
			results[i] = fold(chunk)
		})
	}
	wg.Wait()
	fail.rethrow()
	return results
}

// reduceTreeLeaf is the length below which reduceTree folds from left to
// right: recursing down to single elements would only add calls.
const reduceTreeLeaf = 16

// reduceTree reduces values, which must not be empty, by splitting them in
// halves recursively, on the caller's goroutine. It calls accumulator as many
// times as a left fold does, but on operands of similar size, which matters
// when its cost grows with the size of its operands: a left fold combines an
// ever-growing result with each element in turn. Any bracketing gives the
// same result, because accumulator must be associative.
func reduceTree[T any](values []T, accumulator func(a, b T) T) T {
	if len(values) < reduceTreeLeaf {
		result := values[0]
		for _, v := range values[1:] {
			result = accumulator(result, v)
		}
		return result
	}
	mid := len(values) / 2
	return accumulator(reduceTree(values[:mid], accumulator), reduceTree(values[mid:], accumulator))
}

// combineTree combines partials, which are in encounter order, into one value
// by combining adjacent pairs level by level, the pairs of a level in parallel.
// Combining in a balanced tree rather than from left to right matters when the
// cost of combine grows with the size of its operands (big.Int
// multiplication, slice concatenation): a left fold combines an ever-growing
// result with each partial in turn on one goroutine. Any bracketing gives the
// same result, because combine must be associative. A panic in combine is
// re-raised on the caller's goroutine after the level's goroutines finish.
func combineTree[A any](partials []A, combine func(a, b A) A) A {
	for len(partials) > 2 {
		next := make([]A, (len(partials)+1)/2)
		fail := newPipelineFailure()
		var wg sync.WaitGroup
		for i := 0; i+1 < len(partials); i += 2 {
			wg.Go(func() {
				defer fail.recoverPanic()
				next[i/2] = combine(partials[i], partials[i+1])
			})
		}
		if len(partials)%2 == 1 {
			next[len(next)-1] = partials[len(partials)-1]
		}
		wg.Wait()
		fail.rethrow()
		partials = next
	}
	if len(partials) == 2 {
		return combine(partials[0], partials[1])
	}
	return partials[0]
}

func (gs *genericStream[T]) Min(cmp func(a, b T) int) *Optional[T] {
	// Of equal elements, keep the first in encounter order, as a
	// sequential stream does.
	return gs.best(func(a, b orderedData[T]) bool {
		c := cmp(a.data, b.data)
		return c < 0 || c == 0 && a.order < b.order
	})
}

func (gs *genericStream[T]) Max(cmp func(a, b T) int) *Optional[T] {
	return gs.best(func(a, b orderedData[T]) bool {
		c := cmp(a.data, b.data)
		return c > 0 || c == 0 && a.order < b.order
	})
}

// best returns the element that is better than every other one, if any.
func (gs *genericStream[T]) best(better func(a, b orderedData[T]) bool) *Optional[T] {
	gs.startTerminal()

	type partial struct {
		found bool
		best  orderedData[T]
	}
	parallelCount := gs.parallelCount
	results := make(chan partial, parallelCount)
	for range parallelCount {
		go func() {
			var p partial
			gs.terminalOpOrderedData(func(od orderedData[T]) {
				if !p.found || better(od, p.best) {
					p = partial{found: true, best: od}
				}
			})
			results <- p
		}()
	}

	partials := receiveAll(results, parallelCount)
	gs.failure().rethrow()

	var result partial
	for _, p := range partials {
		if p.found && (!result.found || better(p.best, result.best)) {
			result = p
		}
	}
	if result.found {
		return OptionalOf(result.best.data)
	}
	return OptionalEmpty[T]()
}

func (gs *genericStream[T]) Count() int {
	gs.startTerminal()

	results := make(chan int)

	parallelCount := gs.parallelCount
	for range parallelCount {
		go func() {
			count := 0
			gs.terminalOp(func(t T) { count++ })
			results <- count
		}()
	}

	count := 0
	for range parallelCount {
		count += <-results
	}
	gs.failure().rethrow()

	return count
}

func (gs *genericStream[T]) AnyMatch(predicate function.Predicate[T]) bool {
	gs.startTerminal()

	var matched atomic.Int64
	var wg sync.WaitGroup

	parallelCount := gs.parallelCount
	for range parallelCount {
		wg.Go(func() {

			gs.terminalOpMatch(func(t T) bool {
				if matched.Load() == 1 {
					return false
				}

				if !predicate(t) {
					return true // continue
				}

				matched.Store(1)
				return false
			})
		})
	}
	wg.Wait()
	gs.failure().rethrow()

	return matched.Load() == 1
}

func (gs *genericStream[T]) AllMatch(predicate function.Predicate[T]) bool {
	gs.startTerminal()

	var matched int64 = 1
	var wg sync.WaitGroup

	parallelCount := gs.parallelCount
	for range parallelCount {
		wg.Go(func() {

			gs.terminalOpMatch(func(t T) bool {
				if atomic.LoadInt64(&matched) == 0 {
					return false
				}
				if predicate(t) {
					return true // contine
				}
				atomic.StoreInt64(&matched, 0)
				return false
			})

		})
	}

	wg.Wait()
	gs.failure().rethrow()

	return atomic.LoadInt64(&matched) == 1
}

func (gs *genericStream[T]) NoneMatch(predicate function.Predicate[T]) bool {
	gs.startTerminal()

	var matched atomic.Int64
	var wg sync.WaitGroup

	parallelCount := gs.parallelCount
	for range parallelCount {
		wg.Go(func() {

			gs.terminalOpMatch(func(t T) bool {
				if matched.Load() == 1 {
					return false
				}

				if !predicate(t) {
					return true // continue
				}
				matched.Store(1)
				return false
			})
		})
	}

	wg.Wait()
	gs.failure().rethrow()

	return matched.Load() != 1
}

// FindFirst returns the element with the smallest encounter order.
// Elements of a parallel pipeline arrive out of encounter order. If no
// upstream stage drops elements (gapless), the element with order 0 is the
// first one and FindFirst stops as soon as it arrives. Otherwise, since an
// upstream Filter may drop any element, the first element can only be
// known after every element has been seen, and FindFirst consumes the
// whole stream. Use FindAny when any element will do, or Limit an infinite
// stream before FindFirst.
func (gs *genericStream[T]) FindFirst() *Optional[T] {
	searchCount := gs.searchCount()
	gs.startTerminalN(searchCount)

	var (
		lock  sync.Mutex
		found bool
		first orderedData[T]
		wg    sync.WaitGroup
	)
	gapless := gs.gapless
	for range searchCount {
		wg.Go(func() {
			gs.terminalOpMatchOrdered(func(od orderedData[T]) bool {
				lock.Lock()
				defer lock.Unlock()
				if !found || od.order < first.order {
					first = od
					found = true
				}
				// Continue unless the first element is known.
				return !(gapless && first.order == 0)
			})
		})
	}
	wg.Wait()
	gs.failure().rethrow()

	if found {
		return OptionalOf(first.data)
	}
	return OptionalEmpty[T]()
}

func (gs *genericStream[T]) FindAny() *Optional[T] {
	searchCount := gs.searchCount()
	gs.startTerminalN(searchCount)

	var found int64 = 0
	var wg sync.WaitGroup

	results := make(chan T, searchCount)
	for range searchCount {

		wg.Go(func() {

			gs.terminalOpMatch(func(t T) bool {
				if atomic.LoadInt64(&found) == 1 {
					return false
				}

				results <- t
				atomic.StoreInt64(&found, 1)

				return false
			})

		})
	}
	wg.Wait()
	gs.failure().rethrow()

	close(results)
	if atomic.LoadInt64(&found) == 1 {
		return OptionalOf(<-results)
	}
	return OptionalEmpty[T]()
}

// receiveAll receives n values from c. Terminal operations collect every
// partial result before combining them on the caller's goroutine, so that
// a panic in the combining function cannot leave a terminal goroutine
// blocked on its send.
func receiveAll[R any](c <-chan R, n int) []R {
	values := make([]R, 0, n)
	for range n {
		values = append(values, <-c)
	}
	return values
}

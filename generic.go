// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"cmp"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/YoshikiShibata/gostream/function"
)

type orderedData[T any] struct {
	order uint64
	data  T
}

// genericStream is the channel-based stream implementation used after
// Parallel(). Each stage runs parallelCount workers. A worker waits for a
// request from downstream (nextReq), requests an element from upstream
// (prevReq), receives it (prevData) and sends its result downstream
// (nextData). When the last worker of a stage finishes, close() closes
// nextData and prevReq, which tells the upstream stage to finish as well.
// A terminal operation closes nextReq via terminalClose() when done, which
// finishes the last stage and, through it, the whole pipeline.
type genericStream[T any] struct {
	lock sync.Mutex

	// closed reports that the workers of this stage have finished.
	closed bool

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
	// finished yet. terminalCloseCount is the number of goroutines of
	// the terminal operation that have not finished yet; it is set by
	// startTerminal.
	closeCount         int
	terminalCloseCount int

	prevReq  chan struct{}
	prevData chan orderedData[T]

	// upstreamDone is closed by the first worker of this stage that finds
	// upstream exhausted. It wakes the sibling workers waiting for a
	// request in getNextReq: a downstream stage with a single requester
	// (Limit, Sequential, Distinct, ...) may never send them one.
	upstreamDone     chan struct{}
	upstreamDoneOnce sync.Once

	nextReq  chan struct{}
	nextData chan orderedData[T]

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

func newGenericStream[T any](gs *genericStream[T]) *genericStream[T] {
	return &genericStream[T]{
		parallel:      gs.parallel,
		parallelCount: gs.parallelCount,
		gapless:       gs.gapless,

		closeCount: gs.parallelCount,

		prevReq:      gs.nextReq,
		prevData:     gs.nextData,
		upstreamDone: make(chan struct{}),

		nextReq:  make(chan struct{}, gs.parallelCount),
		nextData: make(chan orderedData[T], gs.parallelCount*2),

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

// recoverWorker is deferred by every worker of a standard stage. It
// records a panic of a user callback and wakes the sibling workers, which
// then finish as if upstream were exhausted. The worker's deferred close()
// still runs, so the stage finishes normally.
func (gs *genericStream[T]) recoverWorker() {
	if r := recover(); r != nil {
		gs.failure().record(r)
		gs.wakeSiblings()
	}
}

// wakeSiblings closes upstreamDone, if this stage has one.
func (gs *genericStream[T]) wakeSiblings() {
	if gs.upstreamDone != nil {
		gs.upstreamDoneOnce.Do(func() { close(gs.upstreamDone) })
	}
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
}

func (gs *genericStream[T]) discard(c <-chan struct{}) {
	go func() {
		for range c {
		}
	}()
}

func (gs *genericStream[T]) close() {
	gs.lock.Lock()
	defer gs.lock.Unlock()

	if gs.closed {
		return
	}

	gs.closeCount--
	if gs.closeCount > 0 {
		return
	}

	close(gs.nextData)
	close(gs.prevReq)
	gs.discard(gs.nextReq)
	gs.closed = true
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

// getNextReq waits for a request from downstream. It returns false when
// downstream has finished (nextReq is closed) or upstream is exhausted.
//
// Returning false with a request still pending is safe: upstream only
// produces an element for a pending getPrevData, so no element is in
// flight once upstream is exhausted, and the last worker of this stage
// closes nextData, which answers every pending request with "no more
// elements".
func (gs *genericStream[T]) getNextReq() bool {
	select {
	case _, ok := <-gs.nextReq:
		return ok
	case <-gs.upstreamDone: // nil (never ready) for stages without one
		return false
	}
}

// getPrevData requests one element from upstream and waits for it. It
// returns false when upstream is exhausted or the pipeline must stop early
// (see shouldStop), after waking the sibling workers through upstreamDone.
func (gs *genericStream[T]) getPrevData() (orderedData[T], bool) {
	if gs.fail.shouldStop() {
		gs.wakeSiblings()
		return orderedData[T]{}, false
	}
	gs.prevReq <- struct{}{}
	data, ok := <-gs.prevData
	if !ok {
		gs.wakeSiblings()
	}
	return data, ok
}

func (gs *genericStream[T]) terminalOp(op function.Consumer[T]) {
	defer gs.terminalClose()
	defer gs.failure().recoverPanic()

	gs.nextReq <- struct{}{}
	for od := range gs.nextData {
		op(od.data)
		gs.nextReq <- struct{}{}
	}
}

func (gs *genericStream[T]) terminalOpOrderedData(
	op function.Consumer[orderedData[T]]) {
	defer gs.terminalClose()
	defer gs.failure().recoverPanic()

	gs.nextReq <- struct{}{}
	for od := range gs.nextData {
		op(od)
		gs.nextReq <- struct{}{}
	}
}

// terminalOpMatchOrdered is terminalOpMatch for an operation that needs
// the encounter order of each element. match returns false once the result
// is known, which stops the whole pipeline.
func (gs *genericStream[T]) terminalOpMatchOrdered(match func(od orderedData[T]) bool) {
	defer gs.terminalClose()
	defer gs.failure().recoverPanic()

	gs.nextReq <- struct{}{}
	for od := range gs.nextData {
		if !match(od) {
			gs.failure().stop()
			break
		}
		gs.nextReq <- struct{}{}
	}
}

// terminalOpMatch calls match for each element until it returns false, which
// means that the result is known and stops the whole pipeline.
func (gs *genericStream[T]) terminalOpMatch(match func(t T) bool) {
	gs.terminalOpMatchOrdered(func(od orderedData[T]) bool { return match(od.data) })
}

// forEachOrdered calls yield for each element in encounter order until it
// returns false, on the caller's goroutine. It keeps a single request in
// flight, so every stage handles one element at a time and elements arrive
// in encounter order, even after a Filter. When yield returns false, the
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
	newGS.nextReq = make(chan struct{}, goMaxProcs)
	newGS.nextData = make(chan orderedData[T], goMaxProcs*2)

	parallelCount := newGS.parallelCount
	for range parallelCount {
		go newGS.drain()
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
	newGS.nextReq = make(chan struct{}, 1)
	newGS.nextData = make(chan orderedData[T], 2)

	go newGS.drain()

	return newGS
}

func (gs *genericStream[T]) IsParallel() bool {
	return gs.parallel
}

func (gs *genericStream[T]) drain() {
	defer gs.close()
	defer gs.recoverWorker()

	for gs.getNextReq() {
		data, ok := gs.getPrevData()
		if !ok {
			return
		}
		gs.nextData <- data
	}
}

func (gs *genericStream[T]) Filter(predicate function.Predicate[T]) streamImpl[T] {
	gs.markConsumed()

	newGS := newGenericStream(gs)
	newGS.gapless = false // may drop elements

	parallelCount := gs.parallelCount
	for range parallelCount {
		go newGS.filter(predicate)
	}
	return newGS
}

func (gs *genericStream[T]) filter(predicate function.Predicate[T]) {
	defer gs.close()
	defer gs.recoverWorker()

	for gs.getNextReq() {
		od, ok := gs.getPrevData()
		if !ok {
			return
		}

		for !predicate(od.data) {
			od, ok = gs.getPrevData()
			if !ok {
				return
			}
		}
		gs.nextData <- od
	}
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
	gs.startTerminal()

	var dataSlice []T

	if !gs.parallel {
		gs.terminalOp(func(t T) {
			dataSlice = append(dataSlice, t)
		})
	} else {
		slices := make(chan []T)

		parallelCount := gs.parallelCount
		for range parallelCount {
			go func() {
				var slice []T

				gs.terminalOp(func(t T) {
					slice = append(slice, t)
				})

				slices <- slice
			}()
		}

		for range parallelCount {
			slice := <-slices
			dataSlice = append(dataSlice, slice...)
		}
	}

	gs.failure().rethrow()

	slices.SortFunc(dataSlice, cmp)
	return newSeqStream(dataSlice...)
}

func (gs *genericStream[T]) Peek(action function.Consumer[T]) streamImpl[T] {
	gs.markConsumed()

	newGS := newGenericStream(gs)

	parallelCount := gs.parallelCount
	for range parallelCount {
		go newGS.peek(action)
	}

	return newGS
}

func (gs *genericStream[T]) peek(action function.Consumer[T]) {
	defer gs.close()
	defer gs.recoverWorker()

	for gs.getNextReq() {
		od, ok := gs.getPrevData()
		if !ok {
			return
		}
		action(od.data)
		gs.nextData <- od
	}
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
	go newGS.limit(maxSize)
	return newGS
}

func (gs *genericStream[T]) limit(maxSize int) {
	defer gs.close()
	defer gs.recoverWorker()

	if maxSize == 0 {
		return
	}

	count := maxSize
	for gs.getNextReq() {
		data, ok := gs.getPrevData()
		if !ok {
			return
		}
		gs.nextData <- data
		count--
		if count == 0 {
			return
		}
	}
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

	go newGS.skip(n)
	return newGS
}

func (gs *genericStream[T]) skip(n int) {
	defer gs.close()
	defer gs.recoverWorker()

	for gs.getNextReq() {
		// Skip n elements
		for n > 0 {
			_, ok := gs.getPrevData()
			if !ok {
				return
			}
			n--
		}

		data, ok := gs.getPrevData()
		if !ok {
			return
		}
		gs.nextData <- data
	}
}

func (gs *genericStream[T]) TakeWhile(predicate function.Predicate[T]) streamImpl[T] {
	gs.markConsumed()

	newGS := newGenericStream(gs)
	newGS.gapless = false // may drop elements

	// TakeWhile must be evaluated sequentially so that termination
	// respects encounter order.
	newGS.parallelCount = 1
	newGS.closeCount = 1

	go newGS.takeWhile(predicate)
	return newGS
}

func (gs *genericStream[T]) takeWhile(predicate function.Predicate[T]) {
	defer gs.close()
	defer gs.recoverWorker()

	for gs.getNextReq() {
		data, ok := gs.getPrevData()
		if !ok {
			return
		}
		if !predicate(data.data) {
			return
		}
		gs.nextData <- data
	}
}

func (gs *genericStream[T]) DropWhile(predicate function.Predicate[T]) streamImpl[T] {
	gs.markConsumed()

	newGS := newGenericStream(gs)
	newGS.gapless = false // may drop elements

	// DropWhile must be evaluated sequentially so that the boundary
	// between dropped and retained elements respects encounter order.
	newGS.parallelCount = 1
	newGS.closeCount = 1

	go newGS.dropWhile(predicate)
	return newGS
}

func (gs *genericStream[T]) dropWhile(predicate function.Predicate[T]) {
	defer gs.close()
	defer gs.recoverWorker()

	dropping := true
	for gs.getNextReq() {
		for {
			data, ok := gs.getPrevData()
			if !ok {
				return
			}
			if dropping && predicate(data.data) {
				continue
			}
			dropping = false
			gs.nextData <- data
			break
		}
	}
}

func (gs *genericStream[T]) ToSlice() []T {
	ods := gs.orderedElements()
	result := make([]T, len(ods))
	for i, od := range ods {
		result[i] = od.data
	}
	return result
}

// orderedElements runs the pipeline to the end and returns its elements
// sorted by encounter order. Elements of a parallel pipeline arrive in any
// order, so they are put back in encounter order. ToSlice and the reductions
// use it; with it the reductions need, as in Java, only an associative
// function, not a commutative one.
func (gs *genericStream[T]) orderedElements() []orderedData[T] {
	gs.startTerminal()

	parallelCount := gs.parallelCount
	results := make(chan []orderedData[T], parallelCount)
	for range parallelCount {
		go func() {
			var ods []orderedData[T]
			gs.terminalOpOrderedData(func(od orderedData[T]) {
				ods = append(ods, od)
			})
			results <- ods
		}()
	}

	partials := receiveAll(results, parallelCount)
	gs.failure().rethrow()

	ods := slices.Concat(partials...)
	slices.SortFunc(ods, func(a, b orderedData[T]) int {
		return cmp.Compare(a.order, b.order)
	})
	return ods
}

func (gs *genericStream[T]) Reduce(
	identity T,
	accumulator function.BinaryOperator[T],
) T {
	partials := foldChunks(gs.orderedElements(), gs.parallelCount, func(chunk []orderedData[T]) T {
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
		result = accumulator(result, partial)
	}
	return result
}

func (gs *genericStream[T]) ReduceToOptional(
	accumulator function.BinaryOperator[T],
) *Optional[T] {
	partials := foldChunks(gs.orderedElements(), gs.parallelCount, func(chunk []orderedData[T]) T {
		result := chunk[0].data
		for _, od := range chunk[1:] {
			result = accumulator(result, od.data)
		}
		return result
	})
	if len(partials) == 0 {
		return OptionalEmpty[T]()
	}
	result := partials[0]
	for _, partial := range partials[1:] {
		result = accumulator(result, partial)
	}
	return OptionalOf(result)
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

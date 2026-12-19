// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import "sync"

// sortRunLength is the length of the runs that sortStableFunc sorts by
// insertion before merging them.
const sortRunLength = 32

// minParallelSortLength is the length below which parallelSort sorts on the
// caller's goroutine: starting goroutines would cost more than they save.
const minParallelSortLength = 4096

// sortStableFunc sorts s in ascending order as determined by cmp, keeping
// the original order of equal elements, as Java's Stream.sorted does for an
// ordered stream. It is a bottom-up merge sort with a buffer as long as s:
// slices.SortStableFunc sorts in place and is more than twice as slow.
func sortStableFunc[T any](s []T, cmp func(a, b T) int) {
	if len(s) < 2 {
		return
	}
	for lo := 0; lo < len(s); lo += sortRunLength {
		insertionSort(s[lo:min(lo+sortRunLength, len(s))], cmp)
	}
	if len(s) <= sortRunLength {
		return
	}
	src, dst := s, make([]T, len(s))
	for width := sortRunLength; width < len(s); width *= 2 {
		for lo := 0; lo < len(s); lo += 2 * width {
			mid, hi := min(lo+width, len(s)), min(lo+2*width, len(s))
			mergeInto(dst[lo:hi], src[lo:mid], src[mid:hi], cmp)
		}
		src, dst = dst, src
	}
	if &src[0] != &s[0] {
		copy(s, src)
	}
}

// insertionSort sorts s stably by insertion.
func insertionSort[T any](s []T, cmp func(a, b T) int) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && cmp(s[j], s[j-1]) < 0; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// mergeInto merges the sorted slices a and b into dst, which must be as long
// as both together. Of equal elements, those of a come first, so merging
// adjacent ranges keeps a sort stable.
func mergeInto[T any](dst, a, b []T, cmp func(a, b T) int) {
	i, j, k := 0, 0, 0
	for i < len(a) && j < len(b) {
		if cmp(b[j], a[i]) < 0 {
			dst[k] = b[j]
			j++
		} else {
			dst[k] = a[i]
			i++
		}
		k++
	}
	k += copy(dst[k:], a[i:])
	copy(dst[k:], b[j:])
}

// parallelSort sorts s on up to n goroutines. It splits s into n contiguous
// ranges, sorts each with sortRange on its own goroutine, then merges
// adjacent ranges pairwise, level by level, the pairs of a level in
// parallel. The result is stable if sortRange is, because ranges keep their
// order and mergeInto prefers the left one. A panic in sortRange or cmp is
// re-raised on the caller's goroutine after the goroutines of its level
// finish.
func parallelSort[T any](s []T, n int, sortRange func(s []T), cmp func(a, b T) int) {
	k := min(n, len(s)/(minParallelSortLength/2))
	if k < 2 {
		sortRange(s)
		return
	}

	bounds := make([]int, k+1)
	for i := range bounds {
		bounds[i] = i * len(s) / k
	}
	runParallel(k, func(i int) {
		sortRange(s[bounds[i]:bounds[i+1]])
	})

	src, dst := s, make([]T, len(s))
	for len(bounds) > 2 {
		runs := len(bounds) - 1
		runParallel(runs/2, func(p int) {
			lo, mid, hi := bounds[2*p], bounds[2*p+1], bounds[2*p+2]
			mergeInto(dst[lo:hi], src[lo:mid], src[mid:hi], cmp)
		})
		if runs%2 == 1 {
			lo := bounds[runs-1]
			copy(dst[lo:], src[lo:])
		}
		next := bounds[:0]
		for i := 0; i < len(bounds); i += 2 {
			next = append(next, bounds[i])
		}
		if runs%2 == 1 {
			next = append(next, bounds[runs])
		}
		bounds = next
		src, dst = dst, src
	}
	if &src[0] != &s[0] {
		copy(s, src)
	}
}

// runParallel calls f(0), ..., f(n-1), each on its own goroutine, and
// returns when all have returned. A panic in f is re-raised on the caller's
// goroutine after every goroutine has finished.
func runParallel(n int, f func(i int)) {
	fail := newPipelineFailure()
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			defer fail.recoverPanic()
			f(i)
		})
	}
	wg.Wait()
	fail.rethrow()
}

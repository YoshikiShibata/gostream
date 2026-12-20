// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import "hash/maphash"

// minParallelDistinctLength is the length below which parallelDistinct
// works on the caller's goroutine: starting goroutines would cost more than
// they save.
const minParallelDistinctLength = 4096

// distinctValues returns the first occurrence of each distinct value of v
// (according to ==), in the order of v, as the sequential Distinct does.
func distinctValues[T comparable](v []T) []T {
	seen := make(map[T]struct{})
	out := make([]T, 0, len(v))
	for _, x := range v {
		if _, exists := seen[x]; !exists {
			seen[x] = struct{}{}
			out = append(out, x)
		}
	}
	return out
}

// parallelDistinct returns the first occurrence of each distinct value of v
// (according to ==), in the order of v, on up to n goroutines. One map
// shared by every goroutine would need a lock, so the values are split by
// hash instead: equal values have equal hashes, so whether an element is
// the first of its value is decided by the one goroutine that owns its
// hash. In three parallel phases:
//
//  1. Each of k contiguous ranges of v puts the indexes of its elements
//     into one bucket per hash shard, in increasing order.
//  2. Each shard reads its buckets range by range, so in increasing index
//     order, and marks the indexes of the values it sees for the first
//     time. Shards mark different indexes, so they do not race.
//  3. Each range copies its marked elements to its place in the result,
//     after counting them to find that place.
//
// A panic, such as hashing an interface value whose dynamic type is not
// comparable, is re-raised on the caller's goroutine after the goroutines
// of its phase finish.
func parallelDistinct[T comparable](v []T, n int) []T {
	k := min(n, len(v)/(minParallelDistinctLength/2))
	if k < 2 {
		return distinctValues(v)
	}

	bounds := make([]int, k+1)
	for i := range bounds {
		bounds[i] = i * len(v) / k
	}

	seed := maphash.MakeSeed()
	buckets := make([][][]int, k) // buckets[range][shard]
	runParallel(k, func(r int) {
		b := make([][]int, k)
		for s := range b {
			b[s] = make([]int, 0, (bounds[r+1]-bounds[r])/k+16)
		}
		for i := bounds[r]; i < bounds[r+1]; i++ {
			s := maphash.Comparable(seed, v[i]) % uint64(k)
			b[s] = append(b[s], i)
		}
		buckets[r] = b
	})

	first := make([]bool, len(v))
	runParallel(k, func(s int) {
		total := 0
		for r := range k {
			total += len(buckets[r][s])
		}
		seen := make(map[T]struct{}, total/2)
		for r := range k {
			for _, i := range buckets[r][s] {
				if _, exists := seen[v[i]]; !exists {
					seen[v[i]] = struct{}{}
					first[i] = true
				}
			}
		}
	})

	counts := make([]int, k+1) // counts[r+1] is the count of range r
	runParallel(k, func(r int) {
		c := 0
		for _, f := range first[bounds[r]:bounds[r+1]] {
			if f {
				c++
			}
		}
		counts[r+1] = c
	})
	for r := range k {
		counts[r+1] += counts[r]
	}

	out := make([]T, counts[k])
	runParallel(k, func(r int) {
		o := counts[r]
		for i := bounds[r]; i < bounds[r+1]; i++ {
			if first[i] {
				out[o] = v[i]
				o++
			}
		}
	})
	return out
}

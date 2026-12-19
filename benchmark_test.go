// Copyright © 2026 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"fmt"
	"math/big"
	"math/rand"
	"strconv"
	"testing"
)

// --- Helper functions ---

func makeIntData(size int) []int {
	data := make([]int, size)
	for i := range data {
		data[i] = i
	}
	return data
}

func makeStringData(size int) []string {
	data := make([]string, size)
	for i := range data {
		data[i] = "item-" + strconv.Itoa(i)
	}
	return data
}

func makeShuffledData(size int) []int {
	data := makeIntData(size)
	rng := rand.New(rand.NewSource(42))
	rng.Shuffle(len(data), func(i, j int) {
		data[i], data[j] = data[j], data[i]
	})
	return data
}

var benchSizes = []int{100, 10_000, 1_000_000}

// --- 1. Intermediate operations ---

func BenchmarkFilter(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.Filter(func(v int) bool {
						return v%2 == 0
					}).Count()
				}
			})
		}
	}
}

func BenchmarkMap(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.Map(func(v int) int {
						return v * 2
					}).Count()
				}
			})
		}
	}
}

func BenchmarkFlatMap(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.FlatMap(func(v int) Stream[int] {
						return Of(v, v+1, v+2)
					}).Count()
				}
			})
		}
	}
}

func BenchmarkMapMulti(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.MapMulti(func(v int, emit func(int)) {
						emit(v)
						emit(v + 1)
						emit(v + 2)
					}).Count()
				}
			})
		}
	}
}

func BenchmarkSorted(b *testing.B) {
	for _, size := range benchSizes {
		data := makeShuffledData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					Sorted(s).ToSlice()
				}
			})
		}
	}
}

func BenchmarkDistinct(b *testing.B) {
	for _, size := range benchSizes {
		// 50% duplicate rate: values in [0, size/2)
		rng := rand.New(rand.NewSource(42))
		data := make([]int, size)
		half := size / 2
		for i := range data {
			data[i] = rng.Intn(half)
		}
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					Distinct(s).Count()
				}
			})
		}
	}
}

func BenchmarkPeek(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					count := 0
					s.Peek(func(v int) {
						count++
					}).Count()
				}
			})
		}
	}
}

func BenchmarkLimitSkip(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		skipN := size / 4
		limitN := size / 2
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.Skip(skipN).Limit(limitN).ToSlice()
				}
			})
		}
	}
}

// --- 2. Terminal operations ---

func BenchmarkReduce(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.Reduce(0, func(a, b int) int {
						return a + b
					})
				}
			})
		}
	}
}

func BenchmarkReduceToOptional(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.ReduceToOptional(func(a, b int) int {
						return a + b
					}).Get()
				}
			})
		}
	}
}

func BenchmarkSum(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					Sum(s)
				}
			})
		}
	}
}

func BenchmarkMinMax(b *testing.B) {
	for _, size := range benchSizes {
		data := makeShuffledData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s1 := Of(data...)
					if parallel {
						s1 = s1.Parallel()
					}
					Min(s1).Get()

					s2 := Of(data...)
					if parallel {
						s2 = s2.Parallel()
					}
					Max(s2).Get()
				}
			})
		}
	}
}

func BenchmarkCount(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.Count()
				}
			})
		}
	}
}

func BenchmarkAnyMatch(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		target := size - 1 // last element
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.AnyMatch(func(v int) bool {
						return v == target
					})
				}
			})
		}
	}
}

func BenchmarkAllMatch(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.AllMatch(func(v int) bool {
						return v >= 0
					})
				}
			})
		}
	}
}

func BenchmarkFindFirst(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.FindFirst().Get()
				}
			})
		}
	}
}

func BenchmarkToSlice(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.ToSlice()
				}
			})
		}
	}
}

func BenchmarkForEach(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					sum := 0
					s.ForEach(func(v int) {
						sum += v
					})
					_ = sum
				}
			})
		}
	}
}

// --- 3. Collectors ---

func BenchmarkCollectToSlice(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					CollectByCollector(s, ToSliceCollector[int]())
				}
			})
		}
	}
}

func BenchmarkCollectToSet(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					CollectByCollector(s, ToSetCollector[int]())
				}
			})
		}
	}
}

func BenchmarkCollectJoining(b *testing.B) {
	for _, size := range benchSizes {
		data := makeStringData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					CollectByCollector(s, JoiningCollector(","))
				}
			})
		}
	}
}

func BenchmarkCollectGroupingBy(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					CollectByCollector(s,
						GroupingByToSliceCollector[int, int](func(v int) int {
							return v % 10
						}))
				}
			})
		}
	}
}

func BenchmarkCollectPartitioning(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					CollectByCollector(s,
						PartitioningByToSliceCollector(func(v int) bool {
							return v%2 == 0
						}))
				}
			})
		}
	}
}

func BenchmarkCollectCounting(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					CollectByCollector(s, CountingCollector[int]())
				}
			})
		}
	}
}

// --- 4. Composite pipelines ---

func BenchmarkPipelineFilterMapReduce(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					s.Filter(func(v int) bool {
						return v%2 == 0
					}).Map(func(v int) int {
						return v * 3
					}).Reduce(0, func(a, b int) int {
						return a + b
					})
				}
			})
		}
	}
}

func BenchmarkPipelineFilterSortCollect(b *testing.B) {
	for _, size := range benchSizes {
		data := makeShuffledData(size)
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("size=%d/parallel=%v", size, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					Sorted(s.Filter(func(v int) bool {
						return v%2 == 0
					})).ToSlice()
				}
			})
		}
	}
}

// --- 4b. CPU-heavy per-element work ---

// heavySink keeps the compiler from optimizing the heavy work away.
var heavySink int

// spin does iters rounds of xorshift on v. The result depends on every round,
// so the loop cannot be eliminated, and its cost grows linearly with iters.
func spin(v, iters int) int {
	x := uint64(v) | 1
	for range iters {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
	}
	return int(x & 0xffff)
}

// BenchmarkHeavyMap shows where Parallel starts to pay off. The other
// benchmarks do a few nanoseconds of work per element, so they measure only
// the per-element channel overhead of genericStream. Here each element costs
// work rounds of spin, from tens of nanoseconds to tens of microseconds.
func BenchmarkHeavyMap(b *testing.B) {
	const size = 10_000
	data := makeIntData(size)
	for _, work := range []int{10, 100, 1_000, 10_000} {
		for _, parallel := range []bool{false, true} {
			name := fmt.Sprintf("work=%d/parallel=%v", work, parallel)
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					s := Of(data...)
					if parallel {
						s = s.Parallel()
					}
					heavySink = s.Map(func(v int) int {
						return spin(v, work)
					}).Reduce(0, func(a, b int) int {
						return a + b
					})
				}
			})
		}
	}
}

// --- 5. Stream creation ---

func BenchmarkOf(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		b.Run(fmt.Sprintf("size=%d", size), func(b *testing.B) {
			for b.Loop() {
				Of(data...).Count()
			}
		})
	}
}

func BenchmarkRange(b *testing.B) {
	for _, size := range benchSizes {
		b.Run(fmt.Sprintf("size=%d", size), func(b *testing.B) {
			for b.Loop() {
				Range(0, size).Count()
			}
		})
	}
}

func BenchmarkIterate(b *testing.B) {
	for _, size := range benchSizes {
		b.Run(fmt.Sprintf("size=%d", size), func(b *testing.B) {
			for b.Loop() {
				Iterate(0, func(v int) int {
					return v + 1
				}).Limit(size).Count()
			}
		})
	}
}

func BenchmarkGenerate(b *testing.B) {
	for _, size := range benchSizes {
		b.Run(fmt.Sprintf("size=%d", size), func(b *testing.B) {
			for b.Loop() {
				n := 0
				Generate(func() int {
					n++
					return n
				}).Limit(size).Count()
			}
		})
	}
}

func BenchmarkConcat(b *testing.B) {
	for _, size := range benchSizes {
		data := makeIntData(size)
		half := size / 2
		b.Run(fmt.Sprintf("size=%d", size), func(b *testing.B) {
			for b.Loop() {
				Concat(Of(data[:half]...), Of(data[half:]...)).Count()
			}
		})
	}
}

// --- FileLines ---

func BenchmarkFileLines_FilterCount(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		s, err := FileLines("testdata/alice.txt")
		if err != nil {
			b.Fatal(err)
		}
		_ = s.Filter(func(line string) bool { return len(line) > 0 }).Count()
	}
}

func BenchmarkFileLines_FindFirst(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		s, err := FileLines("testdata/alice.txt")
		if err != nil {
			b.Fatal(err)
		}
		_ = s.FindFirst()
	}
}

// FileLines benchmark results before and after making the sequential
// FileLines stream iter.Seq based (no goroutines unless Parallel is called).
//
// go test -run XXX -bench FileLines -benchmem -count 3
// goos: darwin, goarch: arm64, cpu: Apple M1
//
// Before (channel/goroutine based genericStream):
//
//	BenchmarkFileLines_FilterCount-8      481   2731552 ns/op  190203 B/op  2810 allocs/op
//	BenchmarkFileLines_FilterCount-8      469   2399861 ns/op  190214 B/op  2810 allocs/op
//	BenchmarkFileLines_FilterCount-8      493   2508084 ns/op  190158 B/op  2809 allocs/op
//	BenchmarkFileLines_FindFirst-8      20007     53637 ns/op    4927 B/op    11 allocs/op
//	BenchmarkFileLines_FindFirst-8      26290     45410 ns/op    4918 B/op    11 allocs/op
//	BenchmarkFileLines_FindFirst-8      24068     49767 ns/op    4920 B/op    11 allocs/op
//
// After (iter.Seq based seqStream):
//
//	BenchmarkFileLines_FilterCount-8     5616    190734 ns/op  188825 B/op  2805 allocs/op
//	BenchmarkFileLines_FilterCount-8     7323    167096 ns/op  188824 B/op  2805 allocs/op
//	BenchmarkFileLines_FilterCount-8     7138    169448 ns/op  188825 B/op  2805 allocs/op
//	BenchmarkFileLines_FindFirst-8      29017     41627 ns/op    4602 B/op    15 allocs/op
//	BenchmarkFileLines_FindFirst-8      29865     41144 ns/op    4602 B/op    15 allocs/op
//	BenchmarkFileLines_FindFirst-8      28797     41607 ns/op    4602 B/op    15 allocs/op
//
// FilterCount (reading the whole file) is about 14x faster. FindFirst is
// dominated by opening and closing the file, so the gain is small.

// The factorial benchmarks compare a sequential and a parallel reduction of
// big.Int values, and a plain divide-and-conquer product as a baseline. The
// reductions are the Go version of this Java code:
//
//	LongStream.rangeClosed(1, upTo)
//	    .mapToObj(BigInteger::valueOf)
//	    .reduce(BigInteger.ONE, BigInteger::multiply);

// bigMultiply returns a new value: it must not modify a, which may be the
// identity shared by several chunks after Parallel().
func bigMultiply(a, b *big.Int) *big.Int { return new(big.Int).Mul(a, b) }

func factorialSeq(upTo int64) *big.Int {
	return RangeClosed(int64(1), upTo).
		Map(big.NewInt).
		Reduce(big.NewInt(1), bigMultiply)
}

func factorialPar(upTo int64) *big.Int {
	return RangeClosed(int64(1), upTo).
		Parallel().
		Map(big.NewInt).
		Reduce(big.NewInt(1), bigMultiply)
}

// factorialTree multiplies 1..upTo sequentially in divide-and-conquer order,
// without a stream. Multiplying operands of similar size costs far less than
// multiplying an ever-growing product by small numbers, as factorialSeq does.
func factorialTree(upTo int64) *big.Int {
	if upTo < 1 {
		return big.NewInt(1)
	}
	return productRange(1, upTo)
}

// productRange returns lo * (lo+1) * ... * hi, for lo <= hi.
func productRange(lo, hi int64) *big.Int {
	if hi-lo < 16 {
		p := big.NewInt(lo)
		var x big.Int
		for i := lo + 1; i <= hi; i++ {
			p.Mul(p, x.SetInt64(i))
		}
		return p
	}
	mid := lo + (hi-lo)/2
	return new(big.Int).Mul(productRange(lo, mid), productRange(mid+1, hi))
}

var factorialSink *big.Int

func BenchmarkFactorial(b *testing.B) {
	for _, n := range []int64{100, 1000, 10000, 50000} {
		b.Run(fmt.Sprintf("seq/n=%d", n), func(b *testing.B) {
			for b.Loop() {
				factorialSink = factorialSeq(n)
			}
		})
		b.Run(fmt.Sprintf("par/n=%d", n), func(b *testing.B) {
			for b.Loop() {
				factorialSink = factorialPar(n)
			}
		})
		b.Run(fmt.Sprintf("tree/n=%d", n), func(b *testing.B) {
			for b.Loop() {
				factorialSink = factorialTree(n)
			}
		})
	}
}

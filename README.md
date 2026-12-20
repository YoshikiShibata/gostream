# gostream

`gostream` package provides a Stream API similar to Java, using Go generics.
Since Go 1.27 supports **generic methods** on concrete types, `Stream[T]` is
now a struct so that operations like `Map`/`FlatMap` can be chained in the
Java style.

**CAUTION**: This package was not intended for practical use. I created it to explore whether a Java-like Stream API could be implemented using Go generics, and I do not recommend using it in production.

## Breaking changes in v0.2.0

- `Stream.Min` / `Stream.Max` and `MinByCollector` / `MaxByCollector` take a
  three-way comparison function `func(a, b T) int` (like `Sorted` and
  `slices.SortFunc`, e.g. `cmp.Compare[int]`) instead of `Less[T]`, which
  was removed.
- The top-level `Min` / `Max` accept any `cmp.Ordered` type (including
  `string`) and follow the built-in `min` / `max` (a NaN makes the result
  NaN).
- `Range` / `RangeClosed` accept integer types only (the new `Integer`
  constraint), and `RangeClosed` stops at the largest value of the type
  instead of overflowing.
- `SummaryStatistics` and `SummarizingCollector` were replaced by
  `Int64SummaryStatistics` / `SummarizingInt64Collector` and
  `Float64SummaryStatistics` / `SummarizingFloat64Collector`, so floating-point
  values are no longer truncated. The accessors are `Count`, `Sum`, `Min`,
  `Max`, `Average` (no `Get` prefix), and the zero value is ready to use.
- `CountingCollector` produces an `int`, like `Stream.Count`.
- `AveragingInt64Collector` / `AveragingFloat64Collector` use the summary
  statistics types as their intermediate type.
- `Optional.OrElsePanic` was removed; use `Get`.

## `Stream` struct

`Stream[T]` is a generic struct that wraps an internal implementation
(sequential `iter.Seq`-backed or parallel channel-backed). As a factory of
`Stream[T]`, the following functions are available:

- `Of` function creates a `Stream` from values.
- `Builder[T]` can be used to create a `Stream` by adding elements (`Add`, then `Build`).
- `FileLines` function returns a `Stream` of lines of a file.
- `Range` function returns a `Stream` of integers by an incremental step of 1.
- `RangeClosed` function returns a `Stream` of integers by an incremental step of 1.
- `Empty`, `Iterate`, `IterateN`, `Generate`, `Concat` also return a `Stream`.

`Stream[T]` provides the following methods (non-generic):

- `Filter`
- `Sorted`
- `Peek`
- `Limit`
- `Skip`
- `TakeWhile`
- `DropWhile`
- `ForEach`
- `ToSlice`
- `Reduce`
- `ReduceToOptional`
- `Min`
- `Max`
- `Count`
- `AnyMatch`
- `AllMatch`
- `NoneMatch`
- `FindFirst`
- `FindAny`
- `Parallel`
- `Sequential`
- `IsParallel`
- `OnClose`
- `Close`

Thanks to Go 1.27 generic methods, `Stream[T]` also provides the following
methods whose type parameter differs from the element type `T`:

- `Map[R any](mapper Function[T, R]) Stream[R]`
- `FlatMap[R any](mapper Function[T, Stream[R]]) Stream[R]`
- `MapMulti[R any](mapper func(t T, emit func(R))) Stream[R]`
- `ReduceWith[U any](identity U, accumulator BiFunction[U, T, U], combiner BinaryOperator[U]) U`
- `Collect[R any](supplier Supplier[R], accumulator BiConsumer[R, T], combiner BiConsumer[R, R]) R`

The following top-level functions remain because their type parameters
cannot be expressed purely as a method on `Stream[T]` (they require an
additional constraint such as `comparable`, `cmp.Ordered`, or `Number`, or
they combine multiple `Stream`s):

- `Distinct` (constraint: `comparable`)
- `Sorted` (constraint: `cmp.Ordered`)
- `CollectByCollector`
- `Concat`
- `Min`, `Max` (constraint: `cmp.Ordered`)
- `Sum` (constraint: `Number`)
- `Range`, `RangeClosed` (constraint: `Integer`)

## Examples

Each snippet below is also an `Example` function in `example_test.go`, so it
is compiled and its output is checked by `go test`.

### Map, Filter, Reduce (Java-style chaining)

```go
// Sum of squares of even numbers in 1..10.
sum := gostream.RangeClosed(1, 10).
    Filter(func(n int) bool { return n%2 == 0 }).
    Map(func(n int) int { return n * n }).
    Reduce(0, func(a, b int) int { return a + b })
// sum == 220
```

### Type-changing pipeline (`Map[R]`)

```go
words := []string{"alpha", "beta", "gamma"}

lengths := gostream.Of(words...).
    Map(func(s string) int { return len(s) }). // Stream[string] -> Stream[int]
    ToSlice()
// lengths == [5 4 5]
```

### FlatMap

```go
runeStream := func(s string) gostream.Stream[rune] {
    return gostream.Of([]rune(s)...)
}

runes := gostream.Of("your", "boat").
    FlatMap(runeStream).
    ToSlice()
// runes == ['y' 'o' 'u' 'r' 'b' 'o' 'a' 't']
```

### MapMulti — emit 0/1/many outputs per input

```go
// Duplicate every element (2-to-many).
got := gostream.Of(1, 2, 3).
    MapMulti(func(v int, emit func(int)) {
        emit(v)
        emit(v * 10)
    }).
    ToSlice()
// got == [1 10 2 20 3 30]

// Filter via 0-or-1 emission (many-to-0-or-1). Cheaper than FlatMap
// because no intermediate Stream[R] is built per input.
odd := gostream.Of(1, 2, 3, 4, 5).
    MapMulti(func(v int, emit func(int)) {
        if v%2 == 1 {
            emit(v)
        }
    }).
    ToSlice()
// odd == [1 3 5]
```

### Builder

```go
var b gostream.Builder[string]
b.Add("x")
b.Add("y")
got := b.Build().ToSlice()
// got == ["x" "y"]
```

### OnClose — register close handlers (e.g. for FileLines)

```go
// Close handlers run in registration order when Close() is called.
s := gostream.Of(1, 2, 3).
    OnClose(func() { log.Println("first") }).
    OnClose(func() { log.Println("second") })
defer s.Close()

_ = s.Filter(func(v int) bool { return v > 1 }).Count()
// After the terminal op, s.Close() (via defer) prints "first" then "second".
```

Handlers registered on a source stream are propagated to every derived
stream (including those returned by `Distinct` and `Sorted`), so
`defer s.Close()` on any point in the pipeline fires the same handler set
exactly once. Closing a stream returned by `Concat(a, b)` runs the handlers
of `a` and then those of `b`.

### TakeWhile / DropWhile

```go
// TakeWhile: prefix of elements matching the predicate.
prefix := gostream.Of(1, 2, 3, 4, 5, 1, 2).
    TakeWhile(func(v int) bool { return v < 4 }).
    ToSlice()
// prefix == [1 2 3]

// DropWhile: everything after the initial matching prefix.
rest := gostream.Of(1, 2, 3, 4, 5, 1, 2).
    DropWhile(func(v int) bool { return v < 4 }).
    ToSlice()
// rest == [4 5 1 2]
```

### Parallel execution

```go
// Count primes up to 10,000 in parallel.
primes := gostream.RangeClosed[int64](2, 10_000).
    Parallel().
    Map(func(i int64) *big.Int { return big.NewInt(i) }).
    Filter(func(i *big.Int) bool { return i.ProbablyPrime(1) }).
    Count()
// primes == 1229
```

Notes on parallel streams:

- `ToSlice` and `FindFirst` return elements in encounter order.
- A parallel stream made from a source of known size (`Of`, `Range`,
  `RangeClosed`) splits it, as a Java `Spliterator` does: each goroutine of
  the first stage takes the next range of elements itself, with no goroutine
  feeding them. `Map`, `Filter` and `Peek` after it run on those same
  goroutines, as in Java, rather than on goroutines of their own: a short
  stream then costs little more than its terminal operation. Make the stream
  parallel right after creating it (`Of(...).Parallel().Map(...)`, not
  `Of(...).Map(...).Parallel()`) to benefit from it.
- As in Java, the reductions (`Reduce`, `ReduceToOptional`, `ReduceWith`,
  `Collect` and the collectors) give the same result as a sequential stream
  for any associative function, such as string concatenation: they combine
  the elements in encounter order. To do so, they hold every element in
  memory before combining them, as `ToSlice` does. `Reduce`,
  `ReduceToOptional` and `ReduceWith` then combine the partial results in a
  balanced tree, each level in parallel (`Reduce` and `ReduceToOptional`
  also reduce each chunk in a balanced tree). This matters when combining
  costs more as the values grow, as `big.Int` multiplication does. `Min` and `Max` return
  the first of several equal elements.
- As in Java, `Sorted` is stable, also after `Parallel()`: equal elements keep
  their encounter order. A parallel `Sorted` sorts ranges of the elements on
  several goroutines and merges them, also in parallel, and returns a parallel
  stream. Like the sequential one, it holds every element in memory, but it
  reads them when `Sorted` is called rather than when the terminal operation
  starts.
- A parallel `Distinct` keeps the first occurrence of each element in
  encounter order, as the sequential one does. As Java does for an ordered
  stream, it reads every element when `Distinct` is called, removes the
  duplicates on several goroutines and returns a parallel stream. So, unlike
  the sequential `Distinct`, it does not end on an infinite stream: `Limit` it
  first.
- A parallel `FindFirst` stops as soon as the first element arrives if no
  element can have been dropped upstream (only `Map`, `Peek`, `MapMulti`,
  `Sequential` since `Parallel()` or a parallel `Sorted` or `Distinct`). In
  that case `FindFirst` and `FindAny` keep a single request in flight, so
  their mappers do not run concurrently.
  After a `Filter`, `Limit`, `Skip`, ... it cannot know which element
  comes first until it has seen all of them, so it
  consumes the whole stream: use `FindAny` when any element will do, and
  `Limit` an infinite stream first.
- A short-circuiting operation (`FindAny`, `AnyMatch`, ...) stops the other
  workers once it knows the result. It cannot interrupt sequential
  processing: the part of the pipeline *before* `Parallel()`, or a sequential
  input of `Concat` or a sequential stream returned by a `FlatMap` mapper.
  Put a selective `Filter` on an infinite stream after `Parallel()`:
  `Iterate(...).Filter(rare).Parallel().AnyMatch(...)` may never return.
- A sequential `FlatMap` reads a parallel stream returned by its mapper with
  a single request in flight, in encounter order, as Java does. The inner
  stream may be infinite, but its stages then do not run concurrently.
- The goroutines of a parallel pipeline hand elements over in chunks, whose
  size adapts to the time the functions passed to it take (from 1 element
  for expensive functions up to 1024 for cheap ones). Parallel pays off when
  each element costs about a hundred nanoseconds or more (see
  `BenchmarkHeavyMap`). As in Java, a short-circuiting operation may
  evaluate elements beyond the ones it needs.
- A `FlatMap` after `Parallel()` iterates the sequential streams returned by
  its mapper on its own goroutine, one after another. It and `MapMulti` read
  their input at the rate the elements seen so far need to fill a chunk, but
  never more input elements than the elements still requested, like
  `Filter`. If later elements expand into more elements than earlier ones,
  they may evaluate input elements that a later `Limit` does not need.
  As in Java, `MapMulti` collects everything its mapper emits for one
  element before passing it on, so a mapper must not emit endlessly.
- `Limit`, `Skip`, `TakeWhile` and `DropWhile` after `Parallel()` operate on
  the order in which elements *arrive*, like Java's unordered streams.
- A parallel stream can be consumed only once. A second operation panics with
  `"stream has already been operated upon or closed"`.
- `Close()` on a parallel stream that has not been consumed cancels the
  pipeline and stops its goroutines (and, for `FileLines`, closes the file).
- A panic in a function passed to a parallel stream (mapper, predicate,
  accumulator, ...) stops the pipeline, and the terminal operation panics
  again with the same value on the calling goroutine, so it can be
  recovered as with a sequential stream. Only the first panic is kept, and
  the stack trace shows the terminal operation, not the original call site.
  Calling `runtime.Goexit` (or `t.FailNow`) in such a function is not
  supported.

### Sequential / IsParallel

```go
s := gostream.Of(1, 2, 3).Parallel()
_ = s.IsParallel() // true

// Switch back to sequential when a downstream operation must run in
// encounter order.
seq := s.Sequential()
_ = seq.IsParallel() // false
```

### `ReduceWith[U]` — accumulating into a different type

```go
// Total length of all words, computed in parallel.
totalLen := gostream.Of(words...).
    Parallel().
    ReduceWith(
        0, // identity of type int
        func(u int, s string) int { return u + len(s) }, // accumulator
        func(a, b int) int { return a + b },             // combiner
    )
```

### `Collect[R]` — mutable reduction into a container

```go
// Collect elements into a slice (via a *[]int container).
slice := gostream.Of(1, 2, 3, 4, 5).
    Collect(
        func() *[]int { return &[]int{} },
        func(r *[]int, v int) { *r = append(*r, v) },
        func(a, b *[]int) { *a = append(*a, *b...) },
    )
// *slice == [1 2 3 4 5]
```

### `CollectByCollector` — reusable collection strategies

```go
// Join integers as space-separated strings.
joined := gostream.CollectByCollector(
    gostream.Of(1, 2, 3).Map(strconv.Itoa),
    gostream.JoiningCollector(" "),
)
// joined == "1 2 3"
```

For `CollectByCollector` function, following functions as a `Collector` are provided:

- `ToSliceCollector`
- `ToSetCollector`
- `JoiningCollector`
- `MappingCollector`
- `FlatMappingCollector`
- `FilteringCollector`
- `GroupingByCollector`
- `GroupingByToSliceCollector`
- `PartitioningByToSliceCollector`
- `PartitioningByCollector`
- `ToMapCollector`
- `ToUniqueKeysMapCollector`
- `SummarizingInt64Collector`, `SummarizingFloat64Collector`
- `SummingCollector`
- `CountingCollector`
- `ReducingCollector`
- `ReducingToOptionalCollector`
- `MaxByCollector`
- `MinByCollector`
- `AveragingInt64Collector`
- `AveragingFloat64Collector`

### Min / Max and summary statistics

```go
type person struct {
    name string
    age  int
}
people := gostream.Of(person{"alice", 31}, person{"bob", 25}, person{"carol", 31})

oldest := people.Max(func(a, b person) int { return cmp.Compare(a.age, b.age) })
// oldest.Get() == person{"alice", 31} (the first of the maximal elements)

_ = gostream.Max(gostream.Of("pear", "fig")).Get() // "pear"

stats := gostream.CollectByCollector(
    gostream.Of(1.5, 2.25, -0.75),
    gostream.SummarizingFloat64Collector(func(v float64) float64 { return v }))
// stats.Count() == 3, stats.Sum() == 3, stats.Min() == -0.75, stats.Max() == 2.25
```

## `Optional`

Terminal operations that may not produce a value (`Min`, `Max`, `FindFirst`,
`FindAny`, `ReduceToOptional`, ...) return `*Optional[T]`, patterned after
`java.util.Optional`.

- `OptionalOf`, `OptionalEmpty` create an `Optional`.
- `Get`, `IsPresent`, `IsEmpty`, `IfPresent`, `IfPresentOrElse`, `Filter`,
  `Or`, `Stream`, `OrElse`, `OrElseGet` are methods.
- `OptionalMap` and `OptionalFlatMap` are top-level functions.

```go
name := gostream.Of("alice", "bob", "carol").
    Filter(func(s string) bool { return len(s) > 3 }).
    FindFirst().
    Filter(func(s string) bool { return s != "alice" }).
    OrElse("nobody")
// name == "nobody"

n := gostream.OptionalMap(gostream.OptionalOf("42"), func(s string) int {
    v, _ := strconv.Atoi(s)
    return v
})
// n.Get() == 42
```

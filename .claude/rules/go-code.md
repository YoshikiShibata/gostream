---
paths:
  - "**/*.go"
---

# Go code conventions for gostream

- New files start with `// Copyright © <year> Yoshiki Shibata. All rights reserved.` followed by a blank line and
  `package ...`. When you substantially edit an old file, leave its header as it is.
- Code must be `gofmt`-clean. Check with `gofmt -l .`.
- Doc comments on exported identifiers follow the Javadoc wording of the matching `java.util.stream` method
  (e.g. "Filter returns a stream consisting of the elements of this stream that match given predicate."). Comments
  on unexported impl methods explain *why*: goroutine/channel lifetimes, ordering, short-circuiting.
- Public signatures use the `function.*` types (`function.Predicate[T]`, `function.Function[T, R]`, ...), not raw
  `func` types. The exception is where the existing API already uses a raw func (`Sorted(cmp func(a, b T) int)`,
  `MapMulti`'s `emit`).
- Prefer a generic **method** on `Stream[T]` to a new top-level function. Add a top-level function only when the
  op needs a constraint (`comparable`, `cmp.Ordered`, `Number`) or takes more than one stream.
- Use modern Go: range-over-func / `iter.Seq`, `range n` over ints, `slices`, `maps`, `strings.SplitSeq`, `min`/`max`
  builtins. `go fix` for 1.27 has already been applied, so keep the code in that style.
- Return `*Optional[T]` (via `OptionalOf` / `OptionalEmpty`) for "maybe a value" results, as the existing API does.
- Panic messages follow the existing style, e.g. `"stream has already been operated upon or closed"`, or
  `fmt.Sprintf("maxSize must not be negative: %v", maxSize)`.
- Don't add module dependencies without asking the user.

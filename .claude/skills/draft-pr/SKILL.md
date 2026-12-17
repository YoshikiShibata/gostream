---
name: draft-pr
description: Draft commit.txt and pr.txt for gostream in the maintainer's established format (detailed commit message; PR with title, summary table, design notes, per-file changes, test plan checklist) from the current diff. Use when the user asks for a commit message, PR description, or to prepare a PR.
---

# Draft commit.txt and pr.txt

`commit.txt` and `pr.txt` in the repo root are **untracked scratch files**. Overwrite them, but never `git add` them.
Don't commit, push, or open a PR unless the user explicitly asks.

## Gather
- `git status`, `git diff master...HEAD` and `git diff` (staged and unstaged), `git log master..HEAD --oneline`.
- Test evidence: run (or reuse from this session) `go build ./...` and `go test -race -count=1 ./...`. Tick only the
  checklist items that actually ran and passed.
- If the diff changes the design (stages, close protocol, ordering, panics), the test conventions or CI, check that
  `CLAUDE.md` and the files under `.claude/` still match it. No test catches a stale statement there. Fix mismatches in
  the same PR.

## commit.txt format
```
<Imperative summary line, ≤ ~80 chars, e.g. "Make FileLines iter.Seq based so no goroutines run unless Parallel is called">

<1-3 sentence motivation paragraph.>

<Section per change, e.g. "New methods on Stream[T]:" with "- Name(args)" bullets, each followed by an indented
 explanation of the seqStream path and the genericStream path.>

Tests:
- <file> — <what it covers>

README updated ... (if applicable)
```
End the commit message with the attribution line from the current session's system reminder, if any.

## pr.txt format
```
Title: <same as commit summary, or a slightly expanded version>

## Summary
<Paragraph on why. Add a table when several APIs change: | Method | Java version | Purpose |>

## Design notes
**<Topic>.** <How seqStream and genericStream handle it, invariants preserved (no goroutines without Parallel,
close-state propagation), trade-offs.>

## Changes
- `file.go`
  - <bullet per notable change>

## Test plan
- [x] `go build ./...` passes.
- [x] `go test -count=1 -race ./...` passes.
- [x] <specific coverage bullets>
```
End the PR body with the attribution line from the current session's system reminder, if any.

Write in English, match the tone of past PRs (`git log` / merged PR bodies via `gh pr view <n>`), and explain the
*why*, not only the *what*.

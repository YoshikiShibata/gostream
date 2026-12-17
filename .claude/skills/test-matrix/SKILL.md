---
name: test-matrix
description: Run gostream's full verification - gofmt check, go vet, staticcheck, race-enabled tests, and the GOMAXPROCS matrix that run_tests.bash uses - and report results. Use after any code change, before drafting a PR, or when hunting flaky concurrency failures.
---

# Verification matrix

Run from the repo root. Like `run_tests.bash`, this only reports formatting; it never rewrites files.

1. Formatting and static checks:
   ```sh
   gofmt -l .
   go vet ./...
   go build ./...
   GOTOOLCHAIN=go1.27.5 go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
   ```
   CI enforces staticcheck, but `run_tests.bash` doesn't run it. The first run downloads the module and toolchain; if
   that fails (e.g. offline), report the step as not run.

   If `gofmt -l` lists files, show them. Run `gofmt -w` on them only if the user asked for fixes or you are already
   editing those files.

2. Default race run (CI runs the same command with `GOMAXPROCS=1` and `GOMAXPROCS=4`):
   ```sh
   go test -race -count=1 ./...
   ```

3. GOMAXPROCS matrix (`goMaxProcs` is read at package init, so each value needs its own process):
   ```sh
   for p in 1 4 16 64 256; do echo "GOMAXPROCS=$p"; GOMAXPROCS=$p go test -race -count=1 . || break; done
   ```
   For a full run equivalent to `run_tests.bash`, use `1 4 8 16 32 64 128 256`.

4. Flaky hunting (only when a failure is intermittent or the user asks):
   ```sh
   GOMAXPROCS=<p> go test -race -count=20 -run '<TestName>' .
   ```

## Reporting
- Give a short table: step / GOMAXPROCS → pass/fail.
- For failures, quote the relevant output (test name, panic or race report, goroutine stack top) and don't
  summarise it away. Never claim a pass for a step you didn't run.
- Delete stray build artifacts you created (e.g. a `*.test` binary from `-c`). Leave the pre-existing
  `gostream.test` alone.

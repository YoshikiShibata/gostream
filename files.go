// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"bufio"
	"fmt"
	"os"
	"sync"
)

// maxLineLength is the maximum length in bytes of a single line read by
// FileLines. It is far above bufio.Scanner's default 64 KiB limit, so that
// ordinary long lines are supported, while still bounding the memory used
// for one line of an unexpected (e.g. binary) file.
const maxLineLength = 1 << 20

// FileLines returns a sequential Stream of the lines of the specified file.
// The returned error reports only a failure to open the file. Because the
// lines are read lazily by the terminal operation, an error that occurs
// while reading (for example, an I/O error, or bufio.ErrTooLong for a line
// longer than 1 MiB) causes the terminal operation to panic with an error
// wrapping the cause, in the same way that Java's Files.lines throws
// UncheckedIOException.
//
// The file is closed when the stream has been fully consumed, when a
// short-circuiting operation stops the iteration, or when Close is called
// on the stream. The returned stream can be traversed only once; a closed
// or already traversed stream yields no elements.
func FileLines(filepath string) (Stream[string], error) {
	f, err := os.Open(filepath)
	if err != nil {
		return Stream[string]{}, err
	}

	input := bufio.NewScanner(f)
	input.Split(bufio.ScanLines)
	input.Buffer(make([]byte, 0, bufio.MaxScanTokenSize), maxLineLength)

	// After Parallel, the lines are read by a pipeline goroutine while
	// Close may be called from the user's goroutine, so the state shared
	// by the iteration and the close handler is guarded by mu.
	var (
		mu      sync.Mutex
		started bool // the iteration has begun; it closes f itself
		closed  bool // Close was called before the iteration began
	)
	return Stream[string]{
		impl: &seqStream[string]{
			seq: func(yield func(string) bool) {
				mu.Lock()
				if started || closed {
					mu.Unlock()
					return
				}
				started = true
				mu.Unlock()

				defer f.Close()
				for input.Scan() {
					if !yield(input.Text()) {
						return
					}
				}
				if err := input.Err(); err != nil {
					panic(fmt.Errorf("gostream: reading %s: %w", filepath, err))
				}
			},
		},
		close: &closeState{handlers: []func(){func() {
			mu.Lock()
			defer mu.Unlock()
			closed = true
			if !started {
				f.Close()
			}
			// Otherwise the iteration closes f when it stops: on a
			// parallel stream, Stream.Close cancels the pipeline right
			// after running this handler.
		}}},
	}, nil
}

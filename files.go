// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

import (
	"bufio"
	"fmt"
	"os"
)

// FileLines returns a sequential Stream of the lines of the specified file.
// The returned error reports only a failure to open the file. Because the
// lines are read lazily by the terminal operation, an error that occurs
// while reading (for example, bufio.ErrTooLong or an I/O error) causes the
// terminal operation to panic with an error wrapping the cause, in the same
// way that Java's Files.lines throws UncheckedIOException.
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

	consumed := false
	return Stream[string]{
		impl: &seqStream[string]{
			seq: func(yield func(string) bool) {
				if consumed {
					return
				}
				consumed = true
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
			consumed = true
			f.Close()
		}}},
	}, nil
}

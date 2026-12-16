// Copyright © 2020 Yoshiki Shibata. All rights reserved.

package gostream

// Identity is a function that always returns its input argument.
func Identity[T any](t T) T {
	return t
}

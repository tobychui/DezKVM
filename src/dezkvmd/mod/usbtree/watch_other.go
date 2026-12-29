//go:build !linux

package usbtree

import (
	"context"
	"errors"
	"os"
)

// Watch is only available on Linux.
func Watch(context.Context, func()) error { return errors.New("only available on Linux") }

// WatchKernelLog is only available on Linux.
func WatchKernelLog(context.Context, *os.File, func(string)) {}

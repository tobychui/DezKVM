//go:build !linux

package upload

import (
	"errors"
	"os"
)

// dezkvmd runs on Linux only. This lets the tests run elsewhere.

var errFull = errors.New("full")

func isFull(err error) bool { return errors.Is(err, errFull) }

func reserve(f *os.File, size int64) error {
	if size > 64<<30 {
		return errFull
	}
	return f.Truncate(size)
}

func flush(f *os.File, _, length int64, written func(int64)) error {
	err := f.Sync()
	if err == nil && length > ChunkSize {
		written(length)
	}
	return err
}

func forget(*os.File, int64, int64) {}

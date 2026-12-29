//go:build !linux

package filecopy

import (
	"errors"
	"os"
)

// dezkvmd runs on Linux only. This lets the tests run elsewhere.
func systemVolume(string) (volume, error) {
	return volume{free: 1 << 40, block: 4096, windows: true}, nil
}

func isFull(err error) bool { return errors.Is(err, errFull) }

var errFull = errors.New("full")

func flushAll(...*os.Root) error { return nil }

func openUncached(root *os.Root, name string) (*os.File, error) { return root.Open(name) }

type steady struct{}

func newSteady(*os.File) steady { return steady{} }

func (steady) wrote(int64) error { return nil }

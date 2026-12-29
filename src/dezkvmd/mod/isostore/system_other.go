//go:build !linux

package isostore

// dezkvmd runs on Linux only. This lets the tests run elsewhere.

func diskSpace(string) (free, total int64, err error) { return 64 << 30, 128 << 30, nil }

func syncFolder(string) error { return nil }

package upload

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func isFull(err error) bool { return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) }

// reserve takes the space for a file.
func reserve(f *os.File, size int64) error {
	err := unix.Fallocate(int(f.Fd()), 0, 0, max(size, 1))
	if isFull(err) {
		return err
	}
	return nil // not every file system can do it, the upload works without
}

// flush returns when the data is on the disk, and takes it out of the memory.
// A slow drive needs many seconds for it, so it calls written on the way, unless
// it is a single chunk.
func flush(f *os.File, start, length int64, written func(int64)) error {
	for at := int64(0); at < length && length > ChunkSize; at += ChunkSize {
		n := min(ChunkSize, length-at)
		err := unix.SyncFileRange(int(f.Fd()), start+at, n, unix.SYNC_FILE_RANGE_WRITE|unix.SYNC_FILE_RANGE_WAIT_AFTER)
		if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) {
			break // not here, Fdatasync does it all
		}
		if err != nil {
			return err // Fdatasync would not tell it again
		}
		written(at + n)
	}
	// The size of the file and where its data is
	if err := unix.Fdatasync(int(f.Fd())); err != nil {
		return err
	}
	forget(f, start, length)
	return nil
}

// forget makes the next read come from the disk.
func forget(f *os.File, start, length int64) {
	_ = unix.Fadvise(int(f.Fd()), start, length, unix.FADV_DONTNEED)
}

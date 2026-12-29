package filecopy

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// systemVolume asks the kernel about the file system of a folder.
func systemVolume(folder string) (volume, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(folder, &s); err != nil {
		return volume{}, err
	}
	v := volume{free: int64(s.Bavail) * int64(s.Bsize), block: max(int64(s.Bsize), 512)}
	switch uint32(s.Type) {
	case 0x4d44: // FAT
		v.maxFile, v.windows = 1<<32-1, true
	case 0x2011bab0, 0x7366746e, 0x5346544e, 0x65735546: // exFAT, NTFS twice, and a FUSE driver of one of them
		v.windows = true
	}
	return v, nil
}

func isFull(err error) bool { return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) }

// flushAll writes everything to the drives that is still in memory.
func flushAll(roots ...*os.Root) error {
	for _, root := range roots {
		f, err := root.Open(".")
		if err != nil {
			return err
		}
		err = unix.Syncfs(int(f.Fd()))
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// openUncached opens a file so that it is read from the drive and not from
// memory.
func openUncached(root *os.Root, name string) (*os.File, error) {
	if f, err := root.OpenFile(name, os.O_RDONLY|unix.O_DIRECT, 0); err == nil {
		return f, nil
	}
	// Not every file system can do that
	f, err := root.Open(name)
	if err == nil {
		_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
	}
	return f, err
}

// steady writes to the drive all the time. Otherwise the kernel collects
// hundreds of megabytes and the progress says nothing.
type steady struct {
	file              *os.File
	written, started  int64
	waited, chunkSize int64
}

func newSteady(f *os.File) *steady { return &steady{file: f, chunkSize: 8 << 20} }

func (s *steady) wrote(n int64) error {
	if s.written += n; s.written-s.started < s.chunkSize {
		return nil
	}
	fd := int(s.file.Fd())
	if err := unix.SyncFileRange(fd, s.started, s.written-s.started, unix.SYNC_FILE_RANGE_WRITE); err != nil {
		return ignoreUnsupported(err)
	}
	if s.started > s.waited { // the part before has to be done by now
		all := unix.SYNC_FILE_RANGE_WAIT_BEFORE | unix.SYNC_FILE_RANGE_WRITE | unix.SYNC_FILE_RANGE_WAIT_AFTER
		if err := unix.SyncFileRange(fd, s.waited, s.started-s.waited, all); err != nil {
			return ignoreUnsupported(err)
		}
		_ = unix.Fadvise(fd, s.waited, s.started-s.waited, unix.FADV_DONTNEED)
		s.waited = s.started
	}
	s.started = s.written
	return nil
}

func ignoreUnsupported(err error) error {
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.ESPIPE) || errors.Is(err, unix.ENOTSUP) {
		return nil
	}
	return err
}

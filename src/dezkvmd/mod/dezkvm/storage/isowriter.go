package storage

/*
	isowriter.go

	Writes ISO / raw disk images to a block device using only the Go standard
	library (no dd, no CGO).

	The device is written with O_DIRECT so the data bypasses the kernel page
	cache and physically reaches the USB stick (the same technique used by
	`dd oflag=direct` and balenaEtcher).  This avoids page-cache aliasing
	between the whole-disk node and partition nodes.  After writing, the
	written range is read back (also with O_DIRECT) and its SHA-256 checksum
	is compared against the source data, so a flash is only reported as
	successful when the bytes on the stick provably match the image.

	Images of Windows do not start from a USB drive when they are copied like
	that. mod/winusb puts their files on the drive instead.
*/

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"

	"golang.org/x/sys/unix"
	"imuslab.com/dezkvm/dezkvmd/mod/winusb"
)

// isoWriteBufferSize is the copy buffer size (4 MiB).
const isoWriteBufferSize = 4 * 1024 * 1024

// diskSectorAlign is the alignment used for O_DIRECT buffers and I/O lengths.
// 4096 satisfies both 512-byte and 4K-sector devices.
const diskSectorAlign = 4096

// Progress hears how far an image is written.
type Progress interface {
	Step(step, item string)
	Wrote(n int64)
	Checked(n int64)
}

// roundUpToAlign rounds n up to the next multiple of diskSectorAlign.
func roundUpToAlign(n int) int {
	if n%diskSectorAlign == 0 {
		return n
	}
	return n + diskSectorAlign - n%diskSectorAlign
}

// OpenDisk opens an unmounted disk for WriteImage. It refuses one that is in
// use. Linux block devices always support O_DIRECT, the fallback is for files
// on filesystems without it (e.g. tmpfs in unit tests).
func OpenDisk(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|unix.O_EXCL|unix.O_DIRECT, 0)
	if errors.Is(err, unix.EINVAL) {
		f, err = os.OpenFile(path, os.O_RDWR|unix.O_EXCL, 0)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot open device %s for writing: %w", path, err)
	}
	return f, nil
}

// isDirect reports whether f was opened with O_DIRECT.
func isDirect(f *os.File) bool {
	raw, err := f.SyscallConn()
	if err != nil {
		return false
	}
	flags := 0
	raw.Control(func(fd uintptr) { flags, err = unix.FcntlInt(fd, unix.F_GETFL, 0) })
	return err == nil && flags&unix.O_DIRECT != 0
}

// WriteImage writes an image to a disk opened with OpenDisk, reads it back and
// compares it. src is read once. The answer tells how it was written.
func WriteImage(ctx context.Context, dev *os.File, src io.Reader, progress Progress) (winusb.Kind, error) {
	windows, src, err := winusb.Open(src)
	if err != nil {
		return "", err // nothing was written
	}
	if windows != nil {
		return winusb.Windows, writeWindows(ctx, dev, windows, progress)
	}
	srcHash := sha256.New()
	progress.Step("writing", "")
	written, err := writePhase(ctx, dev, src, srcHash, progress)
	if err != nil {
		return winusb.Raw, err
	}
	if written == 0 {
		return winusb.Raw, errors.New("the image is empty")
	}
	progress.Step("checking", "")
	return winusb.Raw, verifyPhase(ctx, dev, written, srcHash, progress)
}

func writeWindows(ctx context.Context, dev *os.File, image *winusb.Image, progress Progress) error {
	size, err := dev.Seek(0, io.SeekEnd)
	if err != nil {
		return fmt.Errorf("cannot find out the size of the USB drive: %w", err)
	}
	if sector, err := unix.IoctlGetInt(int(dev.Fd()), unix.BLKSSZGET); err == nil && sector != 512 {
		return fmt.Errorf("Windows cannot be written to this drive, because it has sectors of %d bytes", sector)
	}
	return image.Write(ctx, dev, size, progress)
}

// writePhase copies src to the device, hashing the source data on the fly.
func writePhase(ctx context.Context, dev *os.File, src io.Reader, srcHash hash.Hash, progress Progress) (written int64, err error) {
	directIO, diskPath := isDirect(dev), dev.Name()
	buf := winusb.AlignedBuffer(isoWriteBufferSize)
	for {
		n, readErr := io.ReadFull(src, buf)
		if ctx.Err() != nil {
			return written, context.Cause(ctx)
		}
		if n > 0 {
			srcHash.Write(buf[:n])

			// O_DIRECT requires the I/O length to be sector aligned.  The
			// final chunk of an image may be unaligned: pad it with zeros up
			// to the next sector boundary.  The padding lands in the unused
			// region past the image (the image is validated to fit the disk,
			// and disks are always whole multiples of the sector size).
			writeLen := n
			if directIO && n%diskSectorAlign != 0 {
				writeLen = roundUpToAlign(n)
				clear(buf[n:writeLen])
			}
			if _, writeErr := dev.Write(buf[:writeLen]); writeErr != nil {
				return written, fmt.Errorf("write to %s failed after %d bytes: %w", diskPath, written, writeErr)
			}
			written += int64(n)
			progress.Wrote(int64(n))
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			return written, fmt.Errorf("read from image source failed: %w", readErr)
		}
	}

	// Flush the device write cache so all data is physically on the stick.
	progress.Step("flushing", "")
	if err := dev.Sync(); err != nil {
		return written, fmt.Errorf("final sync of %s failed: %w", diskPath, err)
	}
	return written, nil
}

// verifyPhase reads the written range back from the device (bypassing the
// page cache) and compares its SHA-256 checksum against the source data.
func verifyPhase(ctx context.Context, dev *os.File, written int64, srcHash hash.Hash, progress Progress) error {
	diskPath := dev.Name()
	if _, err := dev.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("cannot read %s back: %w", diskPath, err)
	}
	readHash := sha256.New()
	buf := winusb.AlignedBuffer(isoWriteBufferSize)
	for remaining := written; remaining > 0; {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		// Read a full aligned chunk; only hash the bytes that belong to the image.
		want := int64(len(buf))
		if remaining < want {
			want = int64(roundUpToAlign(int(remaining)))
		}
		n, readErr := io.ReadFull(dev, buf[:want])
		if n > 0 {
			useful := min(int64(n), remaining)
			readHash.Write(buf[:useful])
			remaining -= useful
			progress.Checked(useful)
		}
		if readErr != nil && remaining > 0 {
			return fmt.Errorf("read-back from %s failed with %d bytes left to verify: %w", diskPath, remaining, readErr)
		}
	}
	if srcSum, devSum := srcHash.Sum(nil), readHash.Sum(nil); !bytes.Equal(srcSum, devSum) {
		return fmt.Errorf("verification failed: data on %s does not match the image (source sha256 %x, device sha256 %x)",
			diskPath, srcSum, devSum)
	}
	return nil
}

package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"imuslab.com/dezkvm/dezkvmd/mod/winusb"
)

type counter struct {
	steps            []string
	written, checked int64
}

func (c *counter) Step(step, _ string) { c.steps = append(c.steps, step) }
func (c *counter) Wrote(n int64)       { c.written += n }
func (c *counter) Checked(n int64)     { c.checked += n }

func openTestDisk(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := OpenDisk(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// writeTestImage writes an image to a regular file
// standing in for the block device and returns the resulting device content.
func writeTestImage(t *testing.T, imageSize int, deviceSize int) ([]byte, []byte) {
	t.Helper()
	dir := t.TempDir()

	image := make([]byte, imageSize)
	if _, err := rand.Read(image); err != nil {
		t.Fatal(err)
	}

	devicePath := filepath.Join(dir, "device.bin")
	if err := os.WriteFile(devicePath, bytes.Repeat([]byte{0xEE}, deviceSize), 0644); err != nil {
		t.Fatal(err)
	}

	progress := &counter{}
	if kind, err := WriteImage(context.Background(), openTestDisk(t, devicePath), bytes.NewReader(image), progress); err != nil || kind != winusb.Raw {
		t.Fatalf("WriteImage failed: %s %v", kind, err)
	}
	if progress.written != int64(imageSize) || progress.checked != int64(imageSize) || len(progress.steps) != 3 {
		t.Fatalf("expected %d bytes written and checked, got %+v", imageSize, progress)
	}

	device, err := os.ReadFile(devicePath)
	if err != nil {
		t.Fatal(err)
	}
	return image, device
}

// TestWriteImageAligned writes an image whose size is an exact multiple of the
// sector alignment (like a real ISO) and checks the device content matches.
func TestWriteImageAligned(t *testing.T) {
	imageSize := 6 * 1024 * 1024 // spans two copy buffers, aligned
	image, device := writeTestImage(t, imageSize, imageSize+64*1024)
	if !bytes.Equal(device[:imageSize], image) {
		t.Fatal("device content does not match the image")
	}
	// Bytes past the image must be untouched.
	for i := imageSize; i < len(device); i++ {
		if device[i] != 0xEE {
			t.Fatalf("byte %d past the image was modified", i)
		}
	}
}

// TestWriteImageUnalignedTail writes an image with a tail that is not sector
// aligned; the tail must arrive intact and padding must stay within one sector.
func TestWriteImageUnalignedTail(t *testing.T) {
	imageSize := 5*1024*1024 + 1234
	image, device := writeTestImage(t, imageSize, imageSize+64*1024)
	if !bytes.Equal(device[:imageSize], image) {
		t.Fatal("device content does not match the image")
	}
	// With O_DIRECT the remainder of the final sector is zero-padded; with the
	// buffered fallback (filesystems without O_DIRECT support, e.g. tmpfs) the
	// tail is written exactly and the old content stays. Both are valid.
	padEnd := roundUpToAlign(imageSize)
	for i := imageSize; i < padEnd; i++ {
		if device[i] != 0 && device[i] != 0xEE {
			t.Fatalf("byte %d in the padding region has unexpected value 0x%02X", i, device[i])
		}
	}
	for i := padEnd; i < len(device); i++ {
		if device[i] != 0xEE {
			t.Fatalf("byte %d past the padded image was modified", i)
		}
	}
}

// TestWriteImageSmall writes an image smaller than one copy buffer.
func TestWriteImageSmall(t *testing.T) {
	imageSize := 4096 + 42
	image, device := writeTestImage(t, imageSize, 1024*1024)
	if !bytes.Equal(device[:imageSize], image) {
		t.Fatal("device content does not match the image")
	}
}

// TestWriteImageCancel stops in the middle.
func TestWriteImageCancel(t *testing.T) {
	devicePath := filepath.Join(t.TempDir(), "device.bin")
	if err := os.WriteFile(devicePath, nil, 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	stop := errors.New("stop")
	endless := readerFunc(func(p []byte) (int, error) { return len(p), nil })
	progress := &cancelAfter{cancel: func() { cancel(stop) }}
	if _, err := WriteImage(ctx, openTestDisk(t, devicePath), endless, progress); !errors.Is(err, stop) || progress.written != 3*isoWriteBufferSize {
		t.Errorf("%v after %d bytes", err, progress.written)
	}
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

type cancelAfter struct {
	counter
	cancel func()
}

func (c *cancelAfter) Wrote(n int64) {
	if c.counter.Wrote(n); c.written == 3*isoWriteBufferSize {
		c.cancel()
	}
}

// TestVerifyDetectsCorruption runs the verify phase against a device whose
// content differs from the source hash by one byte and expects it to fail.
func TestVerifyDetectsCorruption(t *testing.T) {
	dir := t.TempDir()
	imageSize := 2 * 1024 * 1024
	image := make([]byte, imageSize)
	if _, err := rand.Read(image); err != nil {
		t.Fatal(err)
	}

	// The device carries a corrupted copy of the image (one byte flipped).
	corrupted := append([]byte(nil), image...)
	corrupted[imageSize/2] ^= 0xFF
	devicePath := filepath.Join(dir, "device.bin")
	if err := os.WriteFile(devicePath, corrupted, 0644); err != nil {
		t.Fatal(err)
	}

	srcHash := sha256.New()
	srcHash.Write(image)
	if err := verifyPhase(context.Background(), openTestDisk(t, devicePath), int64(imageSize), srcHash, &counter{}); err == nil {
		t.Fatal("expected verification to detect the corrupted byte")
	}
}

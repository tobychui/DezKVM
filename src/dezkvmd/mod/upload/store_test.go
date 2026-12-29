package upload

import (
	"context"
	"crypto/sha256"
	"os"
	"testing"
	"time"
)

// Files that come together must not reach the disk mixed with each other.
func TestOneFileAtATimeToTheDisk(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := OpenStore(root, StoreOptions{
		Folder: "uploads", Disk: "the disk",
		Check: func(*Info, int64) error { return nil },
	})
	defer s.Close(ErrAway)
	data := make([]byte, 2*ChunkSize)
	target, _, release, err := s.Open("toby")(context.Background(), Start{ID: "0123456789", Name: "a.bin", Size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	defer release(false)
	for n := range 2 {
		chunk := data[n*ChunkSize : (n+1)*ChunkSize]
		if err := target.Write(n, chunk, sha256.Sum256(chunk)); err != nil {
			t.Fatal(err)
		}
	}

	s.disk.Lock() // another file is on its way to the disk
	var progress []int64
	over := make(chan error, 1)
	go func() { over <- target.Flush(func(done int64) { progress = append(progress, done) }) }()
	select {
	case <-over:
		t.Error("it did not wait for the other file")
	case <-time.After(100 * time.Millisecond):
	}
	s.disk.Unlock()
	if err := <-over; err != nil {
		t.Fatal(err)
	}
	if len(progress) == 0 || progress[len(progress)-1] != int64(len(data)) {
		t.Errorf("progress is %v, want it to end with %d", progress, len(data))
	}
	if have := s.List()[0].Have; have != int64(len(data)) {
		t.Errorf("%d bytes are safe", have)
	}
}

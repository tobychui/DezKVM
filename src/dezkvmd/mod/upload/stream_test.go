package upload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// reader is the work that uses a stream.
func reader(s *Stream, limit int64) <-chan []byte {
	got := make(chan []byte, 1)
	s.Follow(func() error {
		data, err := io.ReadAll(io.LimitReader(s, limit))
		s.Close()
		got <- data
		if err == nil && int64(len(data)) == limit && limit < s.size {
			err = errors.New("the drive is full")
		}
		return err
	})
	return got
}

func TestStreamGoesOn(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 300_000) // three chunks
	s := NewStream("x.iso", int64(len(data)))
	got := reader(s, 1<<30)
	send := func(ctx context.Context, n int) error {
		if have := s.State().Have; have != n {
			t.Fatalf("%d chunks, want %d", have, n)
		}
		return s.Write(n, data[n*ChunkSize:n*ChunkSize+ChunkLen(s.size, n)], [sha256.Size]byte{})
	}
	first, release := s.Connect(context.Background())
	if err := send(first, 0); err != nil {
		t.Fatal(err)
	}
	go func() { // it ends as soon as another connection wants to go on
		<-first.Done()
		release(true)
	}()
	second, release := s.Connect(context.Background())
	if context.Cause(first) != ErrMoved {
		t.Error(context.Cause(first))
	}
	defer release(true)
	if s.Begin(0) == nil || s.Begin(1) != nil {
		t.Error("a stream cannot start again")
	}
	if _, err := s.Finish(second, "", nil); !errors.Is(err, ErrAgain) {
		t.Errorf("not complete: %v", err)
	}
	for n := 1; n < 3; n++ {
		if err := send(second, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Write(3, []byte("more"), [sha256.Size]byte{}); err == nil {
		t.Error("more than the size was accepted")
	}
	if r, err := s.Finish(second, "", func(int64) {}); err != nil || r.Name != "x.iso" {
		t.Errorf("%+v, %v", r, err)
	}
	if !bytes.Equal(<-got, data) || s.State().Done == nil {
		t.Error("the data is different")
	}
}

func TestStreamProblems(t *testing.T) {
	full := NewStream("x.iso", 5*ChunkSize)
	reader(full, ChunkSize)
	_, release := full.Connect(context.Background())
	defer release(true)
	chunk := make([]byte, ChunkSize)
	_ = full.Write(0, chunk, [sha256.Size]byte{})
	if err := full.Write(1, chunk, [sha256.Size]byte{}); err == nil || !strings.Contains(err.Error(), "full") {
		t.Errorf("the reason is lost: %v", err)
	}

	defer func(before time.Duration) { patience = before }(patience)
	patience = 20 * time.Millisecond
	lost := NewStream("x.iso", 5*ChunkSize)
	reader(lost, 1<<30)
	_, release = lost.Connect(context.Background())
	time.Sleep(3 * patience)
	if over, _ := lost.Over(); over {
		t.Error("it ended although the page is there")
	}
	release(true)
	select {
	case <-lost.over:
		if _, err := lost.Over(); err == nil || !strings.Contains(err.Error(), "connection") {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it waits forever for a page that is gone")
	}
}

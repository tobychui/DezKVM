package upload

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// patience is how long a Stream waits for a page that lost its connection.
var patience = 2 * time.Minute

// Stream is a Target whose data goes straight to a reader and is not stored.
// The reader waits while the page is away for a moment.
type Stream struct {
	Slot
	name string
	size int64
	r    *io.PipeReader
	w    *io.PipeWriter

	mu   sync.Mutex
	have int
	away *time.Timer
	wait func() error  // returns when the reader has everything
	over chan struct{} // closed after that
	err  error
}

// NewStream returns a stream for a file of this size.
func NewStream(name string, size int64) *Stream {
	s := &Stream{name: name, size: size, over: make(chan struct{})}
	s.r, s.w = io.Pipe()
	return s
}

// Read is for whoever uses the data.
func (s *Stream) Read(p []byte) (int, error) { return s.r.Read(p) }

// Close tells the page that nobody reads any more.
func (s *Stream) Close() { s.r.CloseWithError(errors.New("nobody reads the data any more")) }

// Follow says how to wait for the end of the work that reads the stream.
func (s *Stream) Follow(wait func() error) {
	go func() {
		s.err = wait()
		close(s.over)
	}()
}

// Over reports whether the work has ended, and how.
func (s *Stream) Over() (bool, error) {
	select {
	case <-s.over:
		return true, s.err
	default:
		return false, nil
	}
}

// Connect gives the stream to a connection.
func (s *Stream) Connect(ctx context.Context) (context.Context, func(back bool)) {
	ctx, release := s.Take(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.away != nil {
		s.away.Stop()
	}
	return ctx, func(bool) { // it cannot be paused, so the page always comes back
		s.mu.Lock()
		s.away = time.AfterFunc(patience, func() {
			s.w.CloseWithError(errors.New("the connection to the browser was lost"))
		})
		s.mu.Unlock()
		release()
	}
}

func (s *Stream) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := State{Have: s.have}
	if over, err := s.Over(); over && err == nil {
		state.Done = &Result{Name: s.name}
	}
	return state
}

func (s *Stream) Begin(n int) error {
	if n != s.State().Have {
		return errors.New("this upload cannot go on, start it again")
	}
	return nil
}

func (s *Stream) Write(n int, data []byte, _ [sha256.Size]byte) error {
	if n >= Chunks(s.size) || len(data) != ChunkLen(s.size, n) {
		return errors.New("the file does not have the size that was announced")
	}
	if _, err := s.w.Write(data); err != nil {
		<-s.over
		if s.err != nil {
			err = s.err
		}
		return err
	}
	s.mu.Lock()
	s.have = n + 1
	s.mu.Unlock()
	return nil
}

func (s *Stream) Flush(func(int64)) error { return nil }

// Finish waits until the reader is done with the data.
func (s *Stream) Finish(ctx context.Context, _ string, checked func(int64)) (Result, error) {
	if have := s.State().Have; have != Chunks(s.size) {
		return Result{}, fmt.Errorf("%w: %d chunks are missing", ErrAgain, Chunks(s.size)-have)
	}
	s.w.Close()
	tick := time.NewTicker(checkInterval)
	defer tick.Stop()
	for {
		select {
		case <-s.over:
			return Result{Name: s.name}, s.err
		case <-ctx.Done():
			return Result{}, context.Cause(ctx)
		case <-tick.C:
			checked(0) // the work tells its progress itself
		}
	}
}

package upload

import (
	"context"
	"sync"
)

// Slot lets the newest connection go on with an upload. The one before may
// belong to a page that is gone without a word, so it is ended first.
type Slot struct {
	mu   sync.Mutex
	end  context.CancelCauseFunc
	over chan struct{} // closed when the current connection is over
}

// Take ends the current connection and waits for it. release has to be called
// once.
func (s *Slot) Take(parent context.Context) (ctx context.Context, release func()) {
	ctx, end := context.WithCancelCause(parent)
	over := make(chan struct{})
	s.mu.Lock()
	before, endBefore := s.over, s.end
	s.over, s.end = over, end
	s.mu.Unlock()
	if before != nil {
		endBefore(ErrMoved)
		<-before
	}
	return ctx, func() {
		end(nil)
		close(over)
	}
}

// Busy reports whether a connection has the upload.
func (s *Slot) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busyLocked()
}

func (s *Slot) busyLocked() bool {
	if s.over == nil {
		return false
	}
	select {
	case <-s.over:
		return false
	default:
		return true
	}
}

// Stop ends the current connection with a reason and waits for it.
func (s *Slot) Stop(cause error) {
	s.mu.Lock()
	over, end := s.over, s.end
	s.mu.Unlock()
	if over != nil {
		end(cause)
		<-over
	}
}

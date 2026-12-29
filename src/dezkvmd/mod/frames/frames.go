// Package frames hands the pictures of a capture card to everybody who wants
// them. Each one gets the newest picture whenever it is ready for it, so a slow
// one holds up nobody.
package frames

import (
	"context"
	"sync"
	"time"
)

// Frame is one picture. It must not be changed.
type Frame struct {
	JPEG []byte
	At   time.Time
}

// Board shows the newest picture. The zero value is ready to use.
type Board struct {
	mu   sync.Mutex
	last *Frame
	next chan struct{} // closed when there is a newer one, nil while nobody waits
}

// Show puts up a new picture, or takes the old one down with nil.
func (b *Board) Show(jpeg []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last = nil
	if jpeg == nil {
		return
	}
	b.last = &Frame{JPEG: jpeg, At: time.Now()}
	if b.next != nil {
		close(b.next)
		b.next = nil
	}
}

// Last returns the newest picture, nil if there is none.
func (b *Board) Last() *Frame {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.last
}

// Next waits for a picture other than the given one.
func (b *Board) Next(ctx context.Context, than *Frame) (*Frame, error) {
	for {
		b.mu.Lock()
		if b.last != nil && b.last != than {
			defer b.mu.Unlock()
			return b.last, nil
		}
		if b.next == nil {
			b.next = make(chan struct{})
		}
		next := b.next
		b.mu.Unlock()
		select {
		case <-next:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
}

// Fresh returns a picture that is at most that old, and waits for it if
// necessary.
func (b *Board) Fresh(ctx context.Context, age time.Duration) (*Frame, error) {
	last := b.Last()
	if last != nil && time.Since(last.At) <= age {
		return last, nil
	}
	return b.Next(ctx, last)
}

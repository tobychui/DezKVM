package frames

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestEverybodyGetsTheNewest(t *testing.T) {
	var b Board
	if b.Last() != nil {
		t.Fatal("a picture out of nothing")
	}
	var ready, done sync.WaitGroup
	for range 5 {
		ready.Add(1)
		done.Go(func() {
			ready.Done()
			f, err := b.Next(t.Context(), nil)
			for want := byte(1); err == nil && f.JPEG[0] < 100; f, err = b.Next(t.Context(), f) {
				if f.JPEG[0] < want {
					t.Errorf("picture %d after %d", f.JPEG[0], want-1)
				}
				want = f.JPEG[0] + 1
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	ready.Wait()
	for n := byte(1); n <= 100; n++ {
		b.Show([]byte{n})
	}
	done.Wait()
}

func TestWaiting(t *testing.T) {
	var b Board
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	b.Show([]byte{1})
	first := b.Last()
	if f, err := b.Fresh(ctx, time.Second); err != nil || f != first {
		t.Fatalf("the picture is new enough: %v %v", f, err)
	}
	b.Show(nil) // the capture card is away
	if f, err := b.Next(ctx, first); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, %v", f, err)
	}
}

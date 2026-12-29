package upload

/*
	receive.go - uploads in ordinary requests, for scripts

	A script sends a file in one request, or in parts if a proxy limits the
	size of a request. A part starts where the one before has ended.
*/

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"
)

// GapError refuses a part that does not fit to what is here.
type GapError struct{ Have int64 }

func (e GapError) Error() string {
	return fmt.Sprintf("the part does not fit, go on at byte %d", e.Have)
}

// ErrCut is returned when the request ended before all of its bytes were here.
// What has arrived is kept.
var ErrCut = errors.New("the connection was lost during the upload")

// ErrTooLong is returned when more came than the size that was announced.
var ErrTooLong = errors.New("this is more than the size that was announced")

// Receive takes a part of an upload that starts at byte from. stop has to end
// reading from body, it is called when the disk is taken away. have is how
// much of the file is safe now, the next part starts there.
func Receive(ctx context.Context, open Open, start Start, from int64, body io.Reader, stop func()) (have int64, err error) {
	t, ctx, release, err := open(ctx, start)
	if err != nil {
		return 0, err
	}
	defer func() { release(err == nil || errors.Is(err, ErrCut)) }() // the script goes on
	defer context.AfterFunc(ctx, stop)()
	state := t.State()
	if state.Done != nil {
		return start.Size, nil
	}
	next := state.Have
	size := func() int64 { return min(int64(next)*ChunkSize, start.Size) }
	if from != size() && (from < 0 || from%ChunkSize != 0 || from > size()) {
		return size(), GapError{size()}
	}
	if next = int((from + ChunkSize - 1) / ChunkSize); next != state.Have {
		if err := t.Begin(next); err != nil {
			return 0, err
		}
	}

	buffer := make([]byte, min(ChunkSize, max(start.Size, 1)))
	quiet := func(int64) {}
	for pending := 0; ; {
		rest := start.Size - size()
		if rest == 0 {
			if n, _ := io.ReadFull(body, buffer[:1]); n > 0 {
				err = ErrTooLong
			}
		}
		n, readErr := 0, io.EOF
		if rest > 0 {
			n, readErr = io.ReadFull(body, buffer[:min(rest, ChunkSize)])
		}
		if readErr == nil {
			data := buffer[:n]
			if err = t.Write(next, data, sha256.Sum256(data)); err == nil {
				next++
				pending += n
			}
		}
		over := readErr != nil || err != nil || ctx.Err() != nil
		if pending >= flushBytes || over {
			if flushErr := t.Flush(quiet); flushErr != nil {
				return 0, errors.Join(context.Cause(ctx), flushErr)
			}
			pending = 0
		}
		switch {
		case !over:
			continue
		case ctx.Err() != nil:
			return size(), context.Cause(ctx)
		case err != nil:
			return size(), err
		case readErr != io.EOF && readErr != io.ErrUnexpectedEOF:
			return size(), fmt.Errorf("%w: %v", ErrCut, readErr)
		}
		return size(), nil // what is left of a chunk comes again
	}
}

// Finish checks an upload that is complete and puts the file into its place.
// If that takes longer than most (0 for no limit), there is no result yet and
// it goes on with the next call.
func Finish(ctx context.Context, open Open, start Start, most time.Duration) (result *Result, err error) {
	t, ctx, release, err := open(ctx, start)
	if err != nil {
		return nil, err
	}
	defer func() { release(err == nil && result == nil) }()
	state := t.State()
	if state.Done != nil {
		return state.Done, nil
	}
	within := ctx
	if most > 0 {
		var cancel context.CancelFunc
		within, cancel = context.WithTimeout(ctx, most)
		defer cancel()
	}
	sum := sha256.Sum256(state.Hashes)
	r, err := t.Finish(within, hex.EncodeToString(sum[:]), func(int64) {})
	if err != nil {
		if ctx.Err() == nil && within.Err() != nil {
			return nil, nil
		}
		return nil, err
	}
	return &r, nil
}

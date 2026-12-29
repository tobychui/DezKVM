package operate

/*
	screen.go - pictures of the screen, and whether something on it changed
*/

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/frames"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

const (
	pictureAge  = 500 * time.Millisecond
	pictureWait = 5 * time.Second
	lookEvery   = 200 * time.Millisecond

	// LongestWait is for changes of the screen. Some proxies end a request
	// after 100 seconds.
	LongestWait = 60 * time.Second
	// StillAfter is how long nothing may move until the screen counts as
	// still.
	StillAfter = 2 * time.Second
)

// Screen is a picture of the screen as it comes from the capture card.
type Screen struct {
	frame *frames.Frame
	image image.Image // nil until somebody needs it
}

// JPEG returns the picture as a file.
func (s *Screen) JPEG() []byte { return s.frame.JPEG }

// Image returns the picture itself.
func (s *Screen) Image() (image.Image, error) {
	if s.image == nil {
		img, err := jpeg.Decode(bytes.NewReader(s.frame.JPEG))
		if err != nil {
			return nil, fail(Unavailable, "the picture is damaged, try again: %w", err)
		}
		s.image = img
	}
	return s.image, nil
}

// look is the last picture that a program saw.
type look struct {
	screen *Screen
	small  *thumbnail // nil until somebody needs it
}

func (l *look) thumbnail() (*thumbnail, error) {
	if l.small == nil {
		img, err := l.screen.Image()
		if err != nil {
			return nil, err
		}
		l.small = thumbnailOf(img)
		l.screen = nil // not needed any more
	}
	return l.small, nil
}

func fresh(ctx context.Context, board *frames.Board) (*frames.Frame, error) {
	within, cancel := context.WithTimeout(ctx, pictureWait)
	defer cancel()
	f, err := board.Fresh(within, pictureAge)
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return nil, fail(Unavailable, "the capture card sends no picture right now, try again in a moment")
	}
	return f, nil
}

func (c *Call) board() (*frames.Board, error) {
	if err := c.Port.needs(settings.Video); err != nil {
		return nil, err
	}
	board, err := c.Unit.Pictures()
	if err != nil {
		return nil, coded{Unavailable, err}
	}
	return board, nil
}

// Screen takes a picture. If the program gets to see the whole of it, tell
// that to Saw.
func (c *Call) Screen(ctx context.Context) (*Screen, error) {
	c.Action = "Looked at the screen"
	board, err := c.board()
	if err != nil {
		return nil, err
	}
	f, err := fresh(ctx, board)
	if err != nil {
		return nil, err
	}
	return &Screen{frame: f}, nil
}

// screenSize reads only the start of a picture.
func (c *Call) screenSize(ctx context.Context) (image.Point, error) {
	board, err := c.board()
	if err != nil {
		return image.Point{}, err
	}
	f, err := fresh(ctx, board)
	if err != nil {
		return image.Point{}, err
	}
	size, err := jpeg.DecodeConfig(bytes.NewReader(f.JPEG))
	if err != nil {
		return image.Point{}, fail(Unavailable, "the picture is damaged, try again: %w", err)
	}
	return image.Pt(size.Width, size.Height), nil
}

// Saw remembers the picture for WaitForChange.
func (c *Call) Saw(s *Screen) {
	l := &look{screen: s}
	if s.image != nil { // which needs a lot of memory
		_, _ = l.thumbnail()
	}
	c.remember(l)
}

func (c *Call) remember(l *look) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen[c.Agent.Token.ID+" "+c.Port.ID] = l
}

// WaitForChange waits until the screen differs from the last picture that the
// program saw, or from how it is now if there is none. It returns the new one.
func (c *Call) WaitForChange(ctx context.Context, most time.Duration) (s *Screen, changed bool, err error) {
	w, err := c.watch(ctx)
	if err != nil {
		return nil, false, err
	}
	last := w.small
	c.mu.Lock()
	seen := c.seen[c.Agent.Token.ID+" "+c.Port.ID]
	c.mu.Unlock()
	if seen != nil {
		if last, err = seen.thumbnail(); err != nil {
			last = w.small
		}
	}
	within, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	for !w.small.differs(last) {
		if _, err := w.next(within); err != nil {
			if ctx.Err() != nil {
				return nil, false, context.Cause(ctx)
			}
			if within.Err() == nil {
				return nil, false, err
			}
			return w.screen, false, nil
		}
	}
	c.remember(&look{small: w.small})
	return w.screen, true, nil
}

// WaitUntilStill waits until nothing moved for a while.
func (c *Call) WaitUntilStill(ctx context.Context, quiet, most time.Duration) (s *Screen, still bool, err error) {
	w, err := c.watch(ctx)
	if err != nil {
		return nil, false, err
	}
	within, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	for since := time.Now(); time.Since(since) < quiet; {
		changed, err := w.next(within)
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, context.Cause(ctx)
			}
			if within.Err() == nil {
				return nil, false, err
			}
			return w.screen, false, nil
		}
		if changed {
			since = time.Now()
		}
	}
	return w.screen, true, nil
}

/* ---- Changes ---- */

const (
	thumbWidth  = 160
	thumbHeight = 90
	// A cell has to get this much brighter or darker, the noise of the capture
	// card is far below
	cellChange = 10
	// So many cells have to change. A blinking text cursor has one or two.
	changedCells = 6
)

// thumbnail is a small grey picture for comparing.
type thumbnail [thumbWidth * thumbHeight]uint8

func thumbnailOf(img image.Image) *thumbnail {
	t := &thumbnail{}
	b := img.Bounds()
	grey := func(x, y int) int {
		r, g, b, _ := img.At(x, y).RGBA()
		return int((299*r + 587*g + 114*b) / 1000 >> 8)
	}
	if yuv, ok := img.(*image.YCbCr); ok { // as from the capture card, much faster
		grey = func(x, y int) int { return int(yuv.Y[yuv.YOffset(x, y)]) }
	}
	const points = 4 // in a row and in a column of a cell
	for cy := range thumbHeight {
		for cx := range thumbWidth {
			sum := 0
			for py := range points {
				y := b.Min.Y + (cy*points+py)*b.Dy()/(thumbHeight*points)
				for px := range points {
					sum += grey(b.Min.X+(cx*points+px)*b.Dx()/(thumbWidth*points), y)
				}
			}
			t[cy*thumbWidth+cx] = uint8(sum / (points * points))
		}
	}
	return t
}

func (t *thumbnail) differs(other *thumbnail) bool {
	cells := 0
	for n := range t {
		if d := int(t[n]) - int(other[n]); d > cellChange || d < -cellChange {
			if cells++; cells >= changedCells {
				return true
			}
		}
	}
	return false
}

// watcher looks at the screen again and again.
type watcher struct {
	board  *frames.Board
	screen *Screen
	small  *thumbnail
}

func (c *Call) watch(ctx context.Context) (*watcher, error) {
	screen, err := c.Screen(ctx)
	if err != nil {
		return nil, err
	}
	c.Action = "Watched the screen"
	img, err := screen.Image()
	if err != nil {
		return nil, err
	}
	board, err := c.board()
	if err != nil {
		return nil, err
	}
	return &watcher{board: board, screen: screen, small: thumbnailOf(img)}, nil
}

// next takes a new picture and reports whether it differs from the one before.
func (w *watcher) next(ctx context.Context) (changed bool, err error) {
	if err := pause(ctx, lookEvery); err != nil {
		return false, err
	}
	f, err := w.board.Next(ctx, w.screen.frame)
	if err != nil {
		return false, err
	}
	next := &Screen{frame: f}
	img, err := next.Image()
	if err != nil {
		w.screen.frame = f
		return false, nil // the next one will do
	}
	w.screen = next
	small := thumbnailOf(img)
	if changed = small.differs(w.small); changed {
		w.small = small // slow changes add up until they count
	}
	return changed, nil
}

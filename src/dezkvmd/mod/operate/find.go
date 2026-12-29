package operate

/*
	find.go - looks for a small picture on the screen

	A script cuts the picture out of a screenshot, for example a button. It is
	found at any place, but only in the same size: the screen comes digitally,
	so the same button always has nearly the same pixels.

	A full comparison at each of two million places would take minutes on a
	small board. So the first pass compares only a few points of the picture,
	those that differ most from the rest, and gives up at a place as soon as
	they differ too much there. That is after four or five of them almost
	everywhere. What is left is compared completely, with colours.
*/

import (
	"bytes"
	"cmp"
	"context"
	"image"
	"image/color"
	"image/draw"
	_ "image/png" // scripts may send one, or a JPEG as in screen.go
	"math"
	"slices"
	"time"
)

const (
	// MaxPicture is how large the file with the picture may be.
	MaxPicture = 8 << 20
	minSide    = 6 // pixels
	// minContrast is the standard deviation of the grey values that a picture
	// needs. One without anything on it would be found everywhere.
	minContrast = 4

	// pointRows * pointRows points are compared in the first pass
	pointRows = 8
	// Differences below this are the noise of the capture card
	noise = 4
	// keepPlaces is how many places are compared completely
	keepPlaces = 24
	// enoughPixels of a large picture are compared, not all of them
	enoughPixels = 20000

	// DefaultMatch is how well a picture has to fit.
	DefaultMatch = 0.8
)

// Picture is what to look for.
type Picture struct {
	size     image.Point
	channels [3][]uint8 // Y, Cb and Cr
	pattern  float64    // squared differences to the mean of each channel
	contrast float64    // the same for the points, for each of them
	points   []point
}

// point is one of the places for the first pass.
type point struct {
	x, y  int
	value int32
	far   float64 // from the mean
}

// ReadPicture reads a PNG or JPEG file.
func ReadPicture(raw []byte) (*Picture, error) {
	info, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fail(BadInput, "send the picture as a PNG or JPEG file")
	}
	if info.Width < minSide || info.Height < minSide || info.Width > 4096 || info.Height > 4096 {
		return nil, fail(BadInput, "the picture has %d x %d pixels, it needs at least %d x %[3]d and must not be larger than the screen", info.Width, info.Height, minSide)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fail(BadInput, "the picture cannot be read: %w", err)
	}
	return newPicture(img)
}

func newPicture(img image.Image) (*Picture, error) {
	p := &Picture{size: img.Bounds().Size()}
	yuv, ok := img.(*image.YCbCr)
	if ok {
		p.channels = [3][]uint8{plane(yuv.Y, yuv.YStride, p.size)}
		for n := 1; n < 3; n++ {
			p.channels[n] = make([]uint8, p.size.X*p.size.Y)
		}
		for y := range p.size.Y {
			for x := range p.size.X {
				at := yuv.COffset(yuv.Rect.Min.X+x, yuv.Rect.Min.Y+y)
				p.channels[1][y*p.size.X+x], p.channels[2][y*p.size.X+x] = yuv.Cb[at], yuv.Cr[at]
			}
		}
	} else {
		plain := image.NewRGBA(image.Rectangle{Max: p.size})
		draw.Draw(plain, plain.Rect, img, img.Bounds().Min, draw.Src)
		for n := range p.channels {
			p.channels[n] = make([]uint8, p.size.X*p.size.Y)
		}
		for n := range p.size.X * p.size.Y {
			c := plain.Pix[4*n : 4*n+3]
			p.channels[0][n], p.channels[1][n], p.channels[2][n] = color.RGBToYCbCr(c[0], c[1], c[2])
		}
	}

	for n, channel := range p.channels {
		_, spread := meanOf(channel)
		if n == 0 && spread < minContrast*minContrast {
			return nil, fail(BadInput, "there is nothing on this picture that can be recognized, take a larger part of the screen")
		}
		p.pattern += spread
	}
	p.choosePoints()
	return p, nil
}

// plane copies a channel without the space between the rows.
func plane(pix []uint8, stride int, size image.Point) []uint8 {
	out := make([]uint8, 0, size.X*size.Y)
	for y := range size.Y {
		out = append(out, pix[y*stride:y*stride+size.X]...)
	}
	return out
}

// meanOf also returns the mean of the squared differences to it.
func meanOf(values []uint8) (mean, spread float64) {
	var sum, squares int64 // an int is too small on 32-bit boards
	for _, v := range values {
		sum += int64(v)
		squares += int64(v) * int64(v)
	}
	mean = float64(sum) / float64(len(values))
	return mean, float64(squares)/float64(len(values)) - mean*mean
}

// soft returns the mean of 2 x 2 pixels, which makes the noise smaller and
// forgives small shifts of thin lines. The last row and column are left out.
func soft(pix []uint8, stride int, size image.Point) (out []uint8, w, h int) {
	w, h = size.X-1, size.Y-1
	out = make([]uint8, w*h)
	for y := range h {
		upper, lower, row := pix[y*stride:y*stride+size.X], pix[(y+1)*stride:(y+1)*stride+size.X], out[y*w:(y+1)*w]
		left := int(upper[0]) + int(lower[0])
		for x := range row {
			right := int(upper[x+1]) + int(lower[x+1])
			row[x] = uint8((left + right + 2) >> 2)
			left = right
		}
	}
	return out, w, h
}

// choosePoints takes the most striking point of each part of the picture, in
// the order in which they are compared.
func (p *Picture) choosePoints() {
	grey, w, h := soft(p.channels[0], p.size.X, p.size)
	mean, _ := meanOf(grey)
	for py := range pointRows {
		for px := range pointRows {
			best := point{far: -1}
			for y := py * h / pointRows; y < (py+1)*h/pointRows; y++ {
				for x := px * w / pointRows; x < (px+1)*w/pointRows; x++ {
					v := grey[y*w+x]
					if far := math.Abs(float64(v) - mean); far > best.far {
						best = point{x, y, int32(v), far}
					}
				}
			}
			if best.far >= 0 {
				p.points = append(p.points, best)
				p.contrast += best.far * best.far
			}
		}
	}
	p.contrast /= float64(len(p.points))
	// Brighter and darker ones take turns: a plain area fails at the first
	// one or at the second
	slices.SortFunc(p.points, func(a, b point) int { return cmp.Compare(b.far, a.far) })
	var bright, dark, order []point
	for _, q := range p.points {
		if float64(q.value) > mean {
			bright = append(bright, q)
		} else {
			dark = append(dark, q)
		}
	}
	for len(bright)+len(dark) > 0 {
		for _, list := range []*[]point{&dark, &bright} {
			if len(*list) > 0 {
				order = append(order, (*list)[0])
				*list = (*list)[1:]
			}
		}
	}
	p.points = order
}

// Place is where a picture is on the screen, in pixels of the full picture.
type Place struct {
	X      int     `json:"x"`
	Y      int     `json:"y"`
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Match  float64 `json:"match"` // 1 is the same picture
}

// find returns the best place in a part of the screen, nil if nothing is
// similar.
func (p *Picture) find(screen *image.YCbCr, part image.Rectangle, match float64) *Place {
	size := part.Size()
	if p.size.X > size.X || p.size.Y > size.Y {
		return nil
	}
	possible := image.Rectangle{Min: part.Min, Max: part.Max.Sub(p.size).Add(image.Pt(1, 1))}
	best, fits := image.Point{}, -1.0
	try := func(at image.Point) {
		if at.In(possible) {
			if f := p.compare(screen, at); f > fits {
				best, fits = at, f
			}
		}
	}
	for _, at := range p.roughly(screen, part, match) {
		try(at.Add(part.Min))
	}
	if fits < 0 {
		return nil
	}
	// The softened picture may be off by a pixel
	for around, n := best, 0; n < 9; n++ {
		try(around.Add(image.Pt(n%3-1, n/3-1)))
	}
	at := best.Sub(screen.Rect.Min)
	return &Place{X: at.X, Y: at.Y, Width: p.size.X, Height: p.size.Y, Match: fits}
}

// roughly returns the places where the points fit best.
func (p *Picture) roughly(screen *image.YCbCr, part image.Rectangle, match float64) []image.Point {
	grey, w, _ := soft(screen.Y[screen.YOffset(part.Min.X, part.Min.Y):], screen.YStride, part.Size())
	offsets, values := make([]int, len(p.points)), make([]int32, len(p.points))
	limits := make([]int32, len(p.points))
	// The points are the most difficult part, so they get more freedom than the
	// whole picture. A plain area differs by the contrast itself.
	limit := noise*noise + min(2.5*(1-match), 0.7)*p.contrast
	for n, q := range p.points {
		offsets[n], values[n] = q.y*w+q.x, q.value
		limits[n] = int32(limit * float64(min(n+1+len(p.points)/32, len(p.points))))
	}

	type place struct {
		at    image.Point
		error int32
	}
	best := []place{} // the best first
	worst := limits[len(limits)-1] + 1
	last := part.Size().Sub(p.size)
	for y := 0; y <= last.Y; y++ {
		for x := 0; x <= last.X; x++ {
			at, sum := grey[y*w+x:], int32(0)
			n := 0
			for ; n < len(offsets); n++ {
				d := int32(at[offsets[n]]) - values[n]
				if sum += d * d; sum > limits[n] {
					break
				}
			}
			if n < len(offsets) || sum >= worst {
				continue
			}
			// Next to a good place there are others that are nearly as good
			here := place{image.Pt(x, y), sum}
			near := func(o place) bool { return max(x-o.at.X, o.at.X-x) <= 3 && y-o.at.Y <= 3 }
			if n := slices.IndexFunc(best, near); n >= 0 {
				if best[n].error <= sum {
					continue
				}
				best = slices.Delete(best, n, n+1)
			}
			n, _ = slices.BinarySearchFunc(best, here, func(a, b place) int { return cmp.Compare(a.error, b.error) })
			best = slices.Insert(best, n, here)
			if len(best) > keepPlaces {
				best = best[:keepPlaces]
				worst = best[keepPlaces-1].error
			}
		}
	}
	places := make([]image.Point, len(best))
	for n := range best {
		places[n] = best[n].at
	}
	return places
}

// compare looks at all pixels and tells how much of the picture is there: 1
// for the same one, 0 for a plain area.
func (p *Picture) compare(screen *image.YCbCr, at image.Point) float64 {
	step := 1
	for p.size.X*p.size.Y/(step*step) > enoughPixels {
		step++
	}
	sum, count := int64(0), 0 // see meanOf
	for y := 0; y < p.size.Y; y += step {
		row := y * p.size.X
		luma, chroma := screen.YOffset(at.X, at.Y+y), screen.COffset(at.X, at.Y+y)
		for x := 0; x < p.size.X; x += step {
			c := chroma
			switch screen.SubsampleRatio {
			case image.YCbCrSubsampleRatio422, image.YCbCrSubsampleRatio420:
				c += (at.X+x)/2 - at.X/2
			default:
				c = screen.COffset(at.X+x, at.Y+y)
			}
			dy := int(screen.Y[luma+x]) - int(p.channels[0][row+x])
			db := int(screen.Cb[c]) - int(p.channels[1][row+x])
			dr := int(screen.Cr[c]) - int(p.channels[2][row+x])
			sum += int64(dy*dy + db*db + dr*dr)
			count++
		}
	}
	differs := max(float64(sum)/float64(count)-noise*noise, 0)
	return max(1-differs/p.pattern, 0)
}

/* ---- Waiting ---- */

// Search says where and how long to look for a picture.
type Search struct {
	Picture *Picture
	Part    image.Rectangle // of the screen, empty for all of it
	Match   float64         // DefaultMatch if it is 0
	Gone    bool            // wait until it is not there any more
	Most    time.Duration   // 0 to look only once
}

// FindPicture looks for a picture until it is there or the time is over. best
// is the most similar place in the last picture of the screen, if there was
// any.
func (c *Call) FindPicture(ctx context.Context, s Search) (best *Place, found bool, err error) {
	c.Action = "Looked for a picture on the screen"
	if s.Match == 0 {
		s.Match = DefaultMatch
	}
	if !(s.Match >= 0.5 && s.Match <= 1) {
		return nil, false, fail(BadInput, "match can be 0.5 to 1")
	}
	board, err := c.board()
	if err != nil {
		return nil, false, err
	}
	until := time.Now().Add(s.Most)
	for {
		began := time.Now()
		best = nil
		f, err := fresh(ctx, board)
		if err == nil {
			best, err = c.findIn(ctx, &Screen{frame: f}, s)
		}
		// A computer that restarts has no picture for a while
		if err != nil && (c.CodeOf(err) != Unavailable || s.Most == 0) {
			return nil, false, err
		}
		found = best != nil && best.Match >= s.Match
		if err == nil && found != s.Gone || !time.Now().Before(until) {
			return best, found, err
		}
		// Use at most half of a processor
		if err := pause(ctx, min(max(lookEvery, time.Since(began)), max(time.Until(until), 0))); err != nil {
			return nil, false, err
		}
	}
}

func (c *Call) findIn(ctx context.Context, screen *Screen, s Search) (*Place, error) {
	select {
	case c.heavy <- struct{}{}: // one after the other, this needs time and memory
		defer func() { <-c.heavy }()
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	img, err := screen.Image()
	if err != nil {
		return nil, err
	}
	yuv, ok := img.(*image.YCbCr)
	if !ok {
		return nil, fail(Failed, "the capture card sends no colours")
	}
	part := yuv.Rect
	if !s.Part.Empty() {
		if part = s.Part.Add(yuv.Rect.Min).Intersect(yuv.Rect); part.Empty() {
			return nil, fail(BadInput, "this part is not on the screen, which has %d x %d pixels", yuv.Rect.Dx(), yuv.Rect.Dy())
		}
	}
	if s.Picture.size.X > part.Dx() || s.Picture.size.Y > part.Dy() {
		return nil, fail(BadInput, "the picture has %d x %d pixels, which is more than the %d x %d where it is searched", s.Picture.size.X, s.Picture.size.Y, part.Dx(), part.Dy())
	}
	return s.Picture.find(yuv, part, s.Match), nil
}

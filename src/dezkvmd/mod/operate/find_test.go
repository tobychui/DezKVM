package operate

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math/rand"
	"testing"

	"github.com/nfnt/resize"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

/* ---- A screen with windows, text and buttons ---- */

type canvas struct{ *image.RGBA }

var letters = func() font.Face {
	parsed, err := opentype.Parse(goregular.TTF)
	if err != nil {
		panic(err)
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: 16, DPI: 72})
	if err != nil {
		panic(err)
	}
	return face
}()

func (c canvas) box(x, y, w, h int, fill color.Color) {
	draw.Draw(c, image.Rect(x, y, x+w, y+h), &image.Uniform{fill}, image.Point{}, draw.Src)
}

func (c canvas) text(x, y int, s string, ink color.Color) {
	d := font.Drawer{Dst: c, Src: &image.Uniform{ink}, Face: letters, Dot: fixed.P(x, y)}
	d.DrawString(s)
}

var (
	white = color.RGBA{255, 255, 255, 255}
	black = color.RGBA{20, 20, 20, 255}
	grey  = color.RGBA{225, 225, 225, 255}
	pale  = color.RGBA{160, 160, 160, 255}
	red   = color.RGBA{200, 40, 40, 255}
	green = color.RGBA{0, 121, 28, 255} // as bright as red
)

func (c canvas) button(x, y int, s string, ink color.Color) image.Rectangle {
	c.box(x, y, 90, 30, pale)
	c.box(x+1, y+1, 88, 28, grey)
	c.text(x+18, y+20, s, ink)
	return image.Rect(x, y, x+90, y+30)
}

// desktop paints a window at a place on a busy background.
func desktop(at image.Point, next color.Color) canvas {
	c := canvas{image.NewRGBA(image.Rect(0, 0, 1920, 1080))}
	for y := range 1080 {
		for x := range 1920 {
			c.SetRGBA(x, y, color.RGBA{uint8(30 + x/16), uint8(60 + y/12), uint8(120 + (x+y)/40), 255})
		}
	}
	for n := range 38 {
		c.text(20, 30+n*27, fmt.Sprintf("%02d  The quick brown fox jumps over the lazy dog, Next to %d buttons", n, n*37), white)
	}
	x, y := at.X, at.Y
	c.box(x, y, 700, 420, white)
	c.box(x, y, 700, 32, grey)
	c.text(x+12, y+21, "Setup", black)
	for n := range 9 {
		c.text(x+30, y+80+n*28, fmt.Sprintf("%d. Choose what to install and press Next. Cancel ends the setup.", n+1), black)
	}
	c.button(x+390, y+370, "Back", black)
	c.button(x+490, y+370, "Next >", next)
	c.button(x+590, y+370, "Cancel", black)
	c.box(x+30, y+375, 20, 20, green)
	return c
}

// nextButton is where desktop paints it.
func nextButton(at image.Point) image.Rectangle {
	return image.Rect(at.X+490, at.Y+370, at.X+580, at.Y+400)
}

// captured returns what comes from a capture card: noise, then JPEG.
func captured(t testing.TB, c canvas, quality int) *image.YCbCr {
	t.Helper()
	noisy := image.NewRGBA(c.Rect)
	r := rand.New(rand.NewSource(rand.Int63()))
	for n, v := range c.Pix {
		noisy.Pix[n] = uint8(min(max(int(v)+r.Intn(5)-2, 0), 255))
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, noisy, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(&b)
	if err != nil {
		t.Fatal(err)
	}
	return img.(*image.YCbCr)
}

// cutOut makes a picture as somebody would with a screenshot and a paint
// program.
func cutOut(t testing.TB, screen image.Image, part image.Rectangle) *Picture {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, screen.(*image.YCbCr).SubImage(part)); err != nil {
		t.Fatal(err)
	}
	p, err := ReadPicture(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFindPicture(t *testing.T) {
	home := image.Pt(600, 300)
	first := captured(t, desktop(home, black), 80)
	button := nextButton(home)
	picture := cutOut(t, first, button)
	look := func(name string, screen *image.YCbCr, p *Picture, want *image.Rectangle) {
		t.Helper()
		got := p.find(screen, screen.Rect, DefaultMatch)
		if got != nil {
			t.Logf("%-34s %.3f at %d, %d", name, got.Match, got.X, got.Y)
		} else {
			t.Logf("%-34s nothing", name)
		}
		switch found := got != nil && got.Match >= DefaultMatch; {
		case want == nil && found:
			t.Errorf("%s: found at %d, %d", name, got.X, got.Y)
		case want != nil && (!found || image.Rect(got.X, got.Y, got.X+got.Width, got.Y+got.Height) != *want):
			t.Errorf("%s: want it at %v", name, *want)
		}
	}
	look("the same picture", first, picture, &button)
	look("a new one", captured(t, desktop(home, black), 80), picture, &button)
	look("a bad one", captured(t, desktop(home, black), 45), picture, &button)
	for _, at := range []image.Point{{601, 301}, {17, 640}, {1219, 3}} {
		moved := nextButton(at)
		look(fmt.Sprint("moved to ", at), captured(t, desktop(at, black), 80), picture, &moved)
	}
	look("greyed out", captured(t, desktop(home, pale), 80), picture, nil)
	other := button.Sub(image.Pt(100, 0)) // Back
	look("another button", captured(t, desktop(home, pale), 80), cutOut(t, first, other), &other)
	empty := desktop(home, black)
	empty.box(600, 300, 700, 420, white)
	look("only a white window", captured(t, empty, 80), picture, nil)
	empty.box(0, 0, 1920, 1080, color.Black)
	look("a black screen", captured(t, empty, 80), picture, nil)

	// Small ones: a word and a line of text
	word, line := image.Rect(510, 0, 552, 14).Add(image.Pt(600, 676)), image.Rect(630, 368, 1090, 386)
	look("a word", captured(t, desktop(home, black), 80), cutOut(t, first, word), &word)
	look("a line of text", captured(t, desktop(home, black), 80), cutOut(t, first, line), &line)
	window := image.Rect(600, 300, 1300, 720)
	look("a whole window", captured(t, desktop(home, black), 80), cutOut(t, first, window), &window)

	// Colours count, although both are equally bright
	lamp := image.Rect(622, 667, 658, 703)
	withLamp := desktop(home, black)
	withLamp.box(630, 675, 20, 20, red)
	look("a green lamp", captured(t, desktop(home, black), 80), cutOut(t, first, lamp), &lamp)
	look("a red lamp", captured(t, withLamp, 80), cutOut(t, first, lamp), nil)
}

// TestFindOnScaledScreens is for computers with another resolution than the
// capture card. What moves there does not move by whole pixels.
func TestFindOnScaledScreens(t *testing.T) {
	const w, h = 1366, 768
	scaled := func(at image.Point) *image.YCbCr {
		small := desktop(at, black).SubImage(image.Rect(0, 0, w, h))
		big := canvas{image.NewRGBA(image.Rect(0, 0, 1920, 1080))}
		draw.Draw(big, big.Rect, resize.Resize(1920, 1080, small, resize.Bilinear), image.Point{}, draw.Src)
		return captured(t, big, 80)
	}
	first := image.Pt(300, 200)
	picture := cutOut(t, scaled(first), image.Rect(1111, 802, 1236, 843))
	for _, at := range []image.Point{first, {301, 200}, {303, 203}, {341, 77}} {
		got := picture.find(scaled(at), image.Rect(0, 0, 1920, 1080), DefaultMatch)
		wantX, wantY := 1111+(at.X-first.X)*1920/w, 802+(at.Y-first.Y)*1080/h
		if got == nil || got.Match < DefaultMatch || max(got.X-wantX, wantX-got.X, got.Y-wantY, wantY-got.Y) > 1 {
			t.Errorf("window at %v: got %+v, want it at %d, %d", at, got, wantX, wantY)
		}
	}
}

func TestPicturesThatCannotBeFound(t *testing.T) {
	encoded := func(c canvas) []byte {
		var b bytes.Buffer
		_ = png.Encode(&b, c)
		return b.Bytes()
	}
	plain := canvas{image.NewRGBA(image.Rect(0, 0, 50, 50))}
	plain.box(0, 0, 50, 50, grey)
	tiny := canvas{image.NewRGBA(image.Rect(0, 0, 5, 50))}
	for name, raw := range map[string][]byte{"plain": encoded(plain), "tiny": encoded(tiny), "text": []byte("hello"), "empty": nil} {
		if _, err := ReadPicture(raw); err == nil {
			t.Errorf("%s: was taken", name)
		}
	}
}

func BenchmarkFind(b *testing.B) {
	home := image.Pt(600, 300)
	screen := captured(b, desktop(home, black), 80)
	for name, part := range map[string]image.Rectangle{"button": nextButton(home), "line": image.Rect(630, 368, 1090, 386), "window": image.Rect(600, 300, 1300, 720)} {
		p := cutOut(b, screen, part)
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				p.find(screen, screen.Rect, DefaultMatch)
			}
		})
	}
	var raw bytes.Buffer
	_ = jpeg.Encode(&raw, screen, nil)
	b.Run("small", func(b *testing.B) { // for changes of the screen
		for b.Loop() {
			thumbnailOf(screen)
		}
	})
	b.Run("decode", func(b *testing.B) {
		for b.Loop() {
			_, _ = jpeg.Decode(bytes.NewReader(raw.Bytes()))
		}
	})
}

package usbcapture

/*
	signal.go - tells whether a computer sends a picture

	Without an HDMI signal the MS2109 shows colour bars, the MS2109S a black
	picture. A computer that is off or asleep may also give a black picture.
	Both are simple pictures that make small files, so larger ones are not
	looked at.
*/

import (
	"bytes"
	"image"
	"image/jpeg"
)

// Signal is what the last picture looks like.
type Signal string

const (
	SignalUnknown Signal = ""
	SignalOK      Signal = "ok"
	SignalNone    Signal = "none" // no signal, or a black screen
)

// maxPlainPicture is above the size of colour bars or a black picture at
// 1080p. The MS2109S writes a marker behind every block, so its black picture
// has 97,811 bytes.
const maxPlainPicture = 128 << 10

// The colour bars from left to right, as red, green and blue on or off.
var colourBars = [8][3]bool{
	{true, true, true}, {true, true, false}, {false, true, true}, {false, true, false},
	{true, false, true}, {true, false, false}, {false, false, true}, {false, false, false},
}

// Signal checks the newest picture.
func (i *Instance) Signal() Signal {
	frame := i.pictures.Last()
	if frame == nil {
		return SignalUnknown
	}
	return signalOf(frame.JPEG)
}

func signalOf(frame []byte) Signal {
	if len(frame) > maxPlainPicture {
		return SignalOK
	}
	img, err := jpeg.Decode(bytes.NewReader(frame))
	if err != nil {
		return SignalUnknown // a damaged picture, the next one will do
	}
	if isBlack(img) || isColourBars(img) {
		return SignalNone
	}
	return SignalOK
}

func rgbAt(img image.Image, x, y int) [3]uint8 {
	r, g, b, _ := img.At(x, y).RGBA()
	return [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
}

// isBlack looks at a grid of points, close enough to see a text cursor line
// or a mouse pointer in most cases.
func isBlack(img image.Image) bool {
	b := img.Bounds()
	const step = 7
	for y := b.Min.Y; y < b.Max.Y; y += step {
		for x := b.Min.X; x < b.Max.X; x += step {
			for _, c := range rgbAt(img, x, y) {
				if c > 32 {
					return false
				}
			}
		}
	}
	return true
}

func isColourBars(img image.Image) bool {
	b := img.Bounds()
	for _, part := range []int{1, 3, 5, 7, 9} { // rows at 10%, 30%...
		y := b.Min.Y + b.Dy()*part/10
		for n, bar := range colourBars {
			x := b.Min.X + b.Dx()*(2*n+1)/16
			for c, value := range rgbAt(img, x, y) {
				if bar[c] && value < 150 || !bar[c] && value > 70 {
					return false
				}
			}
		}
	}
	return true
}

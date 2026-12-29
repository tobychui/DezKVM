package usbcapture

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"
)

func encode(t *testing.T, paint func(x, y int) color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for y := 0; y < 360; y++ {
		for x := 0; x < 640; x++ {
			img.Set(x, y, paint(x, y))
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSignal(t *testing.T) {
	bars, err := os.ReadFile("testdata/nosignal.jpg") // from an MS2109 without a cable
	if err != nil {
		t.Fatal(err)
	}
	black, err := os.ReadFile("testdata/nosignal-ms2109s.jpg") // the same from an MS2109S
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		picture []byte
		want    Signal
	}{
		{"colour bars", bars, SignalNone},
		{"MS2109S without a cable", black, SignalNone},
		{"black", encode(t, func(x, y int) color.Color { return color.Gray{8} }), SignalNone},
		{"white", encode(t, func(x, y int) color.Color { return color.White }), SignalOK},
		{"console text", encode(t, func(x, y int) color.Color {
			if y > 10 && y < 26 && x > 10 && x < 200 {
				return color.Gray{190}
			}
			return color.Black
		}), SignalOK},
		{"damaged", []byte{0xFF, 0xD8, 0xFF, 0xD9}, SignalUnknown},
	} {
		if got := signalOf(c.picture); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

//go:build linux && cgo

package videnc

import (
	"math"
	"math/rand"
	"testing"
)

// TestConvertToNV12 compares the converter with the exact formulas, for
// sizes with and without padding.
func TestConvertToNV12(t *testing.T) {
	for _, s := range []struct{ w, h, stride, lines int }{
		{64, 32, 64, 32}, {64, 36, 64, 48}, {50, 34, 64, 48}, {1920, 1080, 1920, 1088},
	} {
		src := make([]byte, s.w*s.h*2)
		rand.New(rand.NewSource(1)).Read(src)
		copy(src, []byte{0, 255, 1, 254, 127, 128}) // the extremes
		u, v := src[s.w*s.h:], src[s.w*s.h*3/2:]
		got := convertToNV12(src, s.w, s.h, s.stride, s.lines)

		luma := func(c byte) byte { return byte(math.Round(16 + float64(c)*219/255)) }
		chroma := func(a, b byte) byte {
			return byte(math.Round(128 + (float64((int(a)+int(b)+1)/2)-128)*224/255))
		}
		bad := 0
		check := func(what string, x, y int, got, want byte) {
			if got != want {
				if bad++; bad <= 5 {
					t.Errorf("%dx%d %s at %d,%d: got %d, want %d", s.w, s.h, what, x, y, got, want)
				}
			}
		}
		for y := 0; y < s.lines; y++ {
			for x := 0; x < s.stride; x++ {
				sx, sy := min(x, s.w-1), min(y, s.h-1)
				check("luma", x, y, got[y*s.stride+x], luma(src[sy*s.w+sx]))
			}
		}
		cw := s.w / 2
		for y := 0; y < s.lines/2; y++ {
			for x := 0; x < s.stride/2; x++ {
				sx, sy := min(x, cw-1), min(y, s.h/2-1)*2
				at := s.stride*(s.lines+y) + 2*x
				check("Cb", x, y, got[at], chroma(u[sy*cw+sx], u[(sy+1)*cw+sx]))
				check("Cr", x, y, got[at+1], chroma(v[sy*cw+sx], v[(sy+1)*cw+sx]))
			}
		}
	}
}

func BenchmarkConvertToNV12(b *testing.B) {
	src := make([]byte, 1920*1080*2)
	for i := 0; i < b.N; i++ {
		convertToNV12(src, 1920, 1080, 1920, 1088)
	}
}

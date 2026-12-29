package usbcapture

import (
	"os"
	"slices"
	"testing"
)

// The lists are from the real chips.
func readFormats(t *testing.T, name string) []FormatInfo {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	formats, err := parseFormats(f)
	if err != nil {
		t.Fatal(err)
	}
	return formats
}

func TestClosest(t *testing.T) {
	old, s := readFormats(t, "formats-ms2109.txt"), readFormats(t, "formats-ms2109s.txt")
	only60 := []FormatInfo{{"MJPG", []SizeInfo{{1920, 1080, []int{60}}}}}
	for _, c := range []struct {
		name       string
		formats    []FormatInfo
		want, have CaptureResolution
	}{
		{"MS2109, the default", old, CaptureResolution{1920, 1080, 25}, CaptureResolution{1920, 1080, 25}},
		{"MS2109S, the default", s, CaptureResolution{1920, 1080, 25}, CaptureResolution{1920, 1080, 30}},
		{"MS2109, 50 from an MS2109S", old, CaptureResolution{1920, 1080, 50}, CaptureResolution{1920, 1080, 30}},
		{"60 is not used", s, CaptureResolution{1280, 720, 60}, CaptureResolution{1280, 720, 50}},
		{"a size it does not have", s, CaptureResolution{1366, 768, 30}, CaptureResolution{1360, 768, 30}},
		{"25 only without compression", old, CaptureResolution{720, 576, 25}, CaptureResolution{720, 576, 30}},
		{"nothing to choose from", only60, CaptureResolution{1920, 1080, 25}, CaptureResolution{1920, 1080, 25}},
	} {
		if got := closest(c.formats, c.want); got != c.have {
			t.Errorf("%s: got %v, want %v", c.name, got, c.have)
		}
	}
}

func TestOffers(t *testing.T) {
	s := readFormats(t, "formats-ms2109s.txt")
	for res, want := range map[CaptureResolution]bool{
		{1920, 1080, 30}: true, {1920, 1080, 50}: true, {1920, 1080, 25}: false,
		{1280, 1024, 15}: false, // YUYV has it, MJPEG does not
		{1366, 768, 30}:  false,
	} {
		if got := offers(s, res); got != want {
			t.Errorf("%v: %v, want %v", res, got, want)
		}
	}
	if sizes := mjpegSizes(s); len(sizes) != 11 || !slices.Equal(sizes[0].FPS, []int{60, 50, 30, 20, 10}) {
		t.Errorf("read %d sizes, the first is %v", len(sizes), sizes[0])
	}
}

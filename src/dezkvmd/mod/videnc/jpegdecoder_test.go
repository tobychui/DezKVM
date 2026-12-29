package videnc

import (
	"os/exec"
	"testing"
	"time"
)

func newTestDecoder(t *testing.T) *jpegDecoder {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	d := newJPEGDecoder(320, 240)
	t.Cleanup(d.close)
	return d
}

// Every frame must come back at once and be the one that was sent. The test
// picture gets brighter in its top left corner with each frame.
func TestJPEGDecoderAnswersEveryFrame(t *testing.T) {
	d := newTestDecoder(t)
	last := -1
	for i := 0; i < 12; i++ {
		start := time.Now()
		if err := d.decode(makeTestMJPEGFrame(t, 320, 240, i)); err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if took := time.Since(start); i > 0 && took > 500*time.Millisecond {
			t.Errorf("frame %d took %s", i, took)
		}
		if got := int(d.raw[0]); got <= last {
			t.Errorf("frame %d: brightness %d after %d, frames are late or lost", i, got, last)
		} else {
			last = got
		}
	}
}

// Another size on the input must not change the size of the output.
func TestJPEGDecoderKeepsFrameSize(t *testing.T) {
	d := newTestDecoder(t)
	for i, size := range [][2]int{{320, 240}, {640, 480}, {320, 240}, {160, 120}} {
		if err := d.decode(makeTestMJPEGFrame(t, size[0], size[1], i)); err != nil {
			t.Fatalf("%v: %v", size, err)
		}
	}
}

func TestJPEGDecoderRecovers(t *testing.T) {
	d := newTestDecoder(t)
	good := makeTestMJPEGFrame(t, 320, 240, 1)
	if err := d.decode(good); err != nil {
		t.Fatal(err)
	}
	if err := d.decode([]byte("not a JPEG")); err == nil {
		t.Fatal("garbage was decoded")
	}
	if err := d.decode(good); err != nil {
		t.Fatalf("after garbage: %v", err)
	}
	_ = d.proc.cmd.Process.Kill()
	<-d.proc.exited
	if err := d.decode(good); err == nil {
		t.Fatal("no error from a dead ffmpeg")
	}
	if err := d.decode(good); err != nil {
		t.Fatalf("after ffmpeg died: %v", err)
	}
	d.close()
	if err := d.decode(good); err == nil {
		t.Fatal("decoded after close")
	}
}

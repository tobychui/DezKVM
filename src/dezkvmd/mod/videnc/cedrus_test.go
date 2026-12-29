package videnc

import (
	"bytes"
	"encoding/hex"
	"math"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCedrusEncoderPipeline runs the full pipeline on the Allwinner encoder.
func TestCedrusEncoderPipeline(t *testing.T) {
	if cedrusEncoderDevice() == "" {
		t.Skip("no Allwinner encoder on this host")
	}
	if ok, detail := v4l2m2mAvailable(VariantOrangePi); !ok {
		t.Fatal("encoder found but not usable: " + detail)
	}
	if b := pickAutoBackend(VariantNone); b != BackendV4L2M2M {
		t.Errorf("auto picked %s instead of the hardware encoder", b)
	}
	if ok, _ := v4l2m2mAvailable(VariantRaspberryPi); ok {
		t.Error("the Raspberry Pi variant must not be offered on an Allwinner board")
	}
	runEncoderPipeline(t, BackendV4L2M2M)
}

func TestCedrusSurvivesCorruptFrames(t *testing.T) {
	if cedrusEncoderDevice() == "" {
		t.Skip("no Allwinner encoder on this host")
	}
	runCorruptFrames(t, BackendV4L2M2M)
}

// Closing in the middle of a stream must release the device and all
// processes, also when it happens right after the start.
func TestCedrusCloseWhileStreaming(t *testing.T) {
	if cedrusEncoderDevice() == "" {
		t.Skip("no Allwinner encoder on this host")
	}
	frame := makeTestMJPEGFrame(t, 320, 240, 1)
	for i := 0; i < 6; i++ {
		enc, err := New(Config{Backend: BackendV4L2M2M, Width: 320, Height: 240, FPS: 30, BitrateKbps: 1000})
		if err != nil {
			t.Fatal(err)
		}
		if err := enc.Start(); err != nil {
			t.Fatal(err)
		}
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			for enc.WriteFrame(frame) == nil {
			}
		}()
		if i%2 == 1 { // nobody reads the output in the other rounds
			readUntilFrames(t, enc.Output(), 3, 5*time.Second)
		}
		enc.Close()
		enc.Close()
		select {
		case <-writerDone:
		case <-time.After(3 * time.Second):
			t.Fatal("WriteFrame still blocked after Close")
		}
		for _, d := range enc.(*cedrusEncoder).decoders {
			d.mu.Lock()
			p := d.proc
			d.mu.Unlock()
			if p != nil {
				select {
				case <-p.exited:
				case <-time.After(3 * time.Second):
					t.Fatal("ffmpeg still running after Close")
				}
			}
		}
	}
}

func TestCedrusRejectsUnsupportedSizes(t *testing.T) {
	for _, size := range [][2]int{{0, 0}, {1921, 1080}, {1920, 1081}, {8192, 4320}} {
		if _, err := newCedrusEncoder("/dev/null", Config{Width: size[0], Height: size[1], FPS: 30, BitrateKbps: 4000}); err == nil {
			t.Errorf("%dx%d accepted", size[0], size[1])
		}
	}
}

// fakeEncoder produces frames whose size follows the usual QP rule.
type fakeEncoder struct {
	keyCost, deltaCost float64 // bytes at QP 30
	overflow           float64 // sizes above this fail like the hardware does
	encodes            int
}

func (f *fakeEncoder) load([]byte) {}

func (f *fakeEncoder) encode(qp int, key bool) ([]byte, error) {
	f.encodes++
	cost := f.deltaCost
	if key {
		cost = f.keyCost
	}
	size := cost * math.Pow(2, float64(30-qp)/6)
	if f.overflow > 0 && size > f.overflow {
		return nil, syscall.EIO
	}
	return make([]byte, int(size)+10), nil
}

func TestRateControlHoldsBitrate(t *testing.T) {
	const fps = 30
	for _, kbps := range []int{1000, 4000, 8000} {
		for name, enc := range map[string]*fakeEncoder{
			"video":   {keyCost: 50 * float64(kbps), deltaCost: 15 * float64(kbps)},
			"desktop": {keyCost: 150e3, deltaCost: 300},
		} {
			rc := newRateControl(kbps, fps)
			total := 0
			for i := 0; i < 20*fps; i++ {
				out, _, err := encodeWithinBudget(enc, rc, i%fps == 0)
				if err != nil {
					t.Fatal(err)
				}
				if i >= 5*fps { // after it settled
					total += len(out)
				}
			}
			got := float64(total) * 8 / 1000 / 15
			if got > float64(kbps)*1.1 {
				t.Errorf("%s at %d kbps: sent %.0f kbps", name, kbps, got)
			}
			if name == "video" && got < float64(kbps)*0.7 {
				t.Errorf("%s at %d kbps: only used %.0f kbps", name, kbps, got)
			}
		}
	}
}

// A full screen change after a static period must not produce a huge frame.
func TestSceneChangeIsEncodedAgain(t *testing.T) {
	enc := &fakeEncoder{keyCost: 100e3, deltaCost: 200}
	rc := newRateControl(4000, 30)
	for i := 0; i < 300; i++ {
		if _, _, err := encodeWithinBudget(enc, rc, i%30 == 0); err != nil {
			t.Fatal(err)
		}
	}
	if rc.deltaQP != rc.minQP {
		t.Fatalf("static picture did not reach full quality: QP %d", rc.deltaQP)
	}
	enc.keyCost, enc.deltaCost, enc.encodes = 400e3, 450e3, 0
	out, key, err := encodeWithinBudget(enc, rc, false)
	if err != nil {
		t.Fatal(err)
	}
	if !key {
		t.Error("the replacement frame must be a keyframe: it cannot refer to the discarded one")
	}
	if float64(len(out)) > rc.maxFrame {
		t.Errorf("scene change frame has %d bytes, limit is %.0f", len(out), rc.maxFrame)
	}
	if enc.encodes < 2 || enc.encodes > 3 {
		t.Errorf("encoded %d times", enc.encodes)
	}
}

func TestFrameTooLargeForTheHardwareIsRetried(t *testing.T) {
	enc := &fakeEncoder{keyCost: 3e6, deltaCost: 3e6, overflow: 1.5e6}
	out, key, err := encodeWithinBudget(enc, newRateControl(4000, 30), false)
	if err != nil || !key || len(out) == 0 {
		t.Fatalf("got %d bytes, key %v, err %v", len(out), key, err)
	}
	enc.overflow = 1 // nothing fits: give up instead of looping
	if _, _, err := encodeWithinBudget(enc, newRateControl(4000, 30), false); err == nil {
		t.Fatal("no error from an encoder that always fails")
	}
}

func TestKeyframeEverySecond(t *testing.T) {
	enc := &fakeEncoder{keyCost: 5000, deltaCost: 100}
	stream := newH264Stream(enc, Config{FPS: 10, BitrateKbps: 4000})
	for i := 0; i < 35; i++ {
		out, err := stream.next()
		if err != nil {
			t.Fatal(err)
		}
		if key := len(out) > 1500; key != (i%10 == 0) {
			t.Errorf("frame %d: keyframe %v (%d bytes)", i, key, len(out))
		}
	}
}

// SPS NAL units written by the cedrus driver.
var cedrusSPS = map[string]string{
	"640x480 main, no crop": "674d401f96540501e9080000030008000003 01e420",
}

func TestAddColourDescription(t *testing.T) {
	for name, text := range cedrusSPS {
		sps, err := hex.DecodeString(strings.ReplaceAll(text, " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		rest := []byte{0, 0, 0, 1, 0x68, 0xCE, 0x31, 0x12, 0, 0, 0, 1, 0x65, 0xB8, 4}
		in := append(append([]byte{0, 0, 0, 1}, sps...), rest...)
		out := addColourDescription(in)
		if bytes.Equal(out, in) {
			t.Fatalf("%s: nothing was added: %x", name, out)
		}
		if !bytes.HasPrefix(out, in[:12]) || !bytes.HasSuffix(out, rest) {
			t.Errorf("%s: damaged the rest of the stream: %x", name, out)
		}
		if again := addColourDescription(out); !bytes.Equal(again, out) {
			t.Errorf("%s: added twice: %x", name, again)
		}
	}
	for _, b := range [][]byte{nil, {0, 0, 0, 1}, {0, 0, 0, 1, 0x67}, {0, 0, 0, 1, 0x67, 100, 0, 31, 0xAC}, {0, 0, 1, 0x65, 1, 2, 3}} {
		if out := addColourDescription(b); !bytes.Equal(out, b) {
			t.Errorf("%x changed to %x", b, out)
		}
	}
}

func TestCompatibleArgs(t *testing.T) {
	ffmpegVsyncMu.Lock()
	ffmpegVsyncCache["old-ffmpeg"], ffmpegVsyncCache["new-ffmpeg"] = true, false
	ffmpegVsyncMu.Unlock()
	args := []string{"-fps_mode", "passthrough", "-f", "h264"}
	if got := strings.Join(compatibleArgs("old-ffmpeg", args), " "); got != "-color_range tv -colorspace bt470bg -vsync passthrough -f h264" {
		t.Errorf("old ffmpeg: %s", got)
	}
	if got := strings.Join(compatibleArgs("old-ffmpeg", []string{"-fps_mode", "passthrough", "-f", "rawvideo"}), " "); got != "-vsync passthrough -f rawvideo" {
		t.Errorf("old ffmpeg, raw output: %s", got)
	}
	if got := strings.Join(compatibleArgs("new-ffmpeg", args), " "); got != "-fps_mode passthrough -f h264" {
		t.Errorf("new ffmpeg: %s", got)
	}
	if args[0] != "-fps_mode" {
		t.Error("the caller's slice was modified")
	}
}

package dezkvm

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"imuslab.com/dezkvm/dezkvmd/mod/machine"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/usbcapture"
)

const testPort = "11111111-2222-3333-4444-555555555555"

var smallBoard = machine.Defaults{Width: 1280, Height: 720, FPS: 20, Stream: machine.WebRTC, Encoder: "auto", BitrateKbps: 2000}

// boardManager is a manager on a machine with defaults of its own.
func boardManager(t *testing.T) *DezkVM {
	d := newTestManager(t)
	d.option.Machine = machine.Open(filepath.Join(t.TempDir(), "machine.json"))
	if err := d.option.Machine.Set(smallBoard); err != nil {
		t.Fatal(err)
	}
	return d
}

func (d *DezkVM) store(t *testing.T, preferences string) {
	t.Helper()
	if _, err := d.option.Settings.UpdatePort(testPort, func(p *settings.Port) { p.Preferences = json.RawMessage(preferences) }); err != nil {
		t.Fatal(err)
	}
}

func video(i *UsbKvmDeviceInstance) machine.Defaults {
	p := i.Preferences()
	return machine.Defaults{Width: i.wanted.Width, Height: i.wanted.Height, FPS: i.wanted.FPS,
		Stream: p.StreamingMode, Encoder: p.VideoEncoder + p.VideoEncoderVariant, BitrateKbps: p.VideoBitrateKbps}
}

func TestNewPortFollowsTheMachine(t *testing.T) {
	i := newUnit(newTestManager(t), testPort)
	if got := video(i); got != machine.BuiltIn() || i.Resolution() != i.wanted {
		t.Errorf("without a file: %+v, in use %v", got, i.Resolution())
	}
	i = newUnit(boardManager(t), testPort)
	if got := video(i); got != smallBoard || i.Resolution() != i.wanted {
		t.Errorf("with a file: %+v, in use %v", got, i.Resolution())
	}
}

func TestChosenVideoSettingsStay(t *testing.T) {
	d := boardManager(t)
	i := newUnit(d, testPort)
	prefs := i.Preferences()
	prefs.StreamingMode, prefs.ScrollSensitivity = machine.MJPEG, 7
	if err := i.SetPreferences(prefs); err != nil {
		t.Fatal(err)
	}
	if err := i.storeResolution(usbcapture.CaptureResolution{Width: 1920, Height: 1080, FPS: 25}); err != nil {
		t.Fatal(err)
	}
	stored, _ := d.option.Settings.Port(testPort)
	if want := (settings.VideoChoice{Width: 1920, Height: 1080, FPS: 25, Stream: machine.MJPEG}); stored.Video != want {
		t.Errorf("stored %+v, want %+v", stored.Video, want)
	}
	if strings.Contains(string(stored.Preferences), "video") || strings.Contains(string(stored.Preferences), "streaming") || !strings.Contains(string(stored.Preferences), `"scroll_sensitivity":7`) {
		t.Errorf("stored preferences: %s", stored.Preferences)
	}

	want := smallBoard
	want.Width, want.Height, want.FPS, want.Stream = 1920, 1080, 25, machine.MJPEG
	if got := video(newUnit(d, testPort)); got != want {
		t.Errorf("after a restart: %+v, want %+v", got, want)
	}

	// Another setting must not make the usual ones to chosen ones
	if err := i.SetPreferences(i.Preferences()); err != nil {
		t.Fatal(err)
	}
	next := smallBoard
	next.Width, next.Height, next.BitrateKbps = 640, 480, 1000
	if err := d.option.Machine.Set(next); err != nil {
		t.Fatal(err)
	}
	want.BitrateKbps = 1000
	if got := video(newUnit(d, testPort)); got != want {
		t.Errorf("with other defaults: %+v, want %+v", got, want)
	}

	// Back to the usual resolution
	if err := i.storeResolution(usbcapture.CaptureResolution{Width: 640, Height: 480, FPS: 20}); err != nil {
		t.Fatal(err)
	}
	if stored, _ = d.option.Settings.Port(testPort); stored.Video != (settings.VideoChoice{Stream: machine.MJPEG}) {
		t.Errorf("stored %+v", stored.Video)
	}
}

// Earlier versions stored all video settings with every change.
func TestSettingsOfEarlierVersions(t *testing.T) {
	d := boardManager(t)
	d.store(t, `{"scroll_sensitivity":4,"streaming_mode":"mjpeg","video_encoder":"auto","video_encoder_variant":"","video_bitrate_kbps":4000}`)
	i := newUnit(d, testPort)
	if got := video(i); got != smallBoard || i.Preferences().ScrollSensitivity != 4 {
		t.Errorf("never changed: %+v", got)
	}
	d.store(t, `{"streaming_mode":"webrtc","video_encoder":"v4l2m2m","video_encoder_variant":"orangepi","video_bitrate_kbps":8000}`)
	want := smallBoard
	want.Encoder, want.BitrateKbps = "v4l2m2morangepi", 8000
	if i = newUnit(d, testPort); video(i) != want {
		t.Errorf("chosen: %+v, want %+v", video(i), want)
	}
	// The resolution is stored apart, the others have to survive that
	if err := i.storeResolution(usbcapture.CaptureResolution{Width: 800, Height: 600, FPS: 30}); err != nil {
		t.Fatal(err)
	}
	want.Width, want.Height, want.FPS = 800, 600, 30
	if i = newUnit(d, testPort); video(i) != want {
		t.Errorf("with a resolution: %+v, want %+v", video(i), want)
	}
	// Broken ones
	d.store(t, `{"streaming_mode":3}`)
	if _, err := d.option.Settings.UpdatePort(testPort, func(p *settings.Port) { p.Video = settings.VideoChoice{} }); err != nil {
		t.Fatal(err)
	}
	if got := video(newUnit(d, testPort)); got != smallBoard {
		t.Errorf("broken settings: %+v", got)
	}
}

func TestMachineChanged(t *testing.T) {
	d := boardManager(t)
	const other = "99999999-2222-3333-4444-555555555555" // unplugged, only its settings are known
	d.store(t, `{"machine":"mac","streaming_mode":"mjpeg","video_encoder":"software","video_bitrate_kbps":8000}`)
	if _, err := d.option.Settings.UpdatePort(other, func(p *settings.Port) { p.Video = settings.VideoChoice{Width: 800, Height: 600, FPS: 30} }); err != nil {
		t.Fatal(err)
	}
	i := newUnit(d, testPort)
	d.units[testPort] = i
	next := smallBoard
	next.FPS, next.BitrateKbps = 10, 1000
	if err := d.option.Machine.Set(next); err != nil {
		t.Fatal(err)
	}
	if err := d.MachineChanged(false); err != nil {
		t.Fatal(err)
	}
	want := next
	want.Encoder, want.BitrateKbps = "software", 8000
	if got := video(i); got != want || i.Resolution() != i.wanted {
		t.Errorf("own settings: %+v, want %+v, in use %v", got, want, i.Resolution())
	}
	if err := d.MachineChanged(true); err != nil {
		t.Fatal(err)
	}
	if got := video(i); got != next || i.Preferences().Machine != "mac" {
		t.Errorf("everywhere: %+v, want %+v", got, next)
	}
	if got := video(newUnit(d, other)); got != next {
		t.Errorf("an unplugged port: %+v, want %+v", got, next)
	}
}

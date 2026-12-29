package machine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "machine.json")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWithoutFile(t *testing.T) {
	f := Open(filepath.Join(t.TempDir(), "machine.json"))
	if f.Defaults() != BuiltIn() || f.Stored() || f.Problem() != nil {
		t.Errorf("%+v, stored %v, %v", f.Defaults(), f.Stored(), f.Problem())
	}
	if (*File)(nil).Defaults() != BuiltIn() {
		t.Error("no file at all has other defaults")
	}
	if err := BuiltIn().Check(); err != nil {
		t.Error(err)
	}
}

func TestSetAndClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "machine.json")
	want := Defaults{Width: 1280, Height: 720, FPS: 20, Stream: WebRTC, Encoder: "v4l2m2m:orangepi", BitrateKbps: 2000}
	f := Open(path)
	if err := f.Set(want); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]*File{"this one": f, "read again": Open(path)} {
		if f.Defaults() != want || !f.Stored() || f.Problem() != nil {
			t.Errorf("%s: %+v, stored %v, %v", name, f.Defaults(), f.Stored(), f.Problem())
		}
	}
	wrong := want
	wrong.FPS = 0
	if f.Set(wrong) == nil || Open(path).Defaults() != want {
		t.Error("wrong defaults replaced the good ones")
	}
	if left, _ := filepath.Glob(filepath.Dir(path) + "/*"); len(left) != 1 {
		t.Errorf("files in the folder: %v", left)
	}
	for range 2 {
		if err := f.Clear(); err != nil {
			t.Fatal(err)
		}
	}
	if f.Defaults() != BuiltIn() || f.Stored() || Open(path).Stored() {
		t.Error("still there after Clear")
	}
}

func TestWrittenByHand(t *testing.T) {
	f := Open(write(t, `{"width": 1280, "height": 720, "fps": 20, "somebody": "wrote more"}`))
	want := BuiltIn()
	want.Width, want.Height, want.FPS = 1280, 720, 20
	if f.Defaults() != want || f.Problem() != nil {
		t.Errorf("%+v, %v", f.Defaults(), f.Problem())
	}
	for text, reason := range map[string]string{
		`{"width": 1280,`:                       "JSON",
		`{"width": "wide"}`:                     "JSON",
		``:                                      "JSON",
		`{"width": 3}`:                          "resolution",
		`{"height": 99999}`:                     "resolution",
		`{"fps": -1}`:                           "pictures per second",
		`{"stream": "carrier pigeon"}`:          "stream",
		`{"encoder": "../ffmpeg"}`:              "encoder",
		`{"encoder": ""}`:                       "encoder",
		`{"bitrate_kbps": 1}`:                   "bitrate",
		strings.Repeat(" ", maxFileSize) + `{}`: "too large",
	} {
		path := write(t, text)
		f := Open(path)
		if f.Defaults() != BuiltIn() || f.Stored() || f.Problem() == nil || !strings.Contains(f.Problem().Error(), reason) {
			t.Errorf("%.40s: %+v, stored %v, %v", text, f.Defaults(), f.Stored(), f.Problem())
		}
		if err := f.Set(BuiltIn()); err != nil || f.Problem() != nil || Open(path).Problem() != nil {
			t.Errorf("%.40s: the page cannot repair it: %v", text, err)
		}
	}
}

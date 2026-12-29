package machine

/*
	machine - the settings that suit the computer dezkvmd runs on

	How much video a small board can handle depends on the board, and not on
	who uses it. So what its ports start with is in a file of its own,
	config/machine.json, and not in the settings file. A factory reset and a
	restored backup leave it alone, and a copy of the SD card has it too.

	The file can be written by hand. What it leaves out is as built in:

		{"width": 1280, "height": 720, "fps": 20, "stream": "webrtc", "encoder": "auto", "bitrate_kbps": 4000}
*/

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"sync"
)

// Defaults is how a port shows its picture as long as nobody chose something
// else for that port.
type Defaults struct {
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	FPS         int    `json:"fps"`
	Stream      string `json:"stream"`       // one of Streams
	Encoder     string `json:"encoder"`      // for WebRTC: "auto", or a backend of mod/videnc as "backend:variant"
	BitrateKbps int    `json:"bitrate_kbps"` // for WebRTC
}

// Ways to send the picture.
const (
	MJPEG  = "mjpeg"
	WebRTC = "webrtc"
)

// Limits of the bitrate in kbit/s, as on the page.
const (
	minBitrate = 500
	maxBitrate = 50000
)

const maxFileSize = 64 << 10

// BuiltIn returns the defaults of a machine without the file.
func BuiltIn() Defaults {
	return Defaults{Width: 1920, Height: 1080, FPS: 25, Stream: MJPEG, Encoder: "auto", BitrateKbps: 4000}
}

var encoderPattern = regexp.MustCompile(`^[a-z0-9-]{1,32}(:[a-z0-9-]{1,32})?$`)

// Check reports why the defaults cannot be used.
func (d Defaults) Check() error {
	switch {
	case d.Width < 160 || d.Width > 7680 || d.Height < 120 || d.Height > 4320:
		return fmt.Errorf("%d x %d is not a resolution of a capture card", d.Width, d.Height)
	case d.FPS < 1 || d.FPS > 240:
		return errors.New("the pictures per second must be between 1 and 240")
	case d.Stream != MJPEG && d.Stream != WebRTC:
		return fmt.Errorf("the stream has to be %s or %s, not %q", MJPEG, WebRTC, d.Stream)
	case !encoderPattern.MatchString(d.Encoder):
		return fmt.Errorf("%q is not a video encoder", d.Encoder)
	case d.BitrateKbps < minBitrate || d.BitrateKbps > maxBitrate:
		return fmt.Errorf("the bitrate must be between %d and %d kbit/s", minBitrate, maxBitrate)
	}
	return nil
}

// File is the file with the defaults. A nil *File has the built-in ones.
type File struct {
	path string

	mu      sync.Mutex
	now     Defaults
	stored  bool // there is a file that can be used
	problem error
}

// Open reads the file. A missing file is fine, and one that cannot be used
// does not keep dezkvmd from starting: Problem tells about it.
func Open(path string) *File {
	f := &File{path: path, now: BuiltIn()}
	read, err := readFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		f.problem = err
	default:
		f.now, f.stored = read, true
	}
	return f
}

func readFile(path string) (Defaults, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Defaults{}, err
	}
	if info.Size() > maxFileSize {
		return Defaults{}, errors.New("the file is too large")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Defaults{}, err
	}
	d := BuiltIn()
	if err := json.Unmarshal(raw, &d); err != nil {
		return Defaults{}, fmt.Errorf("the file is not valid JSON: %w", err)
	}
	return d, d.Check()
}

// Defaults returns what the ports of this machine start with.
func (f *File) Defaults() Defaults {
	if f == nil {
		return BuiltIn()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Stored reports whether the defaults come from the file.
func (f *File) Stored() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stored
}

// Problem tells why the file cannot be used, nil if all is well.
func (f *File) Problem() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.problem
}

// Set writes the file.
func (f *File) Set(d Defaults) error {
	if err := d.Check(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, err := json.MarshalIndent(d, "", "\t")
	if err != nil {
		return err
	}
	if err := replaceFile(f.path, append(raw, '\n')); err != nil {
		return fmt.Errorf("the file with the defaults cannot be written: %w", err)
	}
	f.now, f.stored, f.problem = d, true, nil
	return nil
}

// Clear goes back to the built-in defaults and removes the file.
func (f *File) Clear() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the file with the defaults cannot be removed: %w", err)
	}
	f.now, f.stored, f.problem = BuiltIn(), false, nil
	return nil
}

// replaceFile writes the file in one step, so a power cut leaves the old one.
func replaceFile(path string, content []byte) error {
	next := path + ".new"
	file, err := os.OpenFile(next, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(next, path)
	}
	if err != nil {
		_ = os.Remove(next)
	}
	return err
}

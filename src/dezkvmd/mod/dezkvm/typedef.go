package dezkvm

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/keymap"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmaux"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
	"imuslab.com/dezkvm/dezkvmd/mod/machine"
	"imuslab.com/dezkvm/dezkvmd/mod/roothelper"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
	"imuslab.com/dezkvm/dezkvmd/mod/usbcapture"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
	"imuslab.com/dezkvm/dezkvmd/mod/webrtcstream"
)

type UsbKvmPreferences struct {
	Machine string `json:"machine"` // what the remote computer is, one of Machines, "" if nobody said it

	/* HID Preferences */
	InvertScrollDirection    bool   `json:"invert_scroll_direction"`    // Whether to invert the mouse scroll direction
	ScrollSensitivity        uint8  `json:"scroll_sensitivity"`         // Mouse scroll sensitivity
	EnableMouseJiggler       bool   `json:"enable_mouse_jiggler"`       // Whether to enable the mouse jiggler to prevent screen lock
	EnableRelativeMouseMode  bool   `json:"enable_relative_mouse_mode"` // Whether to enable relative mouse mode
	RelativeMouseSensitivity uint8  `json:"relative_mouse_sensitivity"` // Sensitivity for relative mouse movements
	KeyboardLayout           string `json:"keyboard_layout"`            // Layout that the remote computer uses, an ID of mod/keymap
	SwapKeys                 string `json:"swap_keys"`                  // Whether Ctrl and Cmd (Meta) change places: "auto" (if one of the two computers is a Mac), "on" or "off"
	AskOnPaste               bool   `json:"ask_on_paste"`               // Whether to prompt the user when pasting
	MagicKey                 string `json:"magic_key"`                  // event.code of the key that sends combinations (see www/js/magic-key.js), or "off"
	DirectOCRToClipboard     bool   `json:"direct_ocr_to_clipboard"`    // Whether OCR results are copied straight to the clipboard, skipping the result window

	// Key combinations that the page offers, as event.code names of the
	// browser: "ControlLeft+AltLeft+Delete"
	Shortcuts []string `json:"shortcuts"`

	// Video Streaming Preferences. They are stored apart from the others and
	// only if somebody chose them, see video_defaults.go
	StreamingMode       string `json:"streaming_mode"`        // "mjpeg" or "webrtc"
	VideoEncoder        string `json:"video_encoder"`         // videnc backend: auto | intel-vaapi | rkmpp | v4l2m2m | software
	VideoEncoderVariant string `json:"video_encoder_variant"` // v4l2m2m board variant: raspberrypi | orangepi
	VideoBitrateKbps    int    `json:"video_bitrate_kbps"`    // target H.264 bitrate for WebRTC mode
}

// Machines are the kinds of remote computers that the page has settings for.
var Machines = []string{"windows", "mac", "linux", "terminal"}

// DefaultPreferences are those of a new port, on a machine without defaults of
// its own.
func DefaultPreferences() *UsbKvmPreferences {
	video := machine.BuiltIn()
	return &UsbKvmPreferences{
		InvertScrollDirection:    false,
		ScrollSensitivity:        3,
		EnableMouseJiggler:       false,
		EnableRelativeMouseMode:  false,
		RelativeMouseSensitivity: 5,
		KeyboardLayout:           keymap.US.ID,
		SwapKeys:                 "auto",
		AskOnPaste:               true,
		MagicKey:                 "ShiftRight",
		DirectOCRToClipboard:     false,
		Shortcuts:                []string{"ControlLeft+AltLeft+Delete", "AltLeft+Tab", "MetaLeft+KeyL", "ControlLeft+ShiftLeft+Escape"},
		StreamingMode:            video.Stream,
		VideoEncoder:             video.Encoder,
		VideoEncoderVariant:      "",
		VideoBitrateKbps:         video.BitrateKbps,
	}
}

// UsbKvmDeviceInstance is one port unit. It exists as long as its settings
// do, also while the unit is unplugged.
type UsbKvmDeviceInstance struct {
	uuid   string // ID of the port unit, from its AUX chip
	parent *DezkVM
	cancel context.CancelFunc
	done   sync.WaitGroup

	/* Parts, each running on its own (see part.go) */
	keyboardPart *part
	auxPart      *part
	videoPart    *part

	/* USB drive (see drive.go) */
	driveSlot chan struct{} // holds one element while something works on the drive
	driveWake chan struct{}
	uploadsMu sync.Mutex    // guards uploads, also while the drive is unmounted
	uploads   *upload.Store // files on their way to the drive, nil until the first one (see uploads.go)
	receiving receiving

	/* Who watches and controls (see desk.go and webrtc.go) */
	desk           *control.Desk
	statusLED      atomic.Bool // is or will be on
	ledMu          sync.Mutex  // one change of the LED at a time
	webrtcMu       sync.Mutex
	webrtcSession  *webrtcstream.Session // Active WebRTC video session (nil when using MJPEG streaming)
	webrtcClientID string                // Client ID of the page that owns webrtcSession

	mu           sync.Mutex // guards everything below
	preferences  UsbKvmPreferences
	wanted       usbcapture.CaptureResolution // what was chosen, or is usual on this machine
	resolution   usbcapture.CaptureResolution // in use, not every capture card offers every one
	devices      usbtree.Unit                 // what is plugged in now
	notConnected []string                     // parts that the settings switch off, see connections.go
	hub          string                       // USB position, kept while the unit is unplugged
	since        time.Time                    // when devices changed last
	drops        usbtree.Drops

	usbKVMController *kvmhid.Controller   // nil unless the keyboard part runs
	auxMCUController *kvmaux.AuxMcu       // nil unless the AUX part runs
	usbCaptureDevice *usbcapture.Instance // stays while the capture card is away, so streams go on

	firmware  string // version of the AUX chip's firmware, kept while it is away
	auxStatus kvmaux.Status
	keyboard  keyboardHost
	signal    usbcapture.Signal

	sideSince    time.Time // when the drive changed sides last
	driveJob     string    // what is working on the drive, "" if nothing is
	driveGen     string    // the drive that driveID and mountPoint are about
	driveID      string    // partition table ID of the drive
	mountPoint   string    // "" while the drive is not mounted
	driveProblem string    // why the drive is not mounted

	lastView []byte // the last published view, see publish
}

// keyboardHost tells whether a computer uses the unit's keyboard port.
type keyboardHost string

const (
	keyboardHostUnknown keyboardHost = ""
	keyboardHostYes     keyboardHost = "connected"
	keyboardHostNo      keyboardHost = "none"
)

// RuntimeOptions are the things the manager works with.
type RuntimeOptions struct {
	Settings *settings.Store
	Events   *events.Hub
	Jobs     *jobs.Manager
	Root     roothelper.Helper // for mounting and formatting
	SysFS    string            // "/sys" if empty
	Machine  *machine.File     // what suits this computer, nil for the built-in defaults
}

// DezkVM manages all port units.
type DezkVM struct {
	option RuntimeOptions
	cancel context.CancelFunc
	done   sync.WaitGroup
	wake   chan struct{} // look at the USB devices now
	pacer  pacer         // for copies, see transfer.go

	chipInWork atomic.Pointer[string] // USB position of the keyboard chip in work, see chip.go

	mu      sync.RWMutex
	units   map[string]*UsbKvmDeviceInstance
	settled bool // the first scan is complete

	dirtyMu sync.Mutex
	dirty   map[*UsbKvmDeviceInstance]bool
	publish chan struct{}
}

package usbcapture

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/vladimirvivien/go4vl/device"
	"github.com/vladimirvivien/go4vl/v4l2"
	"imuslab.com/dezkvm/dezkvmd/mod/frames"
)

// The capture resolution to open video device
type CaptureResolution struct {
	Width  int
	Height int
	FPS    int
}

func (r CaptureResolution) String() string {
	return fmt.Sprintf("%dx%d with %d pictures per second", r.Width, r.Height, r.FPS)
}

type AudioConfig struct {
	SampleRate     int
	Channels       int
	FrameSize      int
	BytesPerSample int
}

type VideoConfig struct {
	// MJPEG settings
	UseJPEGCompression     bool // Whether to use JPEG compression (if not using H264)
	JPEGCompressionQuality int  // JPEG compression quality (5-80), higher means better quality and larger size

	// H264 settings (WIP)
	UseH264     bool   // Whether to use H264 encoding
	H264Profile string // H264 profile, e.g., 480p, 720p, 1080p
}

type Config struct {
	VideoDeviceName string       // The video device name, e.g., /dev/video0
	AudioDeviceName string       // The audio device name, e.g., /dev/snd
	AudioConfig     *AudioConfig // The audio configuration
	VideoConfig     *VideoConfig // The video configuration
}

type Instance struct {
	/* Runtime configuration */
	Config               *Config
	SupportedResolutions []FormatInfo //The supported resolutions of the video device
	Capturing            bool

	/* Internals */
	/* Video capture device */
	camera             *device.Device
	cameraStartContext context.CancelFunc
	pictures           frames.Board // stays while the camera restarts
	pixfmt             v4l2.FourCCType
	width              int
	height             int
	fps                int
	streamInfo         atomic.Pointer[string]

	/* audio capture device: one consumer at a time (websocket or WebRTC) */
	audioMu             sync.Mutex
	activeAudioConsumer *audioConsumer
	audioStreaming      atomic.Bool // arecord is running

	/* Start, stop and loss of the camera */
	capMu  sync.Mutex  // serialises them
	onLost func(error) // called when the running camera fails

	/* Open video streams */
	watchers atomic.Int32 // MJPEG and WebRTC
	sent     sync.Map     // ID of the page -> *streamCount
}

// streamCount is what one MJPEG stream has sent, for the numbers in the viewer.
type streamCount struct {
	bytes  atomic.Uint64
	frames atomic.Uint64
}

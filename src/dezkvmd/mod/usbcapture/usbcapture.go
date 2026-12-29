package usbcapture

import (
	"fmt"
	"os"
	"slices"
)

// NewInstance creates a new video capture instance
func NewInstance(config *Config) (*Instance, error) {
	if config == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}

	//Check if the video device exists
	if _, err := os.Stat(config.VideoDeviceName); os.IsNotExist(err) {
		return nil, fmt.Errorf("video device %s does not exist", config.VideoDeviceName)
	} else if err != nil {
		return nil, fmt.Errorf("failed to check video device: %w", err)
	}

	//Check if the device file actualy points to a video device
	isValidDevice, err := CheckVideoCaptureDevice(config.VideoDeviceName)
	if err != nil {
		return nil, fmt.Errorf("failed to check video device: %w", err)
	}

	if !isValidDevice {
		return nil, fmt.Errorf("device %s is not a video capture device", config.VideoDeviceName)
	}

	//Get the supported resolutions of the video device
	formatInfo, err := GetV4L2FormatInfo(config.VideoDeviceName)
	if err != nil {
		return nil, fmt.Errorf("failed to get video device format info: %w", err)
	}

	if len(formatInfo) == 0 {
		return nil, fmt.Errorf("no supported formats found for device %s", config.VideoDeviceName)
	}

	return &Instance{
		Config:               config,
		Capturing:            false,
		SupportedResolutions: formatInfo,
	}, nil
}

// GetStreamInfo returns the stream information string
func (i *Instance) GetStreamInfo() string {
	if info := i.streamInfo.Load(); info != nil {
		return *info
	}
	return ""
}

// IsCapturing checks if the camera is currently capturing video
func (i *Instance) IsCapturing() bool {
	return i.Capturing
}

// Watched reports whether somebody gets the video right now.
func (i *Instance) Watched() bool { return i.watchers.Load() > 0 }

// IsAudioStreaming checks if the audio is currently being captured
func (i *Instance) IsAudioStreaming() bool {
	return i.audioStreaming.Load()
}

// RefreshFormats reads the supported resolutions again, for a capture card
// that was replaced by another one.
func (i *Instance) RefreshFormats() error {
	formats, err := GetV4L2FormatInfo(i.Config.VideoDeviceName)
	if err != nil {
		return fmt.Errorf("failed to get video device format info: %w", err)
	}
	if len(formats) == 0 {
		return fmt.Errorf("no supported formats found for device %s", i.Config.VideoDeviceName)
	}
	i.capMu.Lock()
	i.SupportedResolutions = formats
	i.capMu.Unlock()
	return nil
}

// Supports reports whether the capture card offers the resolution.
func (i *Instance) Supports(res CaptureResolution) bool {
	i.capMu.Lock()
	defer i.capMu.Unlock()
	return offers(i.SupportedResolutions, res)
}

// Closest returns what the capture card offers instead of a resolution that it
// does not support. At 1080p the MS2109 has 25 pictures per second, but not 50,
// and the MS2109S the other way round.
func (i *Instance) Closest(want CaptureResolution) CaptureResolution {
	i.capMu.Lock()
	defer i.capMu.Unlock()
	return closest(i.SupportedResolutions, want)
}

// mjpegSizes returns the sizes for MJPEG, the only format that is captured.
// The others have rates of their own.
func mjpegSizes(formats []FormatInfo) []SizeInfo {
	for _, format := range formats {
		if format.Format == "MJPG" {
			return format.Sizes
		}
	}
	return nil
}

func offers(formats []FormatInfo, res CaptureResolution) bool {
	for _, size := range mjpegSizes(formats) {
		if size.Width == res.Width && size.Height == res.Height && slices.Contains(size.FPS, res.FPS) {
			return true
		}
	}
	return false
}

// closest looks for the nearest size first, then for the nearest rate, the
// higher one of two. It returns want if there is nothing to choose from.
func closest(formats []FormatInfo, want CaptureResolution) CaptureResolution {
	distance := func(a, b int) int { return max(a-b, b-a) }
	best, bestSize, bestRate := want, -1, 0
	for _, size := range mjpegSizes(formats) {
		away := distance(size.Width, want.Width) + distance(size.Height, want.Height)
		for _, fps := range size.FPS {
			rate := distance(fps, want.FPS)
			if !usableRate(fps) || bestSize >= 0 && (away > bestSize || away == bestSize && (rate > bestRate || rate == bestRate && fps < best.FPS)) {
				continue
			}
			best, bestSize, bestRate = CaptureResolution{size.Width, size.Height, fps}, away, rate
		}
	}
	return best
}

// usableRate leaves out what is too slow to work with, and 60 pictures per
// second, which Chrome cannot show as MJPEG.
func usableRate(fps int) bool { return fps >= 10 && fps < 60 }

// Close closes the camera device and releases resources
func (i *Instance) Close() error {
	i.StopVideoCapture()
	i.StopAudioStreaming()
	return nil
}

// GetSupportedResolutions returns the supported resolutions of the capture device
func (i *Instance) GetSupportedResolutions() []FormatInfo {
	i.capMu.Lock()
	supported := i.SupportedResolutions
	i.capMu.Unlock()
	var filtered []FormatInfo
	for _, res := range supported {
		var filteredSizes []SizeInfo
		for _, size := range res.Sizes {
			var filteredFPS []int
			for _, fps := range size.FPS {
				if usableRate(fps) {
					filteredFPS = append(filteredFPS, fps)
				}
			}
			if len(filteredFPS) > 0 {
				filteredSizes = append(filteredSizes, SizeInfo{
					Width:  size.Width,
					Height: size.Height,
					FPS:    filteredFPS,
				})
			}
		}
		if len(filteredSizes) > 0 {
			filtered = append(filtered, FormatInfo{
				Format: res.Format,
				Sizes:  filteredSizes,
			})
		}
	}
	return filtered
}

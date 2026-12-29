package usbcapture

/*
	frame_source.go

	The captured pictures for consumers other than the MJPEG stream, which is
	the WebRTC H.264 pipeline in mod/webrtcstream.
*/

import (
	"context"
	"errors"

	"imuslab.com/dezkvm/dezkvmd/mod/frames"
)

// GetCaptureDims returns the active capture width, height and frame rate.
func (i *Instance) GetCaptureDims() (width int, height int, fps int) {
	return i.width, i.height, i.fps
}

// StreamFramesTo delivers the newest picture to fn whenever it is ready for the
// next, until ctx is cancelled or fn returns an error.
func (i *Instance) StreamFramesTo(ctx context.Context, fn func(frame []byte) error) error {
	if !i.Capturing {
		return errors.New("video capture is not running")
	}
	i.watchers.Add(1)
	defer i.watchers.Add(-1)
	for last := (*frames.Frame)(nil); ; {
		picture, err := i.pictures.Next(ctx, last)
		if err != nil {
			return nil
		}
		last = picture
		if err := fn(picture.JPEG); err != nil {
			return err
		}
	}
}

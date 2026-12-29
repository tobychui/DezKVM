package webrtcstream

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"imuslab.com/dezkvm/dezkvmd/mod/videnc"
)

// slowFrames is a capture card that is set to 30 pictures per second, but only
// 10 arrive.
type slowFrames struct{}

func (slowFrames) GetCaptureDims() (int, int, int) { return 320, 240, 30 }

func (slowFrames) StreamFramesTo(ctx context.Context, fn func([]byte) error) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for n := 0; ; n++ {
		img := image.NewRGBA(image.Rect(0, 0, 320, 240))
		for i := range 320 {
			img.Set(i, (i+n*5)%240, color.White)
		}
		var frame bytes.Buffer
		if err := jpeg.Encode(&frame, img, nil); err != nil {
			return err
		}
		if err := fn(frame.Bytes()); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// The clock of the video has to run as fast as the real one, whatever the frame
// rate is.
func TestPicturesHaveTheRealTime(t *testing.T) {
	if !videnc.FFmpegHasEncoder("libx264") {
		t.Skip("libx264 is not available")
	}
	browser, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	if _, err := browser.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	type picture struct {
		at   time.Time
		time uint32
	}
	pictures := make(chan picture, 1000)
	browser.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			p, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if p.Marker { // the last packet of a picture
				pictures <- picture{time.Now(), p.Timestamp}
			}
		}
	})
	offer, err := browser.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(browser)
	if err := browser.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	session, answer, err := StartSession(slowFrames{}, browser.LocalDescription().SDP, Options{Backend: videnc.BackendSoftware, BitrateKbps: 500})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := browser.SetRemoteDescription(*answer); err != nil {
		t.Fatal(err)
	}

	next := func() picture {
		select {
		case p := <-pictures:
			return p
		case <-time.After(15 * time.Second):
			t.Fatal("no picture arrives")
			return picture{}
		}
	}
	for range 5 { // what was waiting at the start comes at once
		next()
	}
	first, last := next(), picture{}
	for range 20 {
		last = next()
	}
	real, stamped := last.at.Sub(first.at), time.Duration(last.time-first.time)*time.Second/90000
	if diff := (stamped - real).Abs(); diff > real/10 {
		t.Errorf("the pictures of %v are stamped as %v", real, stamped)
	}
}

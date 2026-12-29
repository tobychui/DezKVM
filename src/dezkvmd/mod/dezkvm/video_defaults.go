package dezkvm

/*
	video_defaults.go - the video settings of the ports and of the machine

	A port only remembers the video settings that somebody chose and that are
	different from what is usual on this machine. Everything else follows
	config/machine.json, also when that changes later.
*/

import (
	"encoding/json"
	"errors"
	"log"
	"sync"

	"imuslab.com/dezkvm/dezkvmd/mod/machine"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/usbcapture"
)

// storedPreferences leaves out what settings.VideoChoice holds: its fields
// hide those of the preferences and are always empty.
type storedPreferences struct {
	UsbKvmPreferences
	NoMode    *struct{} `json:"streaming_mode,omitempty"`
	NoEncoder *struct{} `json:"video_encoder,omitempty"`
	NoVariant *struct{} `json:"video_encoder_variant,omitempty"`
	NoBitrate *struct{} `json:"video_bitrate_kbps,omitempty"`
}

// readPort returns the preferences of a port and the video settings that
// somebody chose for it.
func readPort(stored settings.Port) (UsbKvmPreferences, settings.VideoChoice, error) {
	prefs, err := readPreferences(stored.Preferences)
	chosen := stored.Video
	if err == nil && chosen == (settings.VideoChoice{}) {
		// Earlier versions stored all of them, chosen or not. New ones leave
		// them out, so they are as built in here.
		chosen = choiceOf(prefs, machine.BuiltIn())
	}
	return prefs, chosen, err
}

// choiceOf returns the video settings that are not the usual ones.
func choiceOf(prefs UsbKvmPreferences, usual machine.Defaults) (c settings.VideoChoice) {
	if prefs.StreamingMode != usual.Stream {
		c.Stream = prefs.StreamingMode
	}
	if prefs.VideoEncoder != usual.Encoder || prefs.VideoEncoderVariant != "" {
		c.Encoder, c.Variant = prefs.VideoEncoder, prefs.VideoEncoderVariant
	}
	if prefs.VideoBitrateKbps != usual.BitrateKbps {
		c.BitrateKbps = prefs.VideoBitrateKbps
	}
	return c
}

// useVideo sets the video settings to what was chosen, and all others to what
// is usual.
func useVideo(prefs *UsbKvmPreferences, chosen settings.VideoChoice, usual machine.Defaults) {
	prefs.StreamingMode, prefs.VideoBitrateKbps = usual.Stream, usual.BitrateKbps
	prefs.VideoEncoder, prefs.VideoEncoderVariant = usual.Encoder, ""
	if chosen.Stream != "" {
		prefs.StreamingMode = chosen.Stream
	}
	if chosen.Encoder != "" || chosen.Variant != "" {
		prefs.VideoEncoder, prefs.VideoEncoderVariant = chosen.Encoder, chosen.Variant
	}
	if chosen.BitrateKbps != 0 {
		prefs.VideoBitrateKbps = chosen.BitrateKbps
	}
}

func resolutionOf(chosen settings.VideoChoice, usual machine.Defaults) usbcapture.CaptureResolution {
	if chosen.Width > 0 && chosen.Height > 0 && chosen.FPS > 0 {
		return usbcapture.CaptureResolution{Width: chosen.Width, Height: chosen.Height, FPS: chosen.FPS}
	}
	return usbcapture.CaptureResolution{Width: usual.Width, Height: usual.Height, FPS: usual.FPS}
}

// storePreferences keeps the preferences of a port. The resolution, which is
// not one of them, stays as it is.
func (d *DezkVM) storePreferences(id string, prefs UsbKvmPreferences) error {
	raw, err := json.Marshal(storedPreferences{UsbKvmPreferences: prefs})
	if err != nil {
		return err
	}
	chosen := choiceOf(prefs, d.option.Machine.Defaults())
	_, err = d.option.Settings.UpdatePort(id, func(p *settings.Port) {
		chosen.Width, chosen.Height, chosen.FPS = p.Video.Width, p.Video.Height, p.Video.FPS
		p.Preferences, p.Video = raw, chosen
	})
	return err
}

// storeResolution remembers the resolution of the port, unless it is the usual
// one.
func (i *UsbKvmDeviceInstance) storeResolution(res usbcapture.CaptureResolution) error {
	if i.temporary() {
		return nil
	}
	if res == resolutionOf(settings.VideoChoice{}, i.parent.option.Machine.Defaults()) {
		res = usbcapture.CaptureResolution{}
	}
	stored, _ := i.parent.option.Settings.Port(i.uuid)
	if v := stored.Video; v.Width == res.Width && v.Height == res.Height && v.FPS == res.FPS {
		return nil
	}
	_, err := i.parent.option.Settings.UpdatePort(i.uuid, func(p *settings.Port) {
		_, p.Video, _ = readPort(*p) // the others may still be stored the old way
		p.Video.Width, p.Video.Height, p.Video.FPS = res.Width, res.Height, res.FPS
	})
	return err
}

// useWantedResolution restarts the capture card if it should use another
// resolution than before.
func (i *UsbKvmDeviceInstance) useWantedResolution() {
	i.mu.Lock()
	c, want, now := i.usbCaptureDevice, i.wanted, i.resolution
	if c == nil {
		i.resolution = want // it will start with that
	}
	i.mu.Unlock()
	if c == nil {
		i.changed()
		return
	}
	if !c.Supports(want) {
		want = c.Closest(want)
	}
	if want == now || i.isOff(settings.Video) {
		return
	}
	if err := i.RestartVideo(); err != nil && i.connected() {
		log.Printf("Port %s: changing the resolution failed: %v\n", i.uuid, err)
	}
	i.changed()
}

// MachineChanged takes over new defaults of the machine. Ports with video
// settings of their own keep them, unless everywhere is set.
func (d *DezkVM) MachineChanged(everywhere bool) error {
	var problems []error
	if everywhere {
		for id, stored := range d.option.Settings.Ports() {
			prefs, _, err := readPort(stored)
			if err != nil {
				continue // the port uses the defaults as it is
			}
			useVideo(&prefs, settings.VideoChoice{}, d.option.Machine.Defaults())
			if err = d.storePreferences(id, prefs); err == nil {
				_, err = d.option.Settings.UpdatePort(id, func(p *settings.Port) { p.Video = settings.VideoChoice{} })
			}
			problems = append(problems, err)
		}
	}
	var cards sync.WaitGroup
	for _, i := range d.instances() {
		i.loadPreferences()
		i.changed()
		cards.Go(i.useWantedResolution)
	}
	cards.Wait()
	return errors.Join(problems...)
}

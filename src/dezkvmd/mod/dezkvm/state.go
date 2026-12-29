package dezkvm

/*
	state.go - what the page shows of a port unit
*/

import (
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmaux"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/usbcapture"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

// PortState sums up a whole port unit.
type PortState string

const (
	PortDisconnected PortState = "disconnected"
	PortStarting     PortState = "starting"
	PortReady        PortState = "ready"
	PortLimited      PortState = "limited" // some parts work
	PortFailed       PortState = "failed"  // no part works
)

// PartView is the state of one part.
type PartView struct {
	State  PartState `json:"state"`
	Reason string    `json:"reason,omitempty"`
}

// Lights are the front panel LEDs of the remote computer.
type Lights struct {
	Power bool `json:"power"`
	HDD   bool `json:"hdd"`
}

// PortView is one entry of /api/v1/instances and the data of a "port" event.
type PortView struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
	// NotConnected are the parts that the settings switch off
	NotConnected []string `json:"not_connected"`
	Temporary    bool     `json:"temporary,omitempty"` // the AUX chip did not answer yet, nothing is stored

	State   PortState           `json:"state"`
	Parts   map[string]PartView `json:"parts"` // keyboard, power, video, sound, drive
	Warning *usbtree.Warning    `json:"warning,omitempty"`

	Signal       usbcapture.Signal `json:"signal"`        // "ok", "none" or "" (not known)
	KeyboardHost keyboardHost      `json:"keyboard_host"` // "connected", "none" or "" (not known)
	Lights       Lights            `json:"lights"`
	Control      control.View      `json:"control"`
	People       []control.Someone `json:"people"` // who has the port open
	DriveJob     string            `json:"drive_job,omitempty"`
	Receiving    bool              `json:"receiving,omitempty"` // files are being uploaded to the drive
	DriveOnStart string            `json:"drive_on_start"`
	WakeMAC      string            `json:"wake_mac"` // for Wake-on-LAN, "" if it is not set up
	Layout       string            `json:"keyboard_layout"`
	Machine      string            `json:"machine"` // what the remote computer is, one of Machines or ""
	USBPath      string            `json:"usb_path"`
	Firmware     string            `json:"firmware"` // of the AUX chip

	VideoCaptureDev       string                       `json:"video_capture_dev"`
	AudioCaptureDev       string                       `json:"audio_capture_dev"`
	VideoResolutionWidth  int                          `json:"video_resolution_width"`
	VideoResolutionHeight int                          `json:"video_resolution_height"`
	VideoFramerate        int                          `json:"video_framerate"`
	AudioSampleRate       int                          `json:"audio_sample_rate"`
	AudioChannels         int                          `json:"audio_channels"`
	StreamInfo            string                       `json:"stream_info"`
	UsbKvmDevice          string                       `json:"usb_kvm_device"`
	AuxMcuDevice          string                       `json:"aux_mcu_device"`
	StorageDevice         string                       `json:"storage_device"`
	StorageUUID           string                       `json:"storage_uuid"`
	StorageBrowsable      bool                         `json:"storage_browsable"`
	MassStorageSide       kvmaux.USB_mass_storage_side `json:"usb_mass_storage_side"`
}

// View describes the unit. It asks no device, so it is quick.
func (i *UsbKvmDeviceInstance) View() PortView {
	stored, _ := i.parent.option.Settings.Port(i.uuid)
	audio := usbcapture.GetDefaultAudioConfig()
	now := time.Now()

	i.mu.Lock()
	v := PortView{
		UUID:                  i.uuid,
		Temporary:             i.temporary(),
		Warning:               i.drops.Warning(now),
		Signal:                i.signal,
		KeyboardHost:          i.keyboard,
		NotConnected:          append([]string{}, i.notConnected...),
		Lights:                i.lightsLocked(i.auxStatus),
		DriveJob:              i.driveJob,
		Receiving:             i.receiving.on.Load(),
		DriveOnStart:          stored.DriveOnStart,
		WakeMAC:               stored.WakeMAC,
		Layout:                i.preferences.KeyboardLayout,
		Machine:               i.preferences.Machine,
		USBPath:               i.hub,
		Firmware:              i.firmware,
		VideoCaptureDev:       i.devices.Video.Name,
		AudioCaptureDev:       i.devices.Sound.Name,
		VideoResolutionWidth:  i.resolution.Width,
		VideoResolutionHeight: i.resolution.Height,
		VideoFramerate:        i.resolution.FPS,
		AudioSampleRate:       audio.SampleRate,
		AudioChannels:         audio.Channels,
		UsbKvmDevice:          i.devices.Serial.Name,
		AuxMcuDevice:          i.devices.AUX.Name,
		StorageDevice:         i.diskLocked().Name,
		StorageUUID:           i.driveID,
		StorageBrowsable:      i.mountPoint != "" && i.driveGen == i.diskLocked().Gen,
		MassStorageSide:       i.auxStatus.USBSide,
	}
	connected := i.devices != usbtree.Unit{}
	drive := driveView{
		here:    i.diskLocked().Name != "",
		side:    i.auxStatus.USBSide,
		known:   stored.HasDrive,
		problem: i.driveProblem,
		waiting: now.Sub(i.since) < driveMissingAfter || now.Sub(i.sideSince) < driveMissingAfter || i.driveJob != "",
	}
	capture := i.usbCaptureDevice
	i.mu.Unlock()

	v.Name = i.name()
	v.Control, v.People = i.desk.View(), i.desk.People()
	if capture != nil && v.VideoCaptureDev != "" {
		v.StreamInfo = capture.GetStreamInfo()
	}
	v.Parts = map[string]PartView{
		"keyboard": viewOf(i.keyboardPart, "The keyboard chip is not found"),
		"power":    viewOf(i.auxPart, "The AUX chip is not found or does not answer"),
		"video":    viewOf(i.videoPart, "The capture card is not found"),
	}
	if v.Parts["video"].State == PartReady {
		v.Parts["sound"] = soundView(v.AudioCaptureDev)
	}
	if view, shown := drive.view(); shown {
		v.Parts["drive"] = view
	}
	for _, name := range v.NotConnected {
		if name == settings.Drive {
			delete(v.Parts, name)
		} else if name != settings.Power { // that is the AUX chip, which does more
			v.Parts[name] = PartView{PartOff, offReason}
			if name == settings.Video {
				v.Parts[settings.Sound] = PartView{PartOff, offReason} // it comes with the picture
			}
		}
	}
	v.State = sumUp(v.Parts, connected, i.parent.isSettled())
	return v
}

func viewOf(p *part, absent string) PartView {
	state, reason := p.State()
	if state == PartAbsent {
		reason = absent
	}
	return PartView{state, reason}
}

func soundView(device string) PartView {
	if device == "" {
		return PartView{PartAbsent, "The capture card has no sound device"}
	}
	return PartView{PartReady, ""}
}

// driveView holds what decides about the state of the USB drive.
type driveView struct {
	here    bool // plugged into this host
	side    kvmaux.USB_mass_storage_side
	known   bool   // this unit had a drive before
	problem string // why it is not mounted
	waiting bool   // it may still show up
}

// view returns false for a unit that never had a drive.
func (d driveView) view() (PartView, bool) {
	switch {
	case d.here:
		return PartView{PartReady, d.problem}, true
	case !d.known:
		return PartView{}, false
	case d.side == kvmaux.USB_MASS_STORAGE_REMOTE:
		return PartView{PartReady, ""}, true
	case d.waiting:
		return PartView{PartStarting, ""}, true
	default:
		return PartView{PartAbsent, "The USB drive does not show up"}, true
	}
}

// sumUp derives the state of a unit from its parts. A missing sound device
// does not count, and neither does what is switched off.
func sumUp(parts map[string]PartView, connected, settled bool) PortState {
	if !connected {
		if !settled {
			return PortStarting // the first USB scan is still running
		}
		return PortDisconnected
	}
	working, starting, broken := 0, 0, 0
	for name, p := range parts {
		switch {
		case name == "sound", p.State == PartOff:
		case p.State == PartReady:
			if name != "drive" { // a drive alone is of no use
				working++
			}
		case p.State == PartStarting:
			starting++
		default:
			broken++
		}
	}
	switch {
	case broken > 0 && working > 0:
		return PortLimited
	case starting > 0:
		return PortStarting
	case broken > 0:
		return PortFailed
	}
	return PortReady
}

/* ---- Events ---- */

func (i *UsbKvmDeviceInstance) publish(kind string, data any) {
	i.parent.option.Events.Publish(events.Event{Type: kind, Port: i.uuid, Data: data})
}

func (i *UsbKvmDeviceInstance) publishLights(s kvmaux.Status) {
	i.mu.Lock()
	lights := i.lightsLocked(s)
	i.mu.Unlock()
	i.publish("lights", lights)
}

// publishView sends the unit to the open pages if it changed since the last
// time.
func (i *UsbKvmDeviceInstance) publishView() {
	v := i.View()
	compare := v
	compare.Lights = Lights{} // these have their own event
	raw, err := json.Marshal(compare)
	if err != nil {
		return
	}
	i.mu.Lock()
	same := bytes.Equal(raw, i.lastView)
	i.lastView = raw
	i.mu.Unlock()
	if !same {
		i.publish("port", v)
	}
}

// SentMJPEG returns how much the MJPEG stream of a page has sent so far. With
// WebRTC the browser counts by itself.
func (d *DezkVM) SentMJPEG(uuid, client string) (bytes, frames uint64) {
	i, err := d.GetInstanceByUUID(uuid)
	if err != nil {
		return 0, 0
	}
	i.mu.Lock()
	capture := i.usbCaptureDevice
	i.mu.Unlock()
	if capture == nil {
		return 0, 0
	}
	return capture.Sent(client)
}

// Views describes all units, sorted by name.
func (d *DezkVM) Views() []PortView {
	views := []PortView{}
	for _, i := range d.instances() {
		views = append(views, i.View())
	}
	sort.SliceStable(views, func(a, b int) bool {
		if views[a].Name != views[b].Name {
			return nameLess(views[a].Name, views[b].Name)
		}
		return views[a].UUID < views[b].UUID
	})
	return views
}

// nameLess sorts "KVM Port 2" before "KVM Port 10".
func nameLess(a, b string) bool {
	textA, numberA := splitNumber(strings.ToLower(a))
	textB, numberB := splitNumber(strings.ToLower(b))
	if textA != textB {
		return textA < textB
	}
	return numberA < numberB
}

func splitNumber(s string) (string, int) {
	text := strings.TrimRight(s, "0123456789")
	number, _ := strconv.Atoi(s[len(text):])
	return text, number
}

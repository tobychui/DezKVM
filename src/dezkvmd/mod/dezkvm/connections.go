package dezkvm

/*
	connections.go - what the settings of a port say is not connected

	A small computer often has no pins for the power buttons, and not every
	port needs its USB drive or its sound. Such a part can be switched off in
	the settings of the port. Then it is not used at all: its device is not
	opened, the pages do not offer it, and agents and scripts get to know that
	it is not connected instead of pressing a button that has no cable.

	The AUX chip also moves the USB drive and holds the ID of the unit, so it
	goes on when the power buttons are off.
*/

import (
	"errors"
	"slices"

	"imuslab.com/dezkvm/dezkvmd/mod/kvmaux"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

// PartOff is the state of a part that the settings say is not connected.
const PartOff PartState = "off"

const offReason = "Switched off in the settings of this port"

var offNames = map[string]string{
	settings.Video: "the screen", settings.Keyboard: "keyboard and mouse", settings.Sound: "the sound",
	settings.Drive: "the USB drive", settings.Power: "the power buttons",
}

// errOff is returned for a part that is switched off.
type errOff string

func (e errOff) Error() string {
	return "switched off in the settings of this port: " + offNames[string(e)]
}

// IsNotConnected reports whether a part is switched off in the settings.
func IsNotConnected(err error) bool { return errors.As(err, new(errOff)) }

func (i *UsbKvmDeviceInstance) isOff(part string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Contains(i.notConnected, part)
}

// needs returns an error if the part is switched off.
func (i *UsbKvmDeviceInstance) needs(part string) error {
	if i.isOff(part) {
		return errOff(part)
	}
	return nil
}

// diskLocked returns the USB drive if this host may use it. The caller has
// locked mu.
func (i *UsbKvmDeviceInstance) diskLocked() usbtree.Node {
	if slices.Contains(i.notConnected, settings.Drive) {
		return usbtree.Node{}
	}
	return i.devices.Disk
}

func (i *UsbKvmDeviceInstance) lightsLocked(s kvmaux.Status) Lights {
	if slices.Contains(i.notConnected, settings.Power) {
		return Lights{} // nothing drives these inputs
	}
	return Lights{Power: s.PowerLEDOn, HDD: s.HDDLEDOn}
}

// loadConnections takes over what the settings say.
func (i *UsbKvmDeviceInstance) loadConnections() {
	stored, _ := i.parent.option.Settings.Port(i.uuid)
	i.mu.Lock()
	same := slices.Equal(i.notConnected, stored.NotConnected)
	i.notConnected = stored.NotConnected
	c, status := i.usbKVMController, i.auxStatus
	i.mu.Unlock()
	if same {
		return
	}
	if c != nil && i.isOff(settings.Keyboard) {
		_ = c.ReleaseEverything() // no key stays down on the computer
	}
	i.useDevices()
	i.publishLights(status)
	i.changed()
}

// useDevices gives the parts what they run on.
func (i *UsbKvmDeviceInstance) useDevices() {
	i.mu.Lock()
	u, off := i.devices, i.notConnected
	i.mu.Unlock()
	if slices.Contains(off, settings.Keyboard) {
		u.Serial = usbtree.Node{}
	}
	if slices.Contains(off, settings.Video) {
		u.Video = usbtree.Node{}
	}
	if slices.Contains(off, settings.Video) || slices.Contains(off, settings.Sound) {
		u.Sound = usbtree.Node{} // it comes with the picture
	}
	i.keyboardPart.use(devices{main: u.Serial})
	i.auxPart.use(devices{main: u.AUX})
	i.videoPart.use(devices{main: u.Video, sound: u.Sound})
	i.wakeDrive()
}

// ChangePortSettings stores new settings of a port and applies them. It fails
// while something works on a USB drive that would be switched off.
func (d *DezkVM) ChangePortSettings(uuid string, change func(*settings.Port)) error {
	i, err := d.GetInstanceByUUID(uuid)
	if err != nil { // only its settings are left
		_, err = d.option.Settings.UpdatePort(uuid, change)
		return err
	}
	next, _ := d.option.Settings.Port(uuid)
	change(&next)
	if slices.Contains(next.NotConnected, settings.Drive) && !i.isOff(settings.Drive) {
		release, err := i.takeFromUploads(jobEject)
		if err != nil {
			return err
		}
		defer release() // then runDrive unmounts it
	}
	if _, err := d.option.Settings.UpdatePort(uuid, change); err != nil {
		return err
	}
	i.loadConnections()
	i.changed()
	return nil
}

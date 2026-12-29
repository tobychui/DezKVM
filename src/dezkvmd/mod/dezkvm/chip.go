package dezkvm

/*
	chip.go - the keyboard chips behind this host, for the developer settings

	A port unit that somebody built has a new chip, which has to be set up once.
	The work on a chip needs its serial port, so the keyboard part of the port
	stops meanwhile and starts again afterwards.
*/

import (
	"context"
	"errors"
	"fmt"

	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

var (
	// ErrChipBusy refuses a second work on a chip at the same time.
	ErrChipBusy = errors.New("another keyboard chip is being worked on, wait a moment")

	errChipTaken = errors.New("the keyboard chip is being worked on in the developer settings")
)

// KeyboardChip is where a keyboard chip is. Whether there really is one, only
// shows when it is asked.
type KeyboardChip struct {
	Path   string `json:"path"`   // USB position of its serial adapter
	Device string `json:"device"` // e.g. /dev/ttyUSB0
	Port   string `json:"port"`   // UUID of the port unit, "" for an adapter that is not part of one
}

// KeyboardChips lists all serial adapters, also those that are not part of a
// port unit: the one of a half finished unit is alone.
func (d *DezkVM) KeyboardChips() []KeyboardChip {
	owners := map[string]string{}
	for _, i := range d.instances() {
		i.mu.Lock()
		owners[i.devices.Serial.Path] = i.uuid
		i.mu.Unlock()
	}
	chips := []KeyboardChip{}
	for _, n := range usbtree.Scan(d.option.SysFS).Nodes {
		if n.Kind == usbtree.Serial {
			chips = append(chips, KeyboardChip{Path: n.Path, Device: n.Name, Port: owners[n.Path]})
		}
	}
	return chips
}

// UseKeyboardChip runs work, which has the serial port of a chip for itself.
func (d *DezkVM) UseKeyboardChip(path string, work func(KeyboardChip, kvmhid.Opener) error) error {
	var chip *KeyboardChip
	for _, c := range d.KeyboardChips() {
		if c.Path == path {
			chip = &c
		}
	}
	if chip == nil {
		return fmt.Errorf("there is no keyboard chip at USB %s any more", path)
	}
	if !d.chipInWork.CompareAndSwap(nil, &chip.Path) {
		return ErrChipBusy
	}
	unit, _ := d.GetInstanceByUUID(chip.Port)
	defer func() {
		d.chipInWork.Store(nil)
		if unit != nil {
			ctx, cancel := context.WithTimeout(context.Background(), restartTimeout)
			defer cancel()
			_ = unit.keyboardPart.restart(ctx) // the port shows what is wrong with it
		}
	}()
	if unit != nil {
		if err := unit.stopKeyboard(); err != nil {
			return err
		}
	}
	return work(*chip, kvmhid.SerialPort(chip.Device))
}

// stopKeyboard makes the keyboard part let go of the chip that is in work. It
// cannot start now, see keyboardDriver.start, so starting it again ends it.
func (i *UsbKvmDeviceInstance) stopKeyboard() error {
	ctx, cancel := context.WithTimeout(context.Background(), restartTimeout)
	defer cancel()
	for range 3 { // a start that was already on its way may succeed once
		if err := i.keyboardPart.restart(ctx); err != nil {
			if ctx.Err() != nil {
				break
			}
			return nil
		}
	}
	return errors.New("the port does not let go of its keyboard chip")
}

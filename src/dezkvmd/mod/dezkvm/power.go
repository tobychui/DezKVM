package dezkvm

/*
	power.go - the buttons on the front of the remote computer
*/

import (
	"fmt"
	"log"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

// Button is a press on the power or reset button.
type Button string

const (
	PowerClick Button = "power_click" // switches on, or asks the system to shut down
	PowerHold  Button = "power_hold"  // switches off at once
	ResetClick Button = "reset_click"
)

// buttonTimes is how long the buttons are held down.
var buttonTimes = map[Button]time.Duration{
	PowerClick: 300 * time.Millisecond,
	PowerHold:  6 * time.Second,
	ResetClick: 300 * time.Millisecond,
}

// PressButton presses a button and returns when it is released again.
func (i *UsbKvmDeviceInstance) PressButton(b Button) error {
	hold, ok := buttonTimes[b]
	if !ok {
		return fmt.Errorf("there is no button %q", b)
	}
	if err := i.needs(settings.Power); err != nil {
		return err
	}
	mcu, err := i.auxController()
	if err != nil {
		return err
	}
	// The firmware times the press and releases the button by itself, so a
	// crash or disconnect here can never leave the button held down.
	pulse := mcu.PulsePowerButton
	if b == ResetClick {
		pulse = mcu.PulseResetButton
	}
	if err := pulse(hold); err != nil {
		// Make sure nothing stays pressed if the command partially registered
		_ = mcu.ReleaseButtons()
		return err
	}
	time.Sleep(hold)
	log.Printf("Port %s: pressed %s\n", i.uuid, b)
	return nil
}

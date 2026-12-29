package kvmhid

/*
	setup.go - preparing and resetting the CH9329 keyboard chip of a port unit

	The chip stores its settings and uses new ones after a restart. A new chip
	runs at 9600 baud, a port unit needs 115200 baud and mode 2 (keyboard and
	mouse). The commands are in the "communication protocol" in datasheets/.

	Setting it up sends the same as configure_chip.sh. The way to reset a chip
	that does not answer any more, with a wire at its DEF pin, is from
	https://github.com/hartzell/dezkvm-go-resetter (GPL-3.0). The page shows
	it, see www/js/host-developer.js.
*/

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	tserial "github.com/tarm/serial"
)

// Opener opens the serial port of a chip at a speed. A read that gets nothing
// returns after wait.
type Opener func(baud int, wait time.Duration) (io.ReadWriteCloser, error)

// SerialPort opens a device such as /dev/ttyUSB0.
func SerialPort(name string) Opener {
	return func(baud int, wait time.Duration) (io.ReadWriteCloser, error) {
		port, err := tserial.OpenPort(&tserial.Config{Name: name, Baud: baud, Size: 8, Parity: tserial.ParityNone, ReadTimeout: wait})
		if err != nil {
			return nil, err
		}
		return port, nil
	}
}

// ErrNoAnswer is a chip that is silent at every speed.
var ErrNoAnswer = errors.New("the keyboard chip does not answer")

const (
	workingBaudRate = 115200
	workingMode     = 2 // keyboard and mouse
	defaultMode     = 0 // the same and a custom device; units set up before March 2026 have it
	settingsSize    = 50

	cmdGetUSBName  = 0x0A
	cmdSetDefaults = 0x0C // back to the factory settings

	usbManufacturer = 0
	usbProduct      = 1

	setupTries = 3
)

var (
	// The speeds a chip can be set to, the likely ones first
	chipSpeeds = []int{workingBaudRate, fallbackBaudRate, 57600, 38400, 19200, 4800, 2400, 1200}
	// The computer finds the chip again meanwhile
	chipRestartTime = 2 * time.Second
	setupPause      = 500 * time.Millisecond
)

// ChipState is what a keyboard chip says about itself.
type ChipState struct {
	Baud     int    `json:"baud"` // at which it answers now, 0 if it does not
	Version  string `json:"version"`
	Computer bool   `json:"computer"` // uses it as keyboard and mouse

	// What is stored. A chip that was not restarted still works with the old settings.
	Settings     string `json:"settings"` // all bytes, in hex
	StoredBaud   int    `json:"stored_baud"`
	Mode         int    `json:"mode"`
	USBID        string `json:"usb_id"`
	Manufacturer string `json:"manufacturer"`
	Product      string `json:"product"`
	Right        bool   `json:"right"` // a port unit works with these settings
}

// ReadChip asks a chip for its state and changes nothing. A chip that does not
// answer is not an error.
func ReadChip(open Opener) (ChipState, error) {
	c, err := findChip(open)
	if errors.Is(err, ErrNoAnswer) {
		return ChipState{}, nil
	}
	if err != nil {
		return ChipState{}, err
	}
	defer c.Close()
	return c.chipState()
}

// SetUpChip stores the settings that a port unit needs. It returns the state
// before and after that. The one before is empty if it could not be read.
func SetUpChip(open Opener) (before, after ChipState, err error) {
	return changeChip(open, func(c *Controller) error {
		if err := retry(c.ConfigureChipTo115200); err != nil {
			return fmt.Errorf("storing the settings failed: %w", err)
		}
		err := retry(func() error { _, err := c.WriteChipProperties(); return err })
		if err != nil {
			return fmt.Errorf("the speed is set, but storing the USB names failed: %w", err)
		}
		return nil
	})
}

// ResetChip brings back the factory settings. Afterwards the chip has to be
// set up again.
func ResetChip(open Opener) (before, after ChipState, err error) {
	return changeChip(open, func(c *Controller) error {
		if err := retry(func() error { return c.order(cmdSetDefaults) }); err != nil {
			return fmt.Errorf("the reset failed: %w", err)
		}
		return nil
	})
}

func changeChip(open Opener, change func(*Controller) error) (before, after ChipState, err error) {
	c, err := findChip(open)
	if err != nil {
		return before, after, err
	}
	before, _ = c.chipState() // a reset is for chips with a problem, so go on without
	if err = change(c); err == nil {
		_ = c.ChipSoftReset() // the state shows whether that was enough
	}
	c.Close()
	if err != nil {
		return before, after, err
	}
	for range setupTries {
		time.Sleep(chipRestartTime)
		if after, err = ReadChip(open); err == nil && after.Baud != 0 {
			break
		}
	}
	if err != nil {
		err = fmt.Errorf("it is done, but the chip cannot be read afterwards: %w", err)
	}
	return before, after, err
}

// findChip opens the port at the speed at which the chip answers. Unlike
// Connect it does not restart the chip.
func findChip(open Opener) (*Controller, error) {
	for _, baud := range chipSpeeds {
		answers, err := probe(open, baud)
		if err != nil {
			return nil, err
		}
		if !answers {
			continue
		}
		port, err := open(baud, readTimeout)
		if err != nil {
			return nil, err
		}
		c := NewHIDController(&Config{BaudRate: baud, ScrollSensitivity: 1})
		c.Attach(port)
		return c, nil
	}
	return nil, ErrNoAnswer
}

// chipState asks a chip that was found for everything the page shows.
func (c *Controller) chipState() (ChipState, error) {
	s := ChipState{Baud: c.Config.BaudRate}
	var stored []byte
	err := retry(func() error {
		info, err := c.GetChipInfo()
		if err != nil {
			return err
		}
		s.Computer = info.HostConnected
		s.Version = fmt.Sprintf("1.%d", info.Version&0x0F) // 0x31 is 1.1
		stored, err = c.GetChipCurrentConfiguration()
		return err
	})
	if err != nil {
		return ChipState{}, fmt.Errorf("reading the keyboard chip failed: %w", err)
	}
	stored = stored[:settingsSize]
	s.Settings = fmt.Sprintf("% X", stored)
	s.Mode = int(stored[0] & 0x7F) // the highest bit: set by the pins of the chip
	s.StoredBaud = int(binary.BigEndian.Uint32(stored[3:7]))
	s.USBID = fmt.Sprintf("%04x:%04x", binary.LittleEndian.Uint16(stored[11:13]), binary.LittleEndian.Uint16(stored[13:15]))
	s.Right = s.StoredBaud == workingBaudRate && (s.Mode == workingMode || s.Mode == defaultMode)
	s.Manufacturer, s.Product = c.usbName(usbManufacturer), c.usbName(usbProduct)
	return s, nil
}

// usbName returns a name that the chip shows to the computer, "" if it has
// none of its own.
func (c *Controller) usbName(which byte) string {
	reply, err := c.ask(cmdGetUSBName, which)
	if err != nil || len(reply) < 2 || len(reply) < 2+int(reply[1]) {
		return ""
	}
	name := reply[2 : 2+int(reply[1])]
	for _, b := range name {
		if b < 0x20 || b > 0x7E {
			return "" // was never written
		}
	}
	return string(name)
}

// ask sends a command and returns the data of the reply.
func (c *Controller) ask(cmd byte, data ...byte) ([]byte, error) {
	packet := append([]byte{0x57, 0xAB, 0x00, cmd, byte(len(data))}, data...)
	return c.transact(append(packet, calcChecksum(packet)), cmd, hidConfigReplyTimeout)
}

// order sends a command whose reply only says whether it worked.
func (c *Controller) order(cmd byte) error {
	reply, err := c.ask(cmd)
	if err == nil && len(reply) > 0 && reply[0] != 0 {
		err = fmt.Errorf("the chip answers with error 0x%02X", reply[0])
	}
	return err
}

// retry repeats a command that the chip sometimes misses.
func retry(command func() error) error {
	var err error
	for i := range setupTries {
		if i > 0 {
			time.Sleep(setupPause)
		}
		if err = command(); err == nil {
			return nil
		}
	}
	return err
}

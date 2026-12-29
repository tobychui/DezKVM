package main

import (
	"fmt"
	"log"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
)

/*
	configure.go

	Command line tools for the CH9329 keyboard chip. dezkvmd must not be
	running, and -device selects the chip if there is more than one.
*/

const (
	factoryBaudRate = 9600
	workingBaudRate = 115200
	chipTries       = 3
)

// openChip connects to the chip. baud 0 means the given default.
func openChip(device string, baud, defaultBaud int) (*kvmhid.Controller, error) {
	if baud == 0 {
		baud = defaultBaud
	}
	log.Printf("Using the keyboard chip on %s at %d baud (choose another one with -device and -baud)\n", device, baud)
	chip := kvmhid.NewHIDController(&kvmhid.Config{
		PortName:          device,
		BaudRate:          baud,
		ScrollSensitivity: 0x01, // Set mouse scroll sensitivity
	})
	if err := chip.Connect(); err != nil {
		return nil, fmt.Errorf("cannot open %s: %w", device, err)
	}
	return chip, nil
}

// tryChip repeats a command that the chip sometimes misses.
func tryChip(what string, command func() error) error {
	var err error
	for i := 1; i <= chipTries; i++ {
		time.Sleep(time.Second) // Wait for the chip to be ready
		if err = command(); err == nil {
			return nil
		}
		log.Printf("Attempt %d of %d to %s failed: %v\n", i, chipTries, what, err)
	}
	return fmt.Errorf("failed to %s: %w", what, err)
}

// configureChip prepares a new chip: 115200 baud and the USB properties.
func configureChip(device string, baud int) error {
	chip, err := openChip(device, baud, factoryBaudRate)
	if err != nil {
		return err
	}
	defer chip.Close()
	log.Printf("Updating chip baudrate to %d...\n", workingBaudRate)
	if err := tryChip("set the baud rate", chip.ConfigureChipTo115200); err != nil {
		return err
	}
	return writeChipProperties(chip)
}

// updateChipProperties writes only the USB properties.
func updateChipProperties(device string, baud int) error {
	chip, err := openChip(device, baud, workingBaudRate)
	if err != nil {
		return err
	}
	defer chip.Close()
	return writeChipProperties(chip)
}

func writeChipProperties(chip *kvmhid.Controller) error {
	log.Println("Setting chip USB device properties...")
	err := tryChip("write the USB properties", func() error {
		_, err := chip.WriteChipProperties()
		return err
	})
	if err != nil {
		return err
	}
	log.Println("Configuration command sent. Unplug the device and plug it back in to apply the changes.")
	return nil
}

// printChipConfiguration shows the current configuration of the chip.
func printChipConfiguration(device string, baud int) error {
	chip, err := openChip(device, baud, workingBaudRate)
	if err != nil {
		return err
	}
	defer chip.Close()
	return tryChip("read the configuration", func() error {
		data, err := chip.GetChipCurrentConfiguration()
		if err == nil {
			fmt.Printf("Current Chip Configuration: %x\n", data)
		}
		return err
	})
}

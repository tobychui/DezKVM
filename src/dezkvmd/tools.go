package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os/exec"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/usbcapture"
)

func handle_debug_tool() error {
	switch *tool {
	case "dependency-precheck":
		err := run_dependency_precheck()
		if err != nil {
			return err
		}
	case "list-usbkvm-json":
		jsonData, err := json.MarshalIndent(dezkvm.Discover(), "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(jsonData))
	case "audio-devices":
		err := list_all_audio_devices()
		if err != nil {
			return err
		}
	case "list-usbkvm":
		list_usb_kvm_devcies()
	default:
		return fmt.Errorf("please specify a valid tool with -tool option")
	}
	return nil
}

// run_dependency_precheck checks if required dependencies are available in the system
func run_dependency_precheck() error {
	log.Println("Running precheck...")
	// Dependencies of USB capture card
	if _, err := exec.LookPath("v4l2-ctl"); err != nil {
		return fmt.Errorf("v4l2-ctl not found in PATH")
	}
	if _, err := exec.LookPath("arecord"); err != nil {
		return fmt.Errorf("arecord not found in PATH")
	}
	log.Println("v4l2-ctl and arecord found in PATH.")

	// Dependencies of the mass-storage format tool. These are only needed when
	// the format feature is used, so a missing tool is a warning, not an error.
	storageTools := []string{"lsblk", "wipefs", "parted", "partprobe", "mkfs.vfat", "mkfs.exfat", "mkfs.ext4", "mkfs.ntfs"}
	for _, tool := range storageTools {
		if _, err := exec.LookPath(tool); err != nil {
			log.Printf("Warning: %s not found in PATH; the USB format tool may not work for all filesystems\n", tool)
		}
	}

	// ffmpeg powers the WebRTC H.264 streaming mode (all encoder backends).
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		log.Println("Warning: ffmpeg not found in PATH; WebRTC streaming mode will be unavailable (MJPEG still works)")
	}
	return nil
}

// list_usb_kvm_devcies lists all port units and their devices
func list_usb_kvm_devcies() {
	units := dezkvm.Discover()
	log.Printf("%d port unit(s) found\n", len(units))
	for _, u := range units {
		id := u.UUID
		if id == "" {
			id = "unknown, its AUX chip did not answer (is dezkvmd running?)"
		}
		log.Printf("Port unit at USB %s, UUID %s\n", u.Hub, id)
		for _, part := range []struct{ name, device string }{
			{"Keyboard chip", u.Serial.Name}, {"AUX chip", u.AUX.Name}, {"Video", u.Video.Name},
			{"Sound", u.Sound.Name}, {"USB drive", u.Disk.Name},
		} {
			if part.device == "" {
				part.device = "not found"
			}
			log.Printf(" - %s: %s\n", part.name, part.device)
		}
	}
}

// list_all_audio_devices lists all available audio capture devices
func list_all_audio_devices() error {
	log.Println("Starting in List Audio Devices mode...")
	// Get the audio devices
	path, err := usbcapture.FindHDMICapturePCMPath()
	if err != nil {
		return err
	}
	log.Printf("Found HDMI capture PCM path: %s\n", path)
	// List all audio capture devices
	captureDevs, err := usbcapture.ListCaptureDevices()
	if err != nil {
		return err
	}
	log.Println("Available audio capture devices:")
	for _, dev := range captureDevs {
		log.Printf(" - %s\n", dev)
	}
	return nil
}

package usbtree

/*
	usbtree - finds port units in the USB tree

	A port unit is a USB hub with an AUX chip (/dev/ttyACM*), a keyboard chip
	(/dev/ttyUSB*), a capture card (video and sound) and a switchable USB drive
	behind it. scan.go reads which devices are connected, only from sysfs and
	without opening any of them. group.go sorts them into units. drops.go counts
	lost connections, which point to a bad cable or too little power.
*/

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Kind of a device node.
type Kind string

const (
	Serial Kind = "serial" // ttyUSB: CH340 in front of the keyboard chip
	ACM    Kind = "acm"    // ttyACM: AUX chip, but also displays and foreign devices
	Video  Kind = "video"
	Sound  Kind = "sound"
	Disk   Kind = "disk"
)

// Node is a device node that belongs to a USB device.
type Node struct {
	Kind Kind
	Name string // e.g. /dev/ttyUSB0
	Path string // USB position of the device, e.g. 2-1.4.3
	// Gen is different every time the device is connected again, even if it
	// comes back with the same node name in the same place.
	Gen string
}

// Snapshot is what is connected at one moment.
type Snapshot struct {
	Nodes   []Node
	Devices map[string]string // USB position -> Gen, of every USB device
}

var usbPathPattern = regexp.MustCompile(`^\d+-\d+(\.\d+)*$`)

// Scan reads the connected devices. sysfs is "/sys" except in tests.
func Scan(sysfs string) Snapshot {
	s := Snapshot{Devices: map[string]string{}}
	entries, _ := os.ReadDir(filepath.Join(sysfs, "bus", "usb", "devices"))
	for _, e := range entries {
		if !usbPathPattern.MatchString(e.Name()) {
			continue // root hubs and interfaces
		}
		if num := readNumber(filepath.Join(sysfs, "bus", "usb", "devices", e.Name(), "devnum")); num != "" {
			s.Devices[e.Name()] = e.Name() + "#" + num
		}
	}

	for _, class := range []struct {
		kind    Kind
		pattern string
		dev     string
	}{
		{Serial, "class/tty/ttyUSB*", "/dev/"},
		{ACM, "class/tty/ttyACM*", "/dev/"},
		{Video, "class/video4linux/video*", "/dev/"},
		{Sound, "class/sound/pcmC*D*c", "/dev/snd/"},
		{Disk, "block/sd*", "/dev/"},
	} {
		links, _ := filepath.Glob(filepath.Join(sysfs, filepath.FromSlash(class.pattern)))
		for _, link := range links {
			real, err := filepath.EvalSymlinks(link)
			if err != nil {
				continue // unplugged in this very moment
			}
			path := usbPathOf(real)
			gen, connected := s.Devices[path]
			if !connected {
				continue // not on USB
			}
			if class.kind == Video && readNumber(filepath.Join(link, "index")) != "0" {
				continue // a capture card has a second node for metadata only
			}
			s.Nodes = append(s.Nodes, Node{Kind: class.kind, Name: class.dev + filepath.Base(link), Path: path, Gen: gen})
		}
	}
	sort.Slice(s.Nodes, func(i, j int) bool {
		if s.Nodes[i].Path != s.Nodes[j].Path {
			return pathLess(s.Nodes[i].Path, s.Nodes[j].Path)
		}
		return s.Nodes[i].Name < s.Nodes[j].Name
	})
	return s
}

// usbPathOf returns the USB position in a sysfs path: the last part that looks
// like one.
func usbPathOf(sysPath string) string {
	parts := strings.Split(filepath.ToSlash(sysPath), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if usbPathPattern.MatchString(parts[i]) {
			return parts[i]
		}
	}
	return ""
}

func readNumber(file string) string {
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(raw))
	if _, err := strconv.Atoi(text); err != nil {
		return ""
	}
	return text
}

// Parent returns the hub a device is plugged into, "" for a device directly
// on the host.
func Parent(path string) string {
	i := strings.LastIndexByte(path, '.')
	if i < 0 {
		return ""
	}
	return path[:i]
}

// Under reports whether path is the hub itself or something behind it.
func Under(path, hub string) bool {
	return hub != "" && (path == hub || strings.HasPrefix(path, hub+"."))
}

// pathLess sorts 2-1.4 before 2-1.10.
func pathLess(a, b string) bool {
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '.' })
	}
	pa, pb := split(a), split(b)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		na, _ := strconv.Atoi(pa[i])
		nb, _ := strconv.Atoi(pb[i])
		if na != nb {
			return na < nb
		}
	}
	return len(pa) < len(pb)
}

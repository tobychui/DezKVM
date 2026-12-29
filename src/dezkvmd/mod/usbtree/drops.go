package usbtree

import (
	"regexp"
	"strings"
	"time"
)

/*
	drops.go - spots a bad cable or too little power

	A loose cable or a weak power supply makes a port unit disconnect and come
	back, often in the moment the USB drive is switched or the video starts,
	because both need more power. Some drops never get that far: the kernel
	then only reports that it cannot talk to a device.
*/

const (
	// WarnDrops drops within WarnWindow are a bad connection.
	WarnDrops  = 3
	WarnWindow = 10 * time.Minute

	oneDrop      = 3 * time.Second  // what fails together counts once
	causeWindow  = 10 * time.Second // a drop this soon after something is blamed on it
	switchWindow = 20 * time.Second // the drive is expected to leave this long after a switch
)

// Cause is what happened right before a drop.
type Cause string

const (
	NoCause     Cause = ""
	DriveSwitch Cause = "drive_switch"
	VideoStart  Cause = "video_start"
)

type drop struct {
	at    time.Time
	cause Cause
}

// Drops counts the lost connections of one port unit. It is not safe for
// concurrent use.
type Drops struct {
	drops      []drop
	lastCause  Cause
	lastAt     time.Time
	switchedAt time.Time
}

// Note remembers something that needs more power.
func (d *Drops) Note(c Cause, now time.Time) {
	d.lastCause, d.lastAt = c, now
	if c == DriveSwitch {
		d.switchedAt = now
	}
}

// Lost counts a drop of the given devices. disk is the position of the USB
// drive: one that leaves alone after a switch went where it was sent.
func (d *Drops) Lost(paths []string, disk string, now time.Time) {
	if len(paths) == 0 {
		return
	}
	if len(paths) == 1 && paths[0] == disk && now.Sub(d.switchedAt) < switchWindow {
		return
	}
	d.add(now)
}

// Trouble counts a connection problem that the kernel reported.
func (d *Drops) Trouble(path, disk string, now time.Time) {
	d.Lost([]string{path}, disk, now)
}

func (d *Drops) add(now time.Time) {
	if n := len(d.drops); n > 0 && now.Sub(d.drops[n-1].at) < oneDrop {
		return
	}
	c := NoCause
	if now.Sub(d.lastAt) < causeWindow {
		c = d.lastCause
	}
	d.drops = append(d.drops, drop{now, c})
}

// Warning is set while a port unit keeps losing its connection.
type Warning struct {
	Drops   int       `json:"drops"`
	Minutes int       `json:"minutes"`
	Cause   Cause     `json:"cause,omitempty"` // set if most drops followed it
	Last    time.Time `json:"last"`
}

// Warning returns nil while the connection is fine. A warning ends when the
// drops are older than WarnWindow.
func (d *Drops) Warning(now time.Time) *Warning {
	for len(d.drops) > 0 && now.Sub(d.drops[0].at) > WarnWindow {
		d.drops = d.drops[1:]
	}
	if len(d.drops) < WarnDrops {
		return nil
	}
	w := &Warning{Drops: len(d.drops), Minutes: int(WarnWindow / time.Minute), Last: d.drops[len(d.drops)-1].at}
	causes := map[Cause]int{}
	for _, one := range d.drops {
		causes[one.cause]++
	}
	for _, c := range []Cause{DriveSwitch, VideoStart} {
		if causes[c]*2 > len(d.drops) {
			w.Cause = c
		}
	}
	return w
}

// Clear forgets the drops, after someone dismissed the warning.
func (d *Drops) Clear() { d.drops = nil }

var (
	troublePattern = regexp.MustCompile(`(?i)descriptor read/|not accepting address|unable to enumerate|over-?current|disabled by hub|cannot (?:reset|enable)|not responding to setup address`)
	// The device answered "not now" (-32, a stall), so the wiring is fine. The
	// AUX chip does that whenever it is plugged in.
	stallPattern   = regexp.MustCompile(`error -32$`)
	devicePattern  = regexp.MustCompile(`^usb (\d+-\d+(?:\.\d+)*): `)
	hubPortPattern = regexp.MustCompile(`^(?:usb |hub )?(?:usb(\d+)|(\d+-\d+(?:\.\d+)*))-port(\d+): `)
)

// ParseKernelMessage returns the USB position a kernel message complains
// about, "" for all other messages. Lost devices are not reported here, Scan
// sees those.
func ParseKernelMessage(line string) string {
	line = strings.TrimSpace(line)
	if !troublePattern.MatchString(line) || stallPattern.MatchString(line) {
		return ""
	}
	if m := devicePattern.FindStringSubmatch(line); m != nil {
		return m[1]
	}
	if m := hubPortPattern.FindStringSubmatch(line); m != nil {
		if m[1] != "" {
			return m[1] + "-" + m[3] // port of the host itself
		}
		return m[2] + "." + m[3]
	}
	return ""
}

// Changes returns the positions of the devices that left between two scans,
// including those that are already back.
func Changes(before, after Snapshot) []string {
	var lost []string
	for path, gen := range before.Devices {
		if after.Devices[path] != gen {
			lost = append(lost, path)
		}
	}
	return lost
}

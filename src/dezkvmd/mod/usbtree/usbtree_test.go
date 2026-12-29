package usbtree

import (
	"reflect"
	"testing"
	"time"
)

// board lists the parts of a unit behind hub, wired like the FFv1 board.
func board(hub, n string) []Node {
	node := func(k Kind, name, port string) Node {
		return Node{Kind: k, Name: name, Path: hub + "." + port, Gen: hub + "." + port + "#1"}
	}
	return []Node{
		node(ACM, "/dev/ttyACM"+n, "1"),
		node(Video, "/dev/video"+n, "2"),
		node(Sound, "/dev/snd/pcmC"+n+"D0c", "2"),
		node(Serial, "/dev/ttyUSB"+n, "3"),
		node(Disk, "/dev/sd"+n, "4"),
	}
}

func snapshot(nodes ...[]Node) Snapshot {
	s := Snapshot{Devices: map[string]string{}}
	for _, list := range nodes {
		for _, n := range list {
			s.Nodes = append(s.Nodes, n)
			s.Devices[n.Path] = n.Gen
		}
	}
	return s
}

func without(nodes []Node, kinds ...Kind) []Node {
	var out []Node
	for _, n := range nodes {
		keep := true
		for _, k := range kinds {
			keep = keep && n.Kind != k
		}
		if keep {
			out = append(out, n)
		}
	}
	return out
}

func every(Node) bool { return true }

func names(u Unit) []string {
	return []string{u.Hub, u.AUX.Name, u.Serial.Name, u.Video.Name, u.Sound.Name, u.Disk.Name}
}

func check(t *testing.T, got []Unit, want ...[]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%d units, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !reflect.DeepEqual(names(got[i]), want[i]) {
			t.Errorf("unit %d: %q\nwant    %q", i, names(got[i]), want[i])
		}
	}
}

func full(hub, n string) []string {
	return []string{hub, "/dev/ttyACM" + n, "/dev/ttyUSB" + n, "/dev/video" + n, "/dev/snd/pcmC" + n + "D0c", "/dev/sd" + n}
}

func TestDiskInUnit(t *testing.T) {
	stick := func(path string) []Node { return []Node{{Kind: Disk, Name: "/dev/sdz", Path: path}} }
	for _, c := range []struct {
		name string
		s    Snapshot
		want map[string]bool
	}{
		{"two units", snapshot(board("2-1.4", "0"), board("2-1.5", "1")), map[string]bool{"/dev/sd0": true, "/dev/sd1": true, "/dev/sd2": false}},
		{"a unit without its capture card", snapshot(without(board("3-1", "0"), Video, Sound)), map[string]bool{"/dev/sd0": true}},
		{"a unit without its AUX chip", snapshot(without(board("3-1", "0"), ACM)), map[string]bool{"/dev/sd0": true}},
		{"only one chip", snapshot(without(board("3-1", "0"), ACM, Video, Sound)), map[string]bool{"/dev/sd0": false}},
		{"a stick beside a unit", snapshot(board("2-1.4", "0"), stick("2-1.3")), map[string]bool{"/dev/sd0": true, "/dev/sdz": false}},
		{"a stick beside a unit that gave its drive away", snapshot(without(board("2-1.4", "0"), Disk), stick("2-1.3")), map[string]bool{"/dev/sdz": false}},
		{"a stick beside two units", snapshot(board("2-1.4", "0"), board("2-1.2", "1"), stick("2-1.3")), map[string]bool{"/dev/sdz": false}},
		{"a stick on another socket", snapshot(board("2-1", "0"), stick("3-1")), map[string]bool{"/dev/sd0": true, "/dev/sdz": false}},
		{"a second disk inside the unit", snapshot(board("2-1", "0"), stick("2-1.5")), map[string]bool{"/dev/sd0": false, "/dev/sdz": false}},
	} {
		for disk, want := range c.want {
			if got := DiskInUnit(c.s, disk); got != want {
				t.Errorf("%s: %s is %v, want %v", c.name, disk, got, want)
			}
		}
	}
}

func TestGroupTwoUnits(t *testing.T) {
	check(t, Group(snapshot(board("2-1.4", "0"), board("3-1.4", "1")), every), full("2-1.4", "0"), full("3-1.4", "1"))
	// Both behind one external hub: they used to be merged into one
	check(t, Group(snapshot(board("2-1.1", "0"), board("2-1.2", "1")), every), full("2-1.1", "0"), full("2-1.2", "1"))
}

func TestGroupMissingParts(t *testing.T) {
	// The other unit's parts must not fill the gap
	a := without(board("2-1.1", "0"), Serial, Video, Sound, Disk)
	check(t, Group(snapshot(a, board("2-1.2", "1")), every),
		[]string{"2-1.1", "/dev/ttyACM0", "", "", "", ""}, full("2-1.2", "1"))

	// AUX chip dead, or a display that is not an AUX chip
	notAUX := func(n Node) bool { return n.Name != "/dev/ttyACM1" }
	check(t, Group(snapshot(board("2-1.1", "0"), board("2-1.2", "1")), notAUX), full("2-1.1", "0"),
		[]string{"2-1.2", "", "/dev/ttyUSB1", "/dev/video1", "/dev/snd/pcmC1D0c", "/dev/sd1"})
}

func TestGroupIgnoresForeignDevices(t *testing.T) {
	stick := []Node{{Kind: Disk, Name: "/dev/sdx", Path: "2-1.3", Gen: "2-1.3#9"}}
	// The unit's own drive is with the computer; someone's stick sits next to it
	unit := without(board("2-1.1", "0"), Disk)
	check(t, Group(snapshot(unit, stick), every),
		[]string{"2-1.1", "/dev/ttyACM0", "/dev/ttyUSB0", "/dev/video0", "/dev/snd/pcmC0D0c", ""})

	webcam := []Node{{Kind: Video, Name: "/dev/video9", Path: "1-1", Gen: "1-1#2"}}
	adapter := []Node{{Kind: Serial, Name: "/dev/ttyUSB9", Path: "1-2", Gen: "1-2#3"}}
	check(t, Group(snapshot(webcam, adapter), every))
}

func TestGroupCascadedHubs(t *testing.T) {
	// A custom build with the capture card behind a second hub
	nodes := []Node{
		{Kind: ACM, Name: "/dev/ttyACM0", Path: "2-1.1"},
		{Kind: Serial, Name: "/dev/ttyUSB0", Path: "2-1.2"},
		{Kind: Video, Name: "/dev/video0", Path: "2-1.4.1"},
		{Kind: Disk, Name: "/dev/sda", Path: "2-1.4.2"},
	}
	check(t, Group(snapshot(nodes), every), []string{"2-1", "/dev/ttyACM0", "/dev/ttyUSB0", "/dev/video0", "", "/dev/sda"})
}

func TestUsbPath(t *testing.T) {
	for in, want := range map[string]string{
		"/sys/devices/platform/soc/5310000.usb/usb2/2-1/2-1.4/2-1.4.3/2-1.4.3:1.0/ttyUSB0/tty/ttyUSB0": "2-1.4.3",
		"/sys/devices/platform/soc/1c0e000.video-codec/video4linux/video4":                             "",
	} {
		if got := usbPathOf(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	if !pathLess("2-1.4", "2-1.10") || pathLess("10-1", "2-1") {
		t.Error("USB positions are sorted as text")
	}
	if Under("2-1.40", "2-1.4") || !Under("2-1.4.1", "2-1.4") || Under("2-1", "") {
		t.Error("Under")
	}
}

func TestDropWarning(t *testing.T) {
	now := time.Now()
	all := []string{"2-1.4", "2-1.4.1", "2-1.4.4"}
	const disk = "2-1.4.4"
	d := &Drops{}

	// Switching the drive makes only the drive leave: no drop
	for i := 0; i < 5; i++ {
		d.Note(DriveSwitch, now)
		now = now.Add(2 * time.Second)
		d.Lost([]string{disk}, disk, now)
		now = now.Add(time.Minute)
	}
	if w := d.Warning(now); w != nil {
		t.Fatalf("warning after normal switches: %+v", w)
	}

	// The whole unit leaves after each switch
	for i := 0; i < 3; i++ {
		if w := d.Warning(now); w != nil {
			t.Fatalf("warning after %d drops", i)
		}
		d.Note(DriveSwitch, now)
		now = now.Add(time.Second)
		d.Lost(all, disk, now)
		d.Lost(all, disk, now.Add(time.Second)) // same drop
		now = now.Add(time.Minute)
	}
	w := d.Warning(now)
	if w == nil || w.Drops != 3 || w.Cause != DriveSwitch {
		t.Fatalf("warning %+v", w)
	}
	if d.Warning(now.Add(WarnWindow)) != nil {
		t.Fatal("warning never ends")
	}

	// The drive leaving without a switch does count, and so do kernel errors
	d = &Drops{}
	d.Lost([]string{disk}, disk, now)
	d.Trouble("2-1.4", disk, now.Add(time.Minute))
	d.Trouble("2-1.4", disk, now.Add(2*time.Minute))
	if w := d.Warning(now.Add(2 * time.Minute)); w == nil || w.Cause != NoCause {
		t.Fatalf("warning %+v", w)
	}
	d.Clear()
	if d.Warning(now) != nil {
		t.Fatal("warning after Clear")
	}
}

func TestParseKernelMessage(t *testing.T) {
	for in, want := range map[string]string{
		"usb 2-1.4.3: device descriptor read/64, error -71":               "2-1.4.3",
		"usb 2-1.4.1: device descriptor read/64, error -32":               "",
		"usb 2-1.4.3: device not accepting address 9, error -71":          "2-1.4.3",
		"usb 2-1.4-port3: unable to enumerate USB device":                 "2-1.4.3",
		"usb usb2-port1: over-current condition":                          "2-1",
		"usb 2-1-port4: disabled by hub (EMI?), re-enabling...":           "2-1.4",
		"usb 2-1.4.4: USB disconnect, device number 8":                    "",
		"usb 2-1.4.4: new high-speed USB device number 9 using ehci-plat": "",
		"EXT4-fs (mmcblk0p1): mounted filesystem with ordered data mode":  "",
		"hub 2-1:1.0: 4 ports detected":                                   "",
	} {
		if got := ParseKernelMessage(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestChanges(t *testing.T) {
	before := Snapshot{Devices: map[string]string{"2-1": "2-1#2", "2-1.4": "2-1.4#3", "3-1": "3-1#2"}}
	after := Snapshot{Devices: map[string]string{"2-1": "2-1#2", "2-1.4": "2-1.4#7", "4-1": "4-1#2"}}
	got := Changes(before, after)
	if len(got) != 2 {
		t.Fatalf("lost %v, want 2-1.4 (back already) and 3-1", got)
	}
}

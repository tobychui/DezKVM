package usbtree

import (
	"sort"
	"strings"
)

// Unit is the set of devices that make up one port unit. Parts that are not
// connected have an empty Node.
type Unit struct {
	Hub    string // USB position of the hub that holds the parts
	AUX    Node
	Serial Node
	Video  Node
	Sound  Node
	Disk   Node
}

// Group sorts the devices into port units. isAUX tells whether an ACM device
// is the AUX chip of a port unit.
//
// Every AUX chip makes a unit. A keyboard chip and a capture card behind one
// hub without an AUX chip are returned as well, so a unit with a dead AUX chip
// does not vanish.
func Group(s Snapshot, isAUX func(Node) bool) []Unit {
	var auxes, rest []Node
	for _, n := range s.Nodes {
		if n.Kind == ACM {
			if isAUX(n) {
				auxes = append(auxes, n)
			}
			continue
		}
		rest = append(rest, n)
	}

	var units []Unit
	taken := map[string]bool{} // node names
	take := func(u Unit) {
		for _, n := range []Node{u.Serial, u.Video, u.Sound, u.Disk} {
			if n.Name != "" {
				taken[n.Name] = true
			}
		}
		units = append(units, u)
	}
	for _, aux := range auxes {
		take(unitOf(aux, auxes, rest))
	}

	// What is left: a keyboard chip and a capture card behind the same hub
	for _, serial := range rest {
		if serial.Kind != Serial || taken[serial.Name] {
			continue
		}
		hub := Parent(serial.Path)
		video := only(rest, Video, hub, taken)
		if hub == "" || video.Name == "" || only(rest, Serial, hub, taken).Name == "" {
			continue
		}
		u := Unit{Hub: hub, Serial: serial, Video: video}
		addSoundAndDisk(&u, rest, taken)
		take(u)
	}
	sort.Slice(units, func(i, j int) bool { return pathLess(units[i].Hub, units[j].Hub) })
	return units
}

// unitOf collects the parts that belong to an AUX chip. It starts at the hub
// of the chip and goes further up only while a part is missing and there is no
// doubt whose part it is.
func unitOf(aux Node, auxes, rest []Node) Unit {
	u := Unit{AUX: aux, Hub: Parent(aux.Path)}
	if u.Hub == "" {
		u.Hub = aux.Path // not behind a hub: nothing else can belong to it
		return u
	}
	for hub := u.Hub; hub != ""; hub = Parent(hub) {
		if countAUX(auxes, hub) > 1 {
			break
		}
		serial, video := only(rest, Serial, hub, nil), only(rest, Video, hub, nil)
		if count(rest, Serial, hub) > 1 || count(rest, Video, hub) > 1 {
			// Two of a kind behind the chip's own hub: take the first, as
			// there is nothing else to go by. Further up they are not ours.
			if hub == Parent(aux.Path) {
				serial, video = first(rest, Serial, hub), first(rest, Video, hub)
			} else {
				break
			}
		}
		if u.Serial.Name == "" && serial.Name != "" {
			u.Serial, u.Hub = serial, hub
		}
		if u.Video.Name == "" && video.Name != "" {
			u.Video, u.Hub = video, hub
		}
		if u.Serial.Name != "" && u.Video.Name != "" {
			break
		}
	}
	addSoundAndDisk(&u, rest, nil)
	return u
}

// addSoundAndDisk looks only inside the hub that holds the other parts. A disk
// further away may be someone's own USB stick, and the drive can be erased
// from the page.
func addSoundAndDisk(u *Unit, rest []Node, taken map[string]bool) {
	for _, n := range rest {
		if n.Kind == Sound && n.Path == u.Video.Path && u.Video.Path != "" {
			u.Sound = n
			break
		}
	}
	if u.Sound.Name == "" {
		u.Sound = only(rest, Sound, u.Hub, taken)
	}
	u.Disk = only(rest, Disk, u.Hub, taken)
}

// DiskInUnit reports whether the disk is plugged into a port unit. Unlike
// Group, it goes only by what is connected and asks nobody, so it can check
// what somebody else says. The hub of a unit is the lowest one with at least
// two of its three chips, and no other disk is behind it.
func DiskInUnit(s Snapshot, disk string) bool {
	path := ""
	for _, n := range s.Nodes {
		if n.Kind == Disk && n.Name == disk {
			path = n.Path
		}
	}
	for hub := Parent(path); hub != ""; hub = Parent(hub) {
		kinds := kindsUnder(s.Nodes, hub)
		if kinds < 2 {
			continue
		}
		for _, n := range s.Nodes {
			// A stick beside a port unit: the unit is complete without it
			if lower := childHub(n.Path, hub); lower != "" && kindsUnder(s.Nodes, lower) == kinds {
				return false
			}
		}
		return count(s.Nodes, Disk, hub) == 1
	}
	return false
}

// kindsUnder counts which of AUX chip, keyboard chip and capture card are
// behind the hub.
func kindsUnder(nodes []Node, hub string) int {
	n := 0
	for _, kind := range []Kind{ACM, Serial, Video} {
		if count(nodes, kind, hub) > 0 {
			n++
		}
	}
	return n
}

// childHub returns the hub right behind hub that leads to path, "" if there
// is none in between.
func childHub(path, hub string) string {
	if !Under(path, hub) || path == hub {
		return ""
	}
	port, _, more := strings.Cut(path[len(hub)+1:], ".")
	if !more {
		return ""
	}
	return hub + "." + port
}

func countAUX(auxes []Node, hub string) int {
	n := 0
	for _, a := range auxes {
		if Under(a.Path, hub) {
			n++
		}
	}
	return n
}

func count(nodes []Node, kind Kind, hub string) int {
	n := 0
	for _, node := range nodes {
		if node.Kind == kind && Under(node.Path, hub) {
			n++
		}
	}
	return n
}

func first(nodes []Node, kind Kind, hub string) Node {
	for _, node := range nodes {
		if node.Kind == kind && Under(node.Path, hub) {
			return node
		}
	}
	return Node{}
}

// only returns the node of the kind behind the hub if there is exactly one.
func only(nodes []Node, kind Kind, hub string, taken map[string]bool) Node {
	var found Node
	for _, node := range nodes {
		if node.Kind != kind || taken[node.Name] || !Under(node.Path, hub) {
			continue
		}
		if found.Name != "" {
			return Node{}
		}
		found = node
	}
	return found
}

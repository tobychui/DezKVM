package dezkvm

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/db"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/roothelper"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

func newTestManager(t *testing.T) *DezkVM {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	store, err := settings.New(d)
	if err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	return NewKvmHostInstance(RuntimeOptions{Settings: store, Events: hub, Jobs: jobs.New(hub), Root: noRoot{}})
}

// noRoot is a helper that mounts nothing.
type noRoot struct{ roothelper.Helper }

func (noRoot) Mount(string, string) (string, error) { return "", roothelper.ErrNotRunning }
func (noRoot) Unmount(string) error                 { return nil }
func (noRoot) Forget(string) error                  { return nil }

// bench is a finder with made-up USB devices. The devices do not exist, so
// the parts of the units fail to start, which does not matter here.
type bench struct {
	t   *testing.T
	d   *DezkVM
	f   *finder
	ctx context.Context
	now time.Time
	gen int

	uuids map[string]string // ACM device -> UUID, "" for another device, missing: does not answer
	nodes map[string][]usbtree.Node
}

func newBench(t *testing.T) *bench {
	d := newTestManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	b := &bench{t: t, d: d, f: newFinder(d), ctx: ctx, now: time.Now(), uuids: map[string]string{}, nodes: map[string][]usbtree.Node{}}
	b.f.ask = func(name string) (string, error) {
		uuid, ok := b.uuids[name]
		if !ok {
			return "", errors.New("no answer")
		}
		return uuid, nil
	}
	t.Cleanup(func() {
		cancel()
		for _, i := range d.instances() {
			i.close()
		}
	})
	return b
}

func (b *bench) node(kind usbtree.Kind, name, path string) usbtree.Node {
	b.gen++
	return usbtree.Node{Kind: kind, Name: name, Path: path, Gen: path + "#" + string(rune('a'+b.gen))}
}

// plug connects a unit without a drive to the hub. n makes the names unique.
func (b *bench) plug(hub, n string) {
	b.nodes[hub] = []usbtree.Node{
		b.node(usbtree.ACM, "/nowhere/ttyACM"+n, hub+".1"),
		b.node(usbtree.Video, "/nowhere/video"+n, hub+".2"),
		b.node(usbtree.Serial, "/nowhere/ttyUSB"+n, hub+".3"),
	}
}

// scan looks at the devices until all questions are answered.
func (b *bench) scan() time.Duration {
	b.t.Helper()
	for {
		s := usbtree.Snapshot{}
		for _, nodes := range b.nodes {
			s.Nodes = append(s.Nodes, nodes...)
		}
		again := b.f.scan(b.ctx, s, b.now)
		waiting := false
		for _, a := range b.f.aux {
			waiting = waiting || a.asking
		}
		if !waiting {
			return again
		}
		select {
		case a := <-b.f.answers:
			b.f.answered(a, b.now)
		case <-time.After(5 * time.Second):
			b.t.Fatal("a question was not answered")
		}
	}
}

// connected lists the units that are plugged in, as "id@hub".
func (b *bench) connected() string {
	var out []string
	for _, i := range b.d.instances() {
		i.mu.Lock()
		if i.devices.Hub != "" {
			out = append(out, i.uuid+"@"+i.devices.Hub)
		}
		i.mu.Unlock()
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func (b *bench) want(what, want string) {
	b.t.Helper()
	if got := b.connected(); got != want {
		b.t.Fatalf("%s: connected are %q, want %q", what, got, want)
	}
}

func TestUnitsComeAndGo(t *testing.T) {
	b := newBench(t)
	b.scan()
	b.want("nothing plugged in", "")
	if !b.d.isSettled() {
		t.Error("a scan without devices is complete")
	}

	b.uuids["/nowhere/ttyACM1"], b.uuids["/nowhere/ttyACM2"] = "one", "two"
	b.plug("1-1", "1")
	b.scan()
	b.want("first unit", "one@1-1")
	b.plug("1-2", "2")
	b.scan()
	b.want("second unit", "one@1-1 two@1-2")

	delete(b.nodes, "1-1")
	b.scan()
	b.want("first unit unplugged", "two@1-2")
	if _, err := b.d.GetInstanceByUUID("one"); err != nil {
		t.Error("an unplugged unit must stay in the list")
	}
	if err := b.d.Forget("two"); err == nil {
		t.Error("a connected unit was forgotten")
	}

	// It is the same unit on another USB port, with its name
	if _, err := b.d.option.Settings.UpdatePort("one", func(p *settings.Port) { p.Name = "NAS" }); err != nil {
		t.Fatal(err)
	}
	b.plug("1-3", "1")
	b.scan()
	b.want("first unit elsewhere", "one@1-3 two@1-2")
	i, _ := b.d.GetInstanceByUUID("one")
	if i.name() != "NAS" {
		t.Errorf("the name is %q now", i.name())
	}

	delete(b.nodes, "1-3")
	b.scan()
	if err := b.d.Forget("one"); err != nil {
		t.Error(err)
	}
	if _, err := b.d.GetInstanceByUUID("one"); err == nil {
		t.Error("the forgotten unit is still there")
	}
	if _, ok := b.d.option.Settings.Port("one"); ok {
		t.Error("the settings of the forgotten unit are still there")
	}
}

func TestUnitWithoutAUXAnswer(t *testing.T) {
	b := newBench(t)
	b.plug("1-1", "1")
	if again := b.scan(); again <= 0 {
		t.Fatal("the finder does not want to look again")
	}
	b.want("right after plugging in", "")
	b.now = b.now.Add(unknownUnitDelay + time.Second)
	b.scan()
	b.want("later", "usb-1-1@1-1")
	if len(b.d.option.Settings.Ports()) != 0 {
		t.Error("a unit without an ID was stored")
	}

	// The chip answers after all: the unit gets its real ID
	b.uuids["/nowhere/ttyACM1"] = "one"
	b.now = b.now.Add(identifyRetry + time.Second)
	b.scan()
	b.want("answered", "one@1-1")
	if _, err := b.d.GetInstanceByUUID("usb-1-1"); err == nil {
		t.Error("the temporary unit is still there")
	}

	// Known units keep their ID by their USB position while the chip is silent
	delete(b.uuids, "/nowhere/ttyACM1")
	b.plug("1-1", "1")
	b.scan()
	b.want("silent again", "one@1-1")
}

func TestUnitsWithTheSameUUID(t *testing.T) {
	b := newBench(t)
	b.uuids["/nowhere/ttyACM1"], b.uuids["/nowhere/ttyACM2"] = "same", "same"
	b.plug("1-1", "1")
	b.scan()
	b.plug("1-2", "2")
	b.scan()
	b.want("both", "same@1-1 same_1-2@1-2")

	// The second one keeps its name when it is alone
	delete(b.nodes, "1-1")
	delete(b.nodes, "1-2")
	b.scan()
	b.plug("1-2", "2")
	b.scan()
	b.want("only the second", "same_1-2@1-2")
}

func TestOtherACMDeviceIsIgnored(t *testing.T) {
	b := newBench(t)
	b.uuids["/nowhere/ttyACM5"] = "" // answers, but is no port unit
	b.nodes["1-4"] = []usbtree.Node{b.node(usbtree.ACM, "/nowhere/ttyACM5", "1-4")}
	b.scan()
	b.want("a display", "")
	if !b.d.isSettled() {
		t.Error("the search does not end")
	}
}

func TestShortcuts(t *testing.T) {
	if err := checkShortcuts(DefaultPreferences().Shortcuts); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"", "+", "ControlLeft+", "<b>", "A+B+C+D+E+F+G", "ControlLeft Delete"} {
		if checkShortcuts([]string{bad}) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if checkShortcuts(make([]string, 25)) == nil {
		t.Error("too many accepted")
	}
}

func TestMachinePreference(t *testing.T) {
	for raw, want := range map[string]string{``: "auto", `{}`: "auto", `{"swap_ctrl_cmd": false}`: "auto", `{"swap_ctrl_cmd": true}`: "on", `{"swap_ctrl_cmd": true, "swap_keys": "off"}`: "off"} {
		prefs, err := readPreferences([]byte(raw))
		if err != nil || checkPreferences(prefs) != nil || prefs.SwapKeys != want || prefs.Machine != "" {
			t.Errorf("%s: %+v, %v", raw, prefs, err)
		}
	}
	if prefs, err := readPreferences([]byte(`{"machine": "mac", "scroll_sensitivity": "much"}`)); err == nil || prefs.Machine != "" || prefs.ScrollSensitivity != 3 {
		t.Errorf("broken settings: %+v, %v", prefs, err)
	}
	prefs := *DefaultPreferences()
	for _, m := range append([]string{""}, Machines...) {
		if prefs.Machine = m; checkPreferences(prefs) != nil {
			t.Errorf("%q is refused", m)
		}
	}
	if prefs.Machine = "amiga"; checkPreferences(prefs) == nil {
		t.Error("an unknown computer is accepted")
	}
	if prefs.Machine, prefs.SwapKeys = "mac", "maybe"; checkPreferences(prefs) == nil {
		t.Error("an unknown way to swap keys is accepted")
	}
}

func TestLayoutPreference(t *testing.T) {
	prefs := *DefaultPreferences()
	if err := json.Unmarshal([]byte(`{"scroll_sensitivity": 2}`), &prefs); err != nil || checkPreferences(prefs) != nil || prefs.KeyboardLayout != "us" {
		t.Errorf("settings from before there were layouts are refused: %+v, %v", prefs, err)
	}
	for id, ok := range map[string]bool{"de": true, "jp": true, "": false, "klingon": false} {
		if prefs.KeyboardLayout = id; (checkPreferences(prefs) == nil) != ok {
			t.Errorf("layout %q: accepted is not %v", id, ok)
		}
	}
}

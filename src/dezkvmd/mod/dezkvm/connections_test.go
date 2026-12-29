package dezkvm

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"imuslab.com/dezkvm/dezkvmd/mod/kvmaux"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
	"imuslab.com/dezkvm/dezkvmd/mod/upload/uploadtest"
)

func switchOff(d *DezkVM, id string, parts ...string) error {
	return d.ChangePortSettings(id, func(p *settings.Port) { p.NotConnected = parts })
}

// TestSwitchedOffParts checks that nothing uses the devices of parts that are
// switched off, and that everything comes back.
func TestSwitchedOffParts(t *testing.T) {
	b := newBench(t)
	b.uuids["/nowhere/ttyACM1"] = "one"
	b.plug("1-1", "1")
	b.scan()
	i, err := b.d.GetInstanceByUUID("one")
	if err != nil {
		t.Fatal(err)
	}
	running := func() string {
		names := []string{}
		for _, p := range []*part{i.keyboardPart, i.auxPart, i.videoPart} {
			names = append(names, strings.TrimPrefix(p.wanted().main.Name, "/nowhere/"))
		}
		return strings.Join(names, " ")
	}
	if got := running(); got != "ttyUSB1 ttyACM1 video1" {
		t.Fatalf("at first: %q", got)
	}
	i.setAuxStatus(kvmaux.Status{PowerLEDOn: true})
	if !i.View().Lights.Power {
		t.Error("the power light is off")
	}

	if err := switchOff(b.d, "one", "coffee"); err == nil {
		t.Error("an unknown part was accepted")
	}
	if err := switchOff(b.d, "one", settings.Power); err != nil {
		t.Fatal(err)
	}
	if err := i.PressButton(PowerClick); !IsNotConnected(err) {
		t.Errorf("a button without a cable: %v", err)
	}
	if v := i.View(); v.Lights.Power || !slices.Equal(v.NotConnected, []string{"power"}) || v.Parts["power"].State == PartOff {
		t.Errorf("the AUX chip has to go on: %+v", v)
	}
	if got := running(); got != "ttyUSB1 ttyACM1 video1" {
		t.Errorf("without the power buttons: %q", got)
	}

	if err := switchOff(b.d, "one", settings.Parts...); err != nil {
		t.Fatal(err)
	}
	if got := running(); got != " ttyACM1 " {
		t.Errorf("everything is off: %q", got)
	}
	b.scan() // does not bring them back
	if got := running(); got != " ttyACM1 " {
		t.Errorf("after a scan: %q", got)
	}
	v := i.View()
	for _, name := range []string{"video", "keyboard", "sound"} {
		if v.Parts[name].State != PartOff {
			t.Errorf("%s: %+v", name, v.Parts[name])
		}
	}
	if _, there := v.Parts["drive"]; there {
		t.Error("the drive is still there")
	}
	_, keyboard := i.Keyboard()
	_, pictures := i.Pictures()
	for name, err := range map[string]error{"keyboard": keyboard, "pictures": pictures, "drive": i.SwitchDrive(true), "video": i.RestartVideo()} {
		if !IsNotConnected(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if other := newUnit(b.d, "one"); !other.isOff(settings.Video) {
		t.Error("forgotten after a restart")
	}

	if err := switchOff(b.d, "one"); err != nil {
		t.Fatal(err)
	}
	if got := running(); got != "ttyUSB1 ttyACM1 video1" {
		t.Errorf("at the end: %q", got)
	}
}

func TestStateWithoutParts(t *testing.T) {
	off, ready, failed := PartView{State: PartOff}, PartView{State: PartReady}, PartView{State: PartFailed}
	for want, parts := range map[PortState]map[string]PartView{
		PortReady:   {"power": ready, "keyboard": off, "video": ready},
		PortLimited: {"power": ready, "keyboard": off, "video": failed},
	} {
		if got := sumUp(parts, true, true); got != want {
			t.Errorf("%v: %s instead of %s", parts, got, want)
		}
	}
}

// rootLog writes down what was unmounted.
type rootLog struct {
	noRoot
	mu   sync.Mutex
	list []string
}

func (r *rootLog) add(s string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = append(r.list, s)
	return nil
}
func (r *rootLog) Unmount(name string) error { return r.add("unmount " + name) }
func (r *rootLog) Forget(id string) error    { return r.add("forget " + id) }
func (r *rootLog) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.list, ", ")
}

// TestDriveSwitchedOff checks that the drive is unmounted properly, and that it
// is not taken away from an upload.
func TestDriveSwitchedOff(t *testing.T) {
	d := newTestManager(t)
	root := &rootLog{}
	d.option.Root = root
	a, _ := withDrive(t, d, "a", "1-1")
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { a.runDrive(ctx); close(ended) }()
	defer func() { stop(); <-ended }()

	uploads, err := a.Uploads()
	if err != nil {
		t.Fatal(err)
	}
	p := uploadtest.Open(t, uploadtest.Serve(t, uploads.Open("me")), uploadtest.File(2*upload.ChunkSize), nil)
	p.Want("state")
	p.SendChunks(0, 1)
	p.WaitWritten(1)
	if err := switchOff(d, "a", settings.Drive); !IsDriveBusy(err) {
		t.Errorf("during an upload: %v", err)
	}
	if _, err := a.GetMassStorageMountPoint(); err != nil {
		t.Errorf("the drive went away: %v", err)
	}
	p.SendChunks(1, 2)
	p.Finish()
	p.Want("done")

	if err := switchOff(d, "a", settings.Drive); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "unmounting", func() bool { return root.all() != "" })
	if root.all() != "unmount /nowhere/a" {
		t.Error(root.all())
	}
	if _, err := a.GetMassStorageMountPoint(); !IsNotConnected(err) {
		t.Errorf("the drive can be used: %v", err)
	}
	if _, err := a.Uploads(); !IsNotConnected(err) {
		t.Errorf("uploads: %v", err)
	}
	if err := a.FormatDrive("", nil); !IsNotConnected(err) {
		t.Errorf("format: %v", err)
	}
	if _, there := a.View().Parts["drive"]; there {
		t.Error("the pages still show the drive")
	}

	if err := switchOff(d, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.GetMassStoragePath(); err != nil {
		t.Errorf("the drive did not come back: %v", err)
	}
}

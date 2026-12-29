package dezkvm

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/filecopy"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

// withDrive adds a unit whose drive is a folder.
func withDrive(t *testing.T, d *DezkVM, id, hub string) (*UsbKvmDeviceInstance, string) {
	t.Helper()
	i := newUnit(d, id)
	i.hub = hub
	i.devices.Disk = usbtree.Node{Name: "/nowhere/" + id, Gen: id}
	i.driveGen, i.mountPoint = id, t.TempDir()
	d.units[id] = i
	return i, i.mountPoint
}

func write(t *testing.T, name string, content []byte) {
	t.Helper()
	if err := os.WriteFile(name, content, 0644); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s did not happen", what)
		}
	}
}

func TestTransfer(t *testing.T) {
	d := newTestManager(t)
	a, folderA := withDrive(t, d, "a", "1-1")
	_, folderB := withDrive(t, d, "b", "1-2")
	write(t, filepath.Join(folderA, "one"), []byte("1"))
	write(t, filepath.Join(folderB, "one"), []byte("old"))

	r := Transfer{From: "a", Paths: []string{"/one"}, To: "b", Folder: "/"}
	plan, err := d.CheckTransfer(t.Context(), r)
	if err != nil || plan.Exist != 1 || plan.Files != 1 {
		t.Fatalf("%+v, %v", plan, err)
	}
	j, err := d.StartTransfer(r, "me")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Wait(); err == nil || !strings.Contains(err.Error(), "one exists already") {
		t.Errorf("without a decision: %v", err)
	}
	r.Existing, r.HandOver = filecopy.Replace, true
	if j, err = d.StartTransfer(r, "me"); err != nil {
		t.Fatal(err)
	}
	if err := j.Wait(); err != nil {
		t.Error(err)
	}
	v := j.View()
	if v.State != jobs.Done || v.Title != "one" || v.User != "me" || v.FilesDone != 1 || !strings.Contains(v.Message, "not handed to the computer") {
		t.Errorf("%+v", v) // there is no AUX chip here that could switch
	}
	if got, _ := os.ReadFile(filepath.Join(folderB, "one")); string(got) != "1" {
		t.Errorf("%q arrived", got)
	}
	if len(a.driveSlot) != 0 || a.driveJob != "" {
		t.Error("the drive is still taken")
	}

	// The same drive
	r = Transfer{From: "a", Paths: []string{"one"}, To: "a", Folder: "/"}
	if j, err = d.StartTransfer(r, "me"); err != nil || j.Wait() != nil {
		t.Errorf("%v, %+v", err, j.View())
	}
	if _, err := os.Stat(filepath.Join(folderA, "one (2)")); err != nil {
		t.Error(err)
	}

	for what, r := range map[string]Transfer{
		"no such port": {From: "a", Paths: []string{"one"}, To: "c"},
		"nothing":      {From: "a", To: "b"},
		"bad choice":   {From: "a", Paths: []string{"one"}, To: "b", Existing: "burn"},
	} {
		if _, err := d.StartTransfer(r, "me"); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	a.mountPoint = ""
	if _, err := d.StartTransfer(Transfer{From: "b", Paths: []string{"one"}, To: "a"}, "me"); err == nil {
		t.Error("a drive that is not mounted was accepted")
	}
}

func TestTransferKeepsTheDrives(t *testing.T) {
	d := newTestManager(t)
	a, folderA := withDrive(t, d, "a", "1-1")
	b, folderB := withDrive(t, d, "b", "2-1")
	write(t, filepath.Join(folderA, "big"), bytes.Repeat([]byte("x"), 50<<20))

	release, err := b.takeDrive(jobFormat)
	if err != nil {
		t.Fatal(err)
	}
	j, err := d.StartTransfer(Transfer{From: "a", Paths: []string{"big"}, To: "b"}, "me")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the start", func() bool { return j.View().State == jobs.Running })
	time.Sleep(300 * time.Millisecond)
	if v := j.View(); v.WrittenB != 0 || a.driveJob != "" {
		t.Errorf("it did not wait: %+v, a is %q", v, a.driveJob)
	}
	// Keep it slow from here on
	d.pacer.free = map[string]time.Time{"2": time.Now().Add(time.Hour)}
	release()
	waitFor(t, "taking both drives", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.driveJob == jobCopy
	})
	for what, i := range map[string]*UsbKvmDeviceInstance{"from": a, "to": b} {
		if err := i.UnmountMassStorage(); !IsDriveBusy(err) {
			t.Errorf("unmounting %s: %v", what, err)
		}
	}
	_ = j.Wait()
	if info, err := os.Stat(filepath.Join(folderB, "big")); err != nil || info.Size() != 50<<20 {
		t.Errorf("%v %v", info, err) // nobody watches, so nothing was slowed down
	}
}

func TestTransferEndsWhenUnplugged(t *testing.T) {
	d := newTestManager(t)
	_, folderA := withDrive(t, d, "a", "1-1")
	b, folderB := withDrive(t, d, "b", "2-1")
	for _, name := range []string{"1", "2", "3", "4", "5", "6"} {
		write(t, filepath.Join(folderA, name), bytes.Repeat([]byte(name), 40<<20))
	}
	j, err := d.StartTransfer(Transfer{From: "a", Paths: []string{"1", "2", "3", "4", "5", "6"}, To: "b"}, "me")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for j.View().FilesDone == 0 {
			time.Sleep(time.Millisecond)
		}
		b.mu.Lock()
		b.devices.Disk = usbtree.Node{}
		b.mu.Unlock()
	}()
	err = j.Wait()
	if err == nil && j.View().FilesDone == 6 {
		t.Skip("this computer is too fast") // it looks once a second
	}
	if v := j.View(); err == nil || v.State != jobs.Failed || !strings.Contains(v.Message, "was unplugged") || len(j.Results()) != v.FilesDone {
		t.Errorf("%v, %+v", err, v)
	}
	entries, _ := os.ReadDir(folderB)
	if len(entries) != j.View().FilesDone {
		t.Errorf("%d files are there, %d were reported", len(entries), j.View().FilesDone)
	}
}

func TestPacer(t *testing.T) {
	var p pacer
	now := time.Now()
	total := time.Duration(0)
	for range 100 {
		total = p.use("1", 1<<20, now)
	}
	if want := 2768 * time.Millisecond; total < want-10*time.Millisecond || total > want+10*time.Millisecond {
		t.Errorf("99 MiB take %v, want %v", total, want)
	}
	if other := p.use("2", 1<<20, now); other != 0 {
		t.Errorf("another bus waits %v", other)
	}
	if later := p.use("1", 1<<20, now.Add(time.Minute)); later != 0 {
		t.Errorf("after a break it waits %v", later)
	}
}

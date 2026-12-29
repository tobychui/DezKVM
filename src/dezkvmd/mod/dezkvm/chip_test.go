package dezkvm

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

// guarded starts unless its chip is in work, like the keyboard driver.
type guarded struct {
	fakeDriver
	unit *UsbKvmDeviceInstance
}

func (g *guarded) start(ctx context.Context, d devices, fresh bool) (<-chan error, error) {
	if at := g.unit.parent.chipInWork.Load(); at != nil && *at == d.main.Path {
		return nil, errChipTaken
	}
	return g.fakeDriver.start(ctx, d, fresh)
}

// serialAdapter connects a serial adapter in a made-up /sys.
func serialAdapter(t *testing.T, sysfs, name, path string) {
	t.Helper()
	device := filepath.Join(sysfs, "devices", "usb1", path)
	class := filepath.Join(sysfs, "class", "tty")
	for _, dir := range []string{filepath.Join(sysfs, "bus", "usb", "devices"), filepath.Join(device, name), class} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(device, "devnum"), []byte("7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		filepath.Join(sysfs, "bus", "usb", "devices", path): device,
		filepath.Join(class, name):                          filepath.Join(device, name),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Skip("no symbolic links here:", err)
		}
	}
}

func TestUseKeyboardChip(t *testing.T) {
	d := newTestManager(t)
	d.option.SysFS = t.TempDir()
	serialAdapter(t, d.option.SysFS, "ttyUSB0", "1-1.3")
	serialAdapter(t, d.option.SysFS, "ttyUSB1", "1-4")

	unit := newUnit(d, "unit-1")
	driver := &guarded{unit: unit}
	unit.keyboardPart = newPart(driver, func() {}, func() {})
	d.units[unit.uuid] = unit
	unit.run(t.Context())
	t.Cleanup(unit.close)
	unit.setDevices(usbtree.Unit{Hub: "1-1", Serial: usbtree.Node{Kind: usbtree.Serial, Name: "/dev/ttyUSB0", Path: "1-1.3", Gen: "1-1.3#7"}})
	eventually(t, "start", inState(unit.keyboardPart, PartReady))

	if chips := d.KeyboardChips(); len(chips) != 2 || chips[0] != (KeyboardChip{"1-1.3", "/dev/ttyUSB0", "unit-1"}) || chips[1].Port != "" {
		t.Fatalf("%+v", chips)
	}
	err := d.UseKeyboardChip("1-1.3", func(c KeyboardChip, _ kvmhid.Opener) error {
		if starts, stops, _ := driver.counts(); starts != 1 || stops != 1 {
			t.Errorf("the port still uses its chip: %d starts, %d stops", starts, stops)
		}
		if state, reason := unit.keyboardPart.State(); state != PartFailed || reason != errChipTaken.Error() {
			t.Errorf("shown as %s, %q", state, reason)
		}
		if err := d.UseKeyboardChip("1-4", nil); err != ErrChipBusy {
			t.Error("two at once:", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if state, _ := unit.keyboardPart.State(); state != PartReady {
		t.Errorf("the port is %s afterwards", state)
	}
	// An adapter alone needs nothing to stop
	used := ""
	if err := d.UseKeyboardChip("1-4", func(c KeyboardChip, _ kvmhid.Opener) error { used = c.Device; return nil }); err != nil || used != "/dev/ttyUSB1" {
		t.Error(used, err)
	}
	if err := d.UseKeyboardChip("1-9", nil); err == nil {
		t.Error("a chip that is not there")
	}
	if starts, _, _ := driver.counts(); starts != 2 {
		t.Errorf("%d starts in the end", starts)
	}
}

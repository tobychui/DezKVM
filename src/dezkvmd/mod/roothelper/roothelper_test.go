//go:build linux

package roothelper

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm/storage"
)

// fake writes down what was asked for.
type fake struct {
	asked string
	fail  error
	file  string
}

func (f *fake) note(parts ...string) error {
	f.asked = strings.Join(parts, " ")
	return f.fail
}
func (f *fake) Mount(disk, id string) (string, error) { return "/mnt/" + id, f.note("mount", disk, id) }
func (f *fake) Unmount(disk string) error             { return f.note("unmount", disk) }
func (f *fake) Forget(id string) error                { return f.note("forget", id) }
func (f *fake) Rescan(disk string) error              { return f.note("rescan", disk) }
func (f *fake) Power(action string) error             { return f.note("power", action) }
func (f *fake) Format(disk, table string, parts []storage.PartitionSpec) error {
	return f.note("format", disk, table, parts[0].Filesystem, parts[0].Label)
}
func (f *fake) OpenDisk(disk string) (*os.File, error) {
	if err := f.note("open", disk); err != nil {
		return nil, err
	}
	return os.OpenFile(f.file, os.O_RDWR, 0)
}
func (f *fake) KernelLog() (*os.File, error) { return os.Open(f.file) }

func serveFake(t *testing.T, work Helper, uid int) client {
	t.Helper()
	path := filepath.Join(t.TempDir(), "helper.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go (&server{work: work, uid: uint32(uid)}).serve(listener)
	return client{path}
}

func TestRequests(t *testing.T) {
	work := &fake{file: filepath.Join(t.TempDir(), "disk")}
	os.WriteFile(work.file, []byte("old content"), 0600)
	c := serveFake(t, work, os.Getuid())

	folder, err := c.Mount("/dev/sda", "one")
	if err != nil || folder != "/mnt/one" || work.asked != "mount /dev/sda one" {
		t.Errorf("mount: %q %v, asked %q", folder, err, work.asked)
	}
	for want, do := range map[string]func() error{
		"unmount /dev/sda":                  func() error { return c.Unmount("/dev/sda") },
		"forget ":                           func() error { return c.Forget("") },
		"rescan /dev/sda":                   func() error { return c.Rescan("/dev/sda") },
		"power reboot":                      func() error { return c.Power(Reboot) },
		"format /dev/sda gpt ext4 My drive": func() error { return c.Format("/dev/sda", "gpt", []storage.PartitionSpec{{Filesystem: "ext4", Label: "My drive"}}) },
	} {
		if err := do(); err != nil || work.asked != want {
			t.Errorf("asked %q, want %q: %v", work.asked, want, err)
		}
	}

	// The opened disk can be written here
	disk, err := c.OpenDisk("/dev/sda")
	if err != nil {
		t.Fatal(err)
	}
	if disk.Name() != "/dev/sda" {
		t.Errorf("the disk is called %q", disk.Name())
	}
	if _, err := disk.WriteAt([]byte("new"), 0); err != nil {
		t.Error(err)
	}
	disk.Close()
	if now, _ := os.ReadFile(work.file); string(now) != "new content" {
		t.Errorf("the disk holds %q", now)
	}

	work.fail = errors.New("it is busy")
	if _, err := c.Mount("/dev/sda", "one"); err == nil || err.Error() != "it is busy" {
		t.Errorf("the error is %v", err)
	}
	if f, err := c.OpenDisk("/dev/sda"); err == nil || f != nil {
		t.Errorf("a file in spite of an error: %v %v", f, err)
	}
}

func TestNoHelper(t *testing.T) {
	c := client{filepath.Join(t.TempDir(), "missing.sock")}
	if err := c.Unmount("/dev/sda"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("%v", err)
	}
	// It ends in the middle of a request
	path := filepath.Join(t.TempDir(), "helper.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, _ := listener.Accept()
		io.ReadFull(conn, make([]byte, 10))
		conn.Close()
	}()
	if err := (client{path}).Unmount("/dev/sda"); err == nil {
		t.Error("no error from a helper that stopped")
	}
}

func TestOnlyTheRightUser(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may always ask")
	}
	work := &fake{}
	c := serveFake(t, work, os.Getuid()+1)
	if err := c.Power(Reboot); err == nil || work.asked != "" {
		t.Errorf("another user was served: %v, asked %q", err, work.asked)
	}
}

func TestWhatIsRefused(t *testing.T) {
	h := &here{folder: t.TempDir(), allowed: inPortUnit}
	for _, disk := range []string{"", "/dev/sda1", "/dev/mmcblk0", "/dev/../etc/passwd", "/dev/sda; reboot", "/dev/zero", "sda"} {
		if _, err := h.Mount(disk, "one"); err == nil {
			t.Errorf("mounted %q", disk)
		}
		if _, err := h.OpenDisk(disk); err == nil {
			t.Errorf("opened %q", disk)
		}
		if h.Format(disk, "", []storage.PartitionSpec{{Filesystem: "exfat"}}) == nil || h.Unmount(disk) == nil || h.Rescan(disk) == nil {
			t.Errorf("accepted %q", disk)
		}
	}
	h.allowed = func(string) error { return nil }
	for _, id := range []string{"", "..", "../etc", "a/b", "a b", strings.Repeat("a", 65)} {
		if _, err := h.Mount("/dev/sdzz", id); err == nil {
			t.Errorf("mounted in %q", id)
		}
	}
	if h.Forget("..") == nil || h.Power("") == nil || h.Power("halt; rm") == nil {
		t.Error("accepted nonsense")
	}
}

func TestMakeFolder(t *testing.T) {
	dir := t.TempDir()
	os.Symlink("/etc", filepath.Join(dir, "link"))
	if makeFolder(filepath.Join(dir, "link")) == nil {
		t.Error("a link counts as a folder")
	}
	os.Mkdir(filepath.Join(dir, "open"), 0777)
	os.Chmod(filepath.Join(dir, "open"), 0777)
	if makeFolder(filepath.Join(dir, "open")) == nil {
		t.Error("everybody may change the folder")
	}
	if err := makeFolder(filepath.Join(dir, "new")); os.Getuid() == 0 && err != nil {
		t.Error(err)
	}
}

type quiet struct{}

func (quiet) Step(string, string) {}
func (quiet) Wrote(int64)         {}
func (quiet) Checked(int64)       {}

// TestWithADisk formats a file that acts as a disk, never a real one. It has to
// run as root and does the part of the web part as the user nobody. As it makes
// a loop device, it only runs when somebody wants it:
//
//	sudo DEZKVM_TEST_DISK=1 go test -run TestWithADisk ./mod/roothelper
func TestWithADisk(t *testing.T) {
	if os.Getuid() != 0 || os.Getenv("DEZKVM_TEST_DISK") == "" {
		t.Skip("needs root and DEZKVM_TEST_DISK=1")
	}
	const nobody = 65534
	dir, err := os.MkdirTemp("/var/tmp", "dezkvm-disk-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	os.Chmod(dir, 0755)
	image := filepath.Join(dir, "disk.img")
	if f, err := os.Create(image); err != nil || f.Truncate(300<<20) != nil {
		t.Fatal(err)
	} else {
		f.Close()
	}
	out, err := exec.Command("losetup", "--find", "--show", "--partscan", image).CombinedOutput()
	if err != nil {
		t.Skipf("no loop devices here: %v %s", err, out)
	}
	disk := strings.TrimSpace(string(out))
	if !strings.HasPrefix(disk, "/dev/loop") {
		t.Fatalf("losetup says %q", disk)
	}
	defer exec.Command("losetup", "-d", disk).Run()

	h := &here{folder: filepath.Join(dir, "mnt"), owner: storage.Owner{UID: nobody, GID: nobody}, allowed: func(d string) error {
		if d != disk {
			return errors.New("not the test disk")
		}
		return nil
	}}
	defer h.Unmount(disk)
	c := serveFake(t, h, nobody)

	asNobody := func(script string, args ...string) error {
		cmd := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: nobody, Gid: nobody}}
		if out, err := cmd.CombinedOutput(); err != nil {
			return errors.New(err.Error() + " " + string(out))
		}
		return nil
	}
	for _, fs := range []string{"exfat", "fat32", "ntfs", "ext4"} {
		if err := c.Format(disk, "", []storage.PartitionSpec{{Filesystem: fs, Label: "TEST"}}); err != nil {
			t.Errorf("%s: %v", fs, err)
			continue
		}
		folder, err := c.Mount(disk, "port-1")
		if err != nil {
			t.Errorf("%s: %v", fs, err)
			continue
		}
		if folder != filepath.Join(dir, "mnt", "port-1") {
			t.Errorf("%s: mounted at %q", fs, folder)
		}
		if err := asNobody(`mkdir "$1/a" && echo hello > "$1/a/ü.txt" && mv "$1/a" "$1/b" && cat "$1/b/ü.txt" && rm -r "$1/b" && touch "$1/last"`, folder); err != nil {
			t.Errorf("%s: another user cannot work with the drive: %v", fs, err)
		}
		if again, err := c.Mount(disk, "port-1"); err != nil || again != folder {
			t.Errorf("%s: mounting it again: %q %v", fs, again, err)
		}
		if _, err := os.Stat(filepath.Join(folder, "last")); err != nil {
			t.Errorf("%s: %v", fs, err)
		}
		// Open files keep the drive here
		busy, err := os.Open(filepath.Join(folder, "last"))
		if err != nil {
			t.Fatal(err)
		}
		if c.Unmount(disk) == nil {
			t.Errorf("%s: unmounted with an open file", fs)
		}
		busy.Close()
		if err := c.Unmount(disk); err != nil {
			t.Errorf("%s: %v", fs, err)
		}
	}

	// An image: the web part gets the open disk
	dev, err := c.OpenDisk(disk)
	if err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte("DezKVM image "), 700000)
	if _, err := storage.WriteImage(context.Background(), dev, bytes.NewReader(content), quiet{}); err != nil {
		t.Error(err)
	}
	dev.Close()
	raw, err := os.Open(disk)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	got := make([]byte, len(content))
	if _, err := io.ReadFull(raw, got); err != nil || !bytes.Equal(got, content) {
		t.Errorf("the disk does not hold the image: %v", err)
	}
	if err := c.Rescan(disk); err != nil {
		t.Error(err)
	}
}

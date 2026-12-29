package roothelper

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm/storage"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

var (
	diskPattern = regexp.MustCompile(`^/dev/sd[a-z]{1,3}$`)
	idPattern   = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// here does the work in this process, which runs as root.
type here struct {
	folder  string // for the drives, one folder per port
	owner   storage.Owner
	allowed func(disk string) error
}

// inPortUnit refuses every disk that is not the drive of a port unit, such as
// the one this host starts from.
func inPortUnit(disk string) error {
	if !diskPattern.MatchString(disk) {
		return fmt.Errorf("%q is not a USB drive", disk)
	}
	if !usbtree.DiskInUnit(usbtree.Scan("/sys"), disk) {
		return fmt.Errorf("%s is not the drive of a port unit", disk)
	}
	return nil
}

// folderOf returns the folder for the drive of a port.
func (h *here) folderOf(id string) (string, error) {
	if !idPattern.MatchString(id) {
		return "", fmt.Errorf("%q is not the ID of a port", id)
	}
	folder, err := filepath.Abs(h.folder)
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, id), nil
}

func (h *here) Mount(disk, id string) (string, error) {
	if err := h.allowed(disk); err != nil {
		return "", err
	}
	mountPoint, err := h.folderOf(id)
	if err != nil {
		return "", err
	}
	target := disk
	if partitions, err := storage.GetDevicePartitionsInfoFromPath(disk); err == nil && len(partitions) > 0 {
		target = "/dev/" + partitions[0].Name
	}
	// Left behind by a dezkvmd that crashed, or the system was faster. Mounted
	// like that it may not be writable for the web part.
	if active, err := storage.GetMountPointFromDevicePath(target); err == nil {
		if err := storage.UnmountAllPartitions(disk); err != nil {
			if active == mountPoint {
				return active, checkFolder(active)
			}
			return "", err
		}
	}
	if err := h.Forget(id); err != nil {
		return "", err
	}
	if err := makeFolder(filepath.Dir(mountPoint)); err != nil {
		return "", err
	}
	if err := makeFolder(mountPoint); err != nil {
		return "", err
	}
	if err := storage.MountDevice(target, mountPoint, h.owner); err != nil {
		// Stopping the service may end the mount command after it did its work
		if active, _ := storage.GetMountPointFromDevicePath(target); active != mountPoint {
			return "", err
		}
	}
	if err := checkFolder(mountPoint); err != nil {
		_ = exec.Command("umount", mountPoint).Run()
		return "", err
	}
	return mountPoint, nil
}

// makeFolder makes a folder that only root can replace with something else.
func makeFolder(path string) error {
	if err := os.Mkdir(path, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("%s is not a folder", path)
	}
	if st.Uid != 0 || st.Mode&0022 != 0 {
		return fmt.Errorf("%s has to belong to root", path)
	}
	return nil
}

// checkFolder reports whether the folder can be listed.
func checkFolder(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.ReadDir(1); err != nil && err != io.EOF {
		return err
	}
	return nil
}

func (h *here) Unmount(disk string) error {
	// The other parts of the unit may be gone already
	if err := h.allowed(disk); err != nil && !h.onlyHere(disk) {
		return err
	}
	return storage.UnmountAllPartitions(disk)
}

// onlyHere reports whether the disk is mounted in the folder of the drives and
// nowhere else.
func (h *here) onlyHere(disk string) bool {
	mounts, err := h.mounts()
	if err != nil || !diskPattern.MatchString(disk) {
		return false
	}
	found := false
	for _, m := range mounts {
		if strings.TrimRight(m.device, "0123456789") != disk {
			continue
		}
		if m.id == "" {
			return false
		}
		found = true
	}
	return found
}

func (h *here) Forget(id string) error {
	if id != "" && !idPattern.MatchString(id) {
		return fmt.Errorf("%q is not the ID of a port", id)
	}
	mounts, err := h.mounts()
	if err != nil {
		return err
	}
	for _, m := range mounts {
		if m.id == "" || id != "" && m.id != id {
			continue
		}
		// The node may be back already, for the next drive that was plugged in
		if _, err := os.Stat(m.device); err == nil && id == "" {
			continue
		}
		log.Printf("Unmounting %s, its drive %s is gone\n", m.folder, m.device)
		if err := unix.Unmount(m.folder, unix.MNT_DETACH|unix.UMOUNT_NOFOLLOW); err != nil {
			return err
		}
	}
	return nil
}

type mounted struct {
	device, folder string
	id             string // of the port, "" outside the folder of the drives
}

func (h *here) mounts() ([]mounted, error) {
	raw, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return nil, err
	}
	folder, err := filepath.Abs(h.folder)
	if err != nil {
		return nil, err
	}
	var list []mounted
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		m := mounted{device: fields[0], folder: unescape(fields[1])}
		if id, inside := strings.CutPrefix(m.folder, folder+"/"); inside && idPattern.MatchString(id) {
			m.id = id
		}
		list = append(list, m)
	}
	return list, nil
}

// unescape reads a path of /proc/self/mounts.
func unescape(path string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(path)
}

func (h *here) Format(disk, partTable string, parts []storage.PartitionSpec) error {
	if err := h.allowed(disk); err != nil {
		return err
	}
	return storage.FormatDiskParts(disk, partTable, parts, h.owner)
}

func (h *here) OpenDisk(disk string) (*os.File, error) {
	if err := h.Unmount(disk); err != nil {
		return nil, err
	}
	return storage.OpenDisk(disk)
}

func (h *here) Rescan(disk string) error {
	if err := h.allowed(disk); err != nil {
		return err
	}
	storage.RescanPartitions(disk)
	return nil
}

func (h *here) Power(action string) error {
	command, err := powerCommand(action)
	if err != nil {
		return err
	}
	if out, err := exec.Command(command[0], command[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s failed: %w %s", strings.Join(command, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// powerCommand maps an action to the command that performs it.
func powerCommand(action string) ([]string, error) {
	_, err := exec.LookPath("systemctl")
	hasSystemctl := err == nil
	switch action {
	case Reboot:
		if hasSystemctl {
			return []string{"systemctl", "reboot"}, nil
		}
		return []string{"shutdown", "-r", "now"}, nil
	case Shutdown:
		if hasSystemctl {
			return []string{"systemctl", "poweroff"}, nil
		}
		return []string{"shutdown", "-h", "now"}, nil
	}
	return nil, fmt.Errorf("unknown action %q", action)
}

func (h *here) KernelLog() (*os.File, error) {
	return os.OpenFile("/dev/kmsg", os.O_RDONLY|unix.O_NONBLOCK, 0)
}

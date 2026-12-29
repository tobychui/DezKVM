// Package roothelper does the few things that need root, so that the web part
// of dezkvmd can run as a user without any rights:
//
//   - mount and unmount the USB drive of a port unit
//   - format it, or open it for writing an image
//   - restart or shut down the host
//   - open the kernel log, which tells about bad USB cables
//
// here_linux.go does the work. server_linux.go offers it on a unix socket and
// client_linux.go uses it from the web part. When dezkvmd itself runs as root,
// for example started by hand, there is no second process.
//
// The helper does not trust the web part: it only accepts disks that sit in a
// port unit, mounts them only inside its own folder, and never runs a command
// or opens a file that was sent to it.
package roothelper

import (
	"errors"
	"os"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm/storage"
)

const (
	// Socket is where the helper listens, only for User.
	Socket = "/run/dezkvmd/helper.sock"
	// User is the account of the web part.
	User = "dezkvm"

	Reboot   = "reboot"
	Shutdown = "shutdown"
)

// ErrNotRunning means that nobody can do what needs root.
var ErrNotRunning = errors.New("the helper for USB drives and power is not running, install dezkvmd again with install_service.sh")

// Helper does what needs root. A disk is the device node of a whole disk, for
// example /dev/sda, and id the ID of its port.
type Helper interface {
	// Mount mounts the first partition of the disk, or the disk itself if it
	// has none, and returns the folder.
	Mount(disk, id string) (string, error)
	// Unmount unmounts everything on the disk.
	Unmount(disk string) error
	// Forget cleans up after the drive of a port that is gone. Without an id
	// it does so for all ports.
	Forget(id string) error
	// Format erases the disk, which must not be in use.
	Format(disk, partTable string, parts []storage.PartitionSpec) error
	// OpenDisk unmounts the disk and opens it for writing an image.
	OpenDisk(disk string) (*os.File, error)
	// Rescan looks for the partitions of a new image.
	Rescan(disk string) error
	// Power restarts the host or shuts it down.
	Power(action string) error
	// KernelLog opens the messages of the kernel.
	KernelLog() (*os.File, error)
}

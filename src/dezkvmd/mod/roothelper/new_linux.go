package roothelper

import "os"

// New returns the helper for this process. mountFolder holds the folders of
// the drives.
func New(mountFolder string) Helper {
	if os.Geteuid() == 0 {
		return &here{folder: mountFolder, allowed: inPortUnit}
	}
	return client{Socket}
}

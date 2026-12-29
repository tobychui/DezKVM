package driveupload

/*
	driveupload - files on their way to a USB drive

	What is not complete yet waits in a folder on the drive itself (see
	mod/upload/store.go). So the drive can be switched to the computer or
	pulled out in between, and at the end the file only gets its name. The
	folder is deleted together with the last upload in it.
*/

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"imuslab.com/dezkvm/dezkvmd/mod/filecopy"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

// Folder has the uploads that are not complete. The file manager hides it.
const Folder = ".dezkvm-uploads"

// spareSpace is for the folders and tables of the file system.
const spareSpace = 1 << 20

var (
	errNotOurs = errors.New("the files on this drive belong to another Linux system, they can only be read here")
	errFolder  = errors.New("there is a folder with this name")
)

type drive struct{ root *os.Root }

// Open returns the uploads to the drive that is mounted at a folder. They have
// to be closed before it is unmounted. pace may slow them down, and changed is
// called when one starts or stops. Both may be nil.
func Open(folder string, pace func(ctx context.Context, n int64) error, changed func()) (*upload.Store, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	d := drive{root}
	return upload.OpenStore(root, upload.StoreOptions{
		Folder: Folder, Disk: "the USB drive", Removable: true, Pace: pace, Changed: changed,
		Check: d.check, Keep: d.keep, Explain: explain,
		Sync: func() error { return filecopy.Flush(root) },
	}), nil
}

func explain(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return errNotOurs // for example ext4, which knows owners
	}
	return filecopy.Reason(err)
}

// place returns where a file goes, for os.Root.
func place(info upload.Info) (folder, name string) {
	folder = filecopy.Clean(info.Folder)
	return folder, path.Join(folder, info.Name)
}

func (d drive) check(info *upload.Info, missing int64) error {
	folder, name := place(*info)
	if first, _, _ := strings.Cut(folder, "/"); first == Folder || folder == "." && info.Name == Folder {
		return errors.New("DezKVM needs this folder itself")
	}
	free, err := filecopy.CheckFile(d.root, name, info.Size)
	if err != nil {
		return err
	}
	if free -= missing + spareSpace; info.Size > free {
		return fmt.Errorf("there is not enough space on the USB drive: %.1f MB are needed, %.1f MB can be used", float64(info.Size)/1e6, float64(max(free, 0))/1e6)
	}
	// Also finds names that are too long. A folder may be missing, it is
	// created at the end.
	if old, err := d.root.Lstat(name); err == nil && info.Replace && old.IsDir() {
		return errFolder
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return explain(err)
	}
	info.Folder = path.Join("/", folder)
	info.User = "" // the drive goes to other computers
	return nil
}

func (d drive) keep(data string, info upload.Info, _ string) (string, error) {
	folder, name := place(info)
	if err := d.root.MkdirAll(folder, 0750); err != nil {
		return "", err
	}
	if old, err := d.root.Lstat(name); err == nil && !(info.Replace && old.Mode().IsRegular()) {
		name = filecopy.OtherName(d.root, name)
	}
	if err := d.root.Rename(data, name); err != nil {
		return "", err
	}
	return path.Base(name), nil
}

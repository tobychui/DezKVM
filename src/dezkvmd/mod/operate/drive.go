package operate

/*
	drive.go - the files on the USB drive of a port, and uploads
*/

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/driveupload"
	"imuslab.com/dezkvm/dezkvmd/mod/filecopy"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

// File is an entry of a folder.
type File struct {
	Name     string    `json:"name"`
	Folder   bool      `json:"folder,omitempty"`
	Size     int64     `json:"size_bytes"`
	Modified time.Time `json:"modified"`
}

// shown is how a path looks to programs and in the log.
func shown(name string) string { return "/" + strings.TrimPrefix(name, ".") }

// drive opens the USB drive. Nothing can lead out of it, links included.
func (c *Call) drive() (*os.Root, error) {
	folder, err := c.Unit.GetMassStorageMountPoint()
	if err != nil {
		return nil, coded{DriveAway, err}
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, fail(DriveAway, "the USB drive cannot be read")
	}
	return root, nil
}

// plain leaves out the path that the error repeats.
func plain(name string, err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fail(NotFound, "there is no %s on the USB drive", shown(name))
	case errors.Is(err, fs.ErrPermission):
		return fail(NotAllowed, "%s cannot be used, the drive is write-protected or its files belong to another Linux system", shown(name))
	}
	var in *fs.PathError
	if errors.As(err, &in) {
		return fmt.Errorf("%s: %w", shown(name), in.Err)
	}
	return err
}

// ListFiles lists a folder, but not more than that many entries.
func (c *Call) ListFiles(folder string, most int) (name string, list []File, more bool, err error) {
	name = filecopy.Clean(folder)
	c.Action = "Listed the folder " + shown(name)
	root, err := c.drive()
	if err != nil {
		return "", nil, false, err
	}
	defer root.Close()
	opened, err := root.Open(name)
	if err != nil {
		return "", nil, false, plain(name, err)
	}
	defer opened.Close()
	found, err := opened.ReadDir(most + 2) // one of them may be hidden
	if err != nil && err != io.EOF {
		return "", nil, false, plain(name, err)
	}
	list = []File{}
	for _, f := range found {
		if name == "." && f.Name() == driveupload.Folder {
			continue
		}
		if len(list) == most {
			return shown(name), list, true, nil
		}
		e := File{Name: f.Name(), Folder: f.IsDir()}
		if info, err := f.Info(); err == nil {
			e.Modified = info.ModTime().Truncate(time.Second)
			if !e.Folder {
				e.Size = info.Size()
			}
		}
		list = append(list, e)
	}
	return shown(name), list, false, nil
}

// OpenFile opens a file for reading.
func (c *Call) OpenFile(name string) (*os.File, fs.FileInfo, error) {
	name = filecopy.Clean(name)
	c.Action = "Read " + shown(name)
	root, err := c.drive()
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	// Opening something like a pipe would block
	info, err := root.Stat(name)
	if err != nil {
		return nil, nil, plain(name, err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fail(BadInput, "%s is not a file", shown(name))
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, nil, plain(name, err)
	}
	return file, info, nil
}

// change does something to a file or folder, but never to the whole drive.
func (c *Call) change(name, action string, do func(root *os.Root, name string) error) error {
	name = filecopy.Clean(name)
	c.Action = action + " " + shown(name)
	if name == "." {
		return fail(BadInput, "the path needs the name of a file or folder")
	}
	root, err := c.drive()
	if err != nil {
		return err
	}
	defer root.Close()
	if err := do(root, name); err != nil {
		return plain(name, err)
	}
	return nil
}

// WriteFile writes a small file. Folders are made as needed.
func (c *Call) WriteFile(name string, content []byte, replace bool) error {
	return c.change(name, "Wrote", func(root *os.Root, name string) error {
		if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
			return plain(path.Dir(name), err)
		}
		flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
		if replace {
			flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		}
		file, err := root.OpenFile(name, flags, 0o644)
		if errors.Is(err, fs.ErrExist) {
			return existsAlready(name)
		}
		if err != nil {
			return err
		}
		_, err = file.Write(content)
		return errors.Join(err, file.Sync(), file.Close())
	})
}

func existsAlready(name string) error {
	return fail(Exists, "%s exists already, set replace to write it anew", shown(name))
}

// MakeFolder makes a folder and those that lead to it.
func (c *Call) MakeFolder(name string) error {
	return c.change(name, "Made the folder", func(root *os.Root, name string) error {
		if info, err := root.Lstat(name); err == nil && !info.IsDir() {
			return fail(Exists, "%s is a file", shown(name))
		}
		return root.MkdirAll(name, 0o755)
	})
}

// DeleteFile deletes a file, or a folder with everything in it.
func (c *Call) DeleteFile(name string) error {
	return c.change(name, "Deleted", func(root *os.Root, name string) error {
		if _, err := root.Lstat(name); err != nil {
			return err
		}
		return root.RemoveAll(name)
	})
}

// MoveFile moves or renames a file or folder. It never replaces anything.
func (c *Call) MoveFile(from, to string) error {
	to = filecopy.Clean(to)
	err := c.change(from, "Moved", func(root *os.Root, name string) error {
		if to == "." {
			return fail(BadInput, "the new path needs the name of the file or folder")
		}
		before, err := root.Lstat(name)
		if err != nil {
			return err
		}
		// On FAT, "a" and "A" are the same file, which may get the other name
		if old, err := root.Lstat(to); err == nil && !os.SameFile(before, old) {
			return fail(Exists, "%s exists already", shown(to))
		}
		if err := root.MkdirAll(path.Dir(to), 0o755); err != nil {
			return plain(path.Dir(to), err)
		}
		return root.Rename(name, to)
	})
	c.Action += " to " + shown(to)
	return err
}

// SwitchDrive connects the USB drive to the KVM or to the computer.
func (c *Call) SwitchDrive(to string) error {
	switch to {
	case "kvm":
		c.Action = "Connected the USB drive to the KVM"
	case "computer":
		c.Action = "Connected the USB drive to the computer"
	default:
		c.Action = "Switched the USB drive"
		return oneOf("to", to, DriveSides...)
	}
	return c.Unit.SwitchDrive(to == "kvm")
}

// DriveSides are the choices of SwitchDrive.
var DriveSides = []string{"kvm", "computer"}

/* ---- Uploads ---- */

// Upload is a file that comes in parts.
type Upload struct {
	ID       string    `json:"id,omitempty"` // of one that comes in parts
	Name     string    `json:"name"`
	Size     int64     `json:"size_bytes"`
	Received int64     `json:"received_bytes"` // the next part starts here
	Until    time.Time `json:"until,omitzero"` // when it is deleted if it does not go on
	Done     bool      `json:"done"`           // the file is in its place
	SHA256   string    `json:"sha256,omitempty"`
}

// Uploads takes files for one place.
type Uploads struct {
	store *upload.Store
	open  upload.Open
	added func(name string) // writes the log
}

func newUploadID() string {
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return hex.EncodeToString(id)
}

// DriveUploads returns the uploads to the USB drive of the port.
func (c *Call) DriveUploads() (*Uploads, error) {
	store, err := c.Unit.Uploads()
	if err != nil {
		return nil, err
	}
	return &Uploads{store, store.Open(c.Who()), func(name string) { c.Action = "Uploaded " + name + " to the USB drive" }}, nil
}

// LibraryUploads returns the uploads to the image library.
func (c *Call) LibraryUploads() (*Uploads, error) {
	if err := c.OnAnyPort(); err != nil {
		return nil, err
	}
	store, open := c.Host.ImageUploads()
	return &Uploads{store, open(c.Who()), func(name string) { c.Action = "Added the image " + name + " to the library" }}, nil
}

// CheckImage reports whether an image may be added under this name.
func (c *Call) CheckImage(name string, replace bool) error {
	if err := c.OnAnyPort(); err != nil {
		return err
	}
	if !replace && c.hasImage(name) == nil {
		return fail(Exists, "there is an image %s already, set replace to write it anew", name)
	}
	return nil
}

// CheckTarget reports whether a file may be written to the USB drive. Uploads
// would give it another name if that one is taken.
func (c *Call) CheckTarget(name string, replace bool) (folder, base string, err error) {
	name = filecopy.Clean(name)
	if name == "." {
		return "", "", fail(BadInput, "the path needs a file name")
	}
	root, err := c.drive()
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	switch info, err := root.Lstat(name); {
	case err == nil && info.IsDir():
		return "", "", fail(Exists, "%s is a folder", shown(name))
	case err == nil && !replace:
		return "", "", existsAlready(name)
	}
	return path.Dir(name), path.Base(name), nil
}

// Start prepares an upload that comes in parts.
func (u *Uploads) Start(ctx context.Context, folder, name string, size int64, replace bool) (Upload, error) {
	id := newUploadID()
	_, _, release, err := u.open(ctx, upload.Start{ID: id, Name: name, Folder: folder, Size: size, Replace: replace})
	if err != nil {
		return Upload{}, notStarted(err)
	}
	release(true) // the first part follows, so the drive must stay
	return u.Find(id)
}

// notStarted sorts the reasons why a file is not taken, such as its name or
// size.
func notStarted(err error) error {
	if errors.Is(err, upload.ErrAway) || errors.Is(err, upload.ErrAgain) || errors.Is(err, context.Canceled) {
		return err
	}
	return coded{BadInput, err}
}

// Find tells how far an upload is.
func (u *Uploads) Find(id string) (Upload, error) {
	found, result := u.store.Find(id)
	switch {
	case result != nil:
		return Upload{ID: id, Name: result.Name, Size: result.Size, Received: result.Size, Done: true, SHA256: result.SHA256}, nil
	case found == nil:
		return Upload{}, upload.ErrUnknown
	}
	return Upload{ID: id, Name: found.Name, Size: found.Size, Received: found.Have, Until: found.Until}, nil
}

// Delete ends an upload and deletes what has arrived.
func (u *Uploads) Delete(id string) error { return u.store.Delete(id) }

// Receive takes a part of an upload.
func (u *Uploads) Receive(ctx context.Context, id string, from int64, body io.Reader, stop func()) (Upload, error) {
	found, err := u.Find(id)
	if err != nil || found.Done {
		return found, err
	}
	have, err := upload.Receive(ctx, u.open, upload.Start{ID: id, Size: found.Size, Again: true}, from, body, stop)
	found.Received = have
	return found, err
}

// Finish checks a complete upload and puts the file into its place. If that
// takes longer than most, Done is false and Finish has to be called again.
func (u *Uploads) Finish(ctx context.Context, id string, most time.Duration) (Upload, error) {
	found, err := u.Find(id)
	if err != nil || found.Done {
		return found, err
	}
	if found.Received < found.Size {
		return found, fail(BadInput, "the upload is not complete, %d of %d bytes are here", found.Received, found.Size)
	}
	result, err := upload.Finish(ctx, u.open, upload.Start{ID: id, Size: found.Size, Again: true}, most)
	if err != nil || result == nil {
		return found, err
	}
	u.added(result.Name)
	return u.Find(id)
}

// Whole takes a file that comes in one piece.
func (u *Uploads) Whole(ctx context.Context, folder, name string, size int64, replace bool, body io.Reader, stop func()) (done Upload, err error) {
	start, err := u.Start(ctx, folder, name, size, replace)
	if err != nil {
		return start, err
	}
	defer func() {
		if err != nil {
			_ = u.Delete(start.ID) // nobody knows its ID
		}
	}()
	if start, err = u.Receive(ctx, start.ID, 0, body, stop); err != nil {
		return start, err
	}
	done, err = u.Finish(ctx, start.ID, 0)
	done.ID = ""
	return done, err
}

package storage

/*
	filemanager.go

	Lists, creates, deletes, renames, moves and sends the files of a drive. All
	of it goes through os.Root: a drive may come with symbolic links that lead
	to files of this host, and those must not be followed. Copying is done by
	mod/filecopy, uploads by mod/driveupload.
*/

import (
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/driveupload"
	"imuslab.com/dezkvm/dezkvmd/mod/filecopy"
)

// FileEntry represents a single entry returned by ListDir.
type FileEntry struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	IsDir   bool      `json:"is_dir"`
	ModTime time.Time `json:"mod_time"`
	Mode    string    `json:"mode"`
}

var (
	errNotAFile = errors.New("this is not a file")
	errNotOurs  = errors.New("the files on this drive belong to another Linux system, they can only be read here")
)

// ListDir returns the entries of a folder of the drive.
func ListDir(rootDir, relPath string) ([]FileEntry, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := filecopy.Clean(relPath)
	folder, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	entries, err := folder.ReadDir(-1)
	if err != nil {
		return nil, err
	}

	result := make([]FileEntry, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || name == "." && e.Name() == driveupload.Folder {
			continue
		}
		result = append(result, FileEntry{
			Name:    e.Name(),
			Size:    info.Size(),
			IsDir:   e.IsDir(),
			ModTime: info.ModTime(),
			Mode:    info.Mode().String(),
		})
	}
	return result, nil
}

// CreateFile creates an empty file and the folders that lead to it. It fails
// if the file exists already.
func CreateFile(rootDir, relPath string) error {
	return change(rootDir, relPath, func(root *os.Root, name string) error {
		if err := root.MkdirAll(path.Dir(name), 0750); err != nil {
			return err
		}
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
		if err != nil {
			return err
		}
		return f.Close()
	})
}

// CreateDir creates a folder and the folders that lead to it.
func CreateDir(rootDir, relPath string) error {
	return change(rootDir, relPath, func(root *os.Root, name string) error { return root.MkdirAll(name, 0750) })
}

// Delete removes a file or a folder with everything in it.
func Delete(rootDir, relPath string) error {
	return change(rootDir, relPath, (*os.Root).RemoveAll)
}

// change runs an action on a file or folder, but never on the whole drive.
func change(rootDir, relPath string, action func(root *os.Root, name string) error) error {
	name := filecopy.Clean(relPath)
	if name == "." {
		return errors.New("this needs a file or folder, not the whole drive")
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = action(root, name); errors.Is(err, fs.ErrPermission) {
		return errNotOurs // for example ext4, which knows owners
	}
	return err
}

// Rename gives a file or folder another name in the same folder.
func Rename(rootDir, relPath, newName string) error {
	if strings.ContainsAny(newName, `/\`) || newName == "." || newName == ".." {
		return errors.New("the new name must not contain slashes")
	}
	return change(rootDir, relPath, func(root *os.Root, name string) error {
		return move(root, name, path.Join(path.Dir(name), newName))
	})
}

// Move moves a file or folder to another place on the same drive.
func Move(rootDir, srcRelPath, dstRelPath string) error {
	return change(rootDir, srcRelPath, func(root *os.Root, name string) error {
		target := filecopy.Clean(dstRelPath)
		if err := root.MkdirAll(path.Dir(target), 0750); err != nil {
			return err
		}
		return move(root, name, target)
	})
}

// move never replaces anything.
func move(root *os.Root, from, to string) error {
	before, err := root.Lstat(from)
	if err != nil {
		return err
	}
	// On FAT, "a" and "A" are the same file, which may get the other name
	if old, err := root.Lstat(to); err == nil && !os.SameFile(before, old) {
		return fmt.Errorf("%s exists already", path.Base(to))
	}
	return root.Rename(from, to)
}

// FilePath returns the full path of a file on the drive for programs that
// open it themselves.
func FilePath(rootDir, relPath string) (string, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	name := filecopy.Clean(relPath)
	if _, err := statFile(root, name); err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(rootDir, filepath.FromSlash(name)))
}

func statFile(root *os.Root, name string) (fs.FileInfo, error) {
	info, err := root.Stat(name)
	if err == nil && !info.Mode().IsRegular() {
		return nil, errNotAFile
	}
	return info, err
}

// ServeFile sends the file at relPath for the browser to save it. ViewFile is
// for looking at it.
func ServeFile(rootDir, relPath string, w http.ResponseWriter, r *http.Request) error {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	defer root.Close()
	name := filecopy.Clean(relPath)
	info, err := statFile(root, name)
	if err != nil {
		return err
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
	http.ServeContent(w, r, "", info.ModTime(), f)
	return nil
}

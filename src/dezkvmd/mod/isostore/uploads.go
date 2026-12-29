package isostore

/*
	uploads.go - images on their way into the library

	An upload waits in .uploads until it is complete (see mod/upload/store.go).
*/

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

const (
	uploadsFolder = ".uploads"
	// spareSpace stays free on the disk of the host
	spareSpace = 200 << 20
	// deleteOldEvery is how often uploads are deleted that nobody goes on with
	deleteOldEvery = 6 * time.Hour
)

func (m *Manager) openStore() error {
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return err
	}
	m.store = upload.OpenStore(root, upload.StoreOptions{
		Folder: uploadsFolder, Disk: "the KVM host", Reserve: true, Changed: m.changed,
		Check: m.checkUpload, Keep: m.addImage, Sync: func() error { return syncFolder(m.dir) },
	})
	var again func()
	again = func() {
		time.AfterFunc(deleteOldEvery, func() {
			m.store.DeleteOld()
			again()
		})
	}
	again()
	return nil
}

// Close ends the uploads, they can go on after the restart.
func (m *Manager) Close() {
	m.store.Close(fmt.Errorf("%w: DezKVM is being restarted", upload.ErrAgain))
}

// Uploads lists what is not complete yet, the oldest first.
func (m *Manager) Uploads() []upload.Unfinished { return m.store.List() }

// DeleteUpload ends an upload and deletes what has arrived.
func (m *Manager) DeleteUpload(id string) error {
	err := m.store.Delete(id)
	if errors.Is(err, upload.ErrUnknown) {
		return fmt.Errorf("the upload was %w", ErrNotFound)
	}
	return err
}

// Store has the uploads that are not complete yet.
func (m *Manager) Store() *upload.Store { return m.store }

// OpenUpload starts an upload or goes on with one. It returns an upload.Open
// for a user.
func (m *Manager) OpenUpload(user string) upload.Open { return m.store.Open(user) }

func (m *Manager) checkUpload(info *upload.Info, _ int64) error {
	name, err := SanitizeName(info.Name)
	switch {
	case err != nil:
		return err
	case info.Size == 0:
		return errors.New("the file is empty")
	case m.exists(name) && !info.Replace:
		return fmt.Errorf("an image named %s already exists", name)
	}
	if free, _, err := diskSpace(m.dir); err == nil && free < info.Size+spareSpace {
		return fmt.Errorf("there is not enough space on the KVM host: the image needs %.1f GB, %.1f GB can be used",
			float64(info.Size)/1e9, float64(max(free-spareSpace, 0))/1e9)
	}
	info.Name, info.Folder = name, ""
	return nil
}

// addImage gives a checked upload its name in the library.
func (m *Manager) addImage(data string, upload upload.Info, sum string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	name, err := SanitizeName(upload.Name)
	if err != nil {
		return "", err
	}
	if !upload.Replace { // another one may have come meanwhile
		ext := filepath.Ext(name)
		for n := 2; m.exists(name); n++ {
			name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(upload.Name, ext), n, ext)
		}
	}
	target := filepath.Join(m.dir, name)
	if err := os.Rename(filepath.Join(m.dir, data), target); err != nil {
		return "", err
	}
	if info, err := os.Stat(target); err == nil {
		m.info[name] = Entry{Size: info.Size(), ModTime: info.ModTime(), SHA256: sum, User: upload.User}
		m.saveInfoLocked()
	}
	return name, nil
}

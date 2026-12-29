package dezkvm

/*
	uploads.go - files that pages send to the drive

	Uploads keep files open on the drive. While a page is sending, the drive
	cannot be unmounted, switched or erased, also not in the short breaks
	between two files or when the connection of the page is lost. It can when
	the uploads are paused: what is not complete stays on the drive (see
	mod/driveupload) and goes on when it is back.
*/

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/driveupload"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

var (
	errReceiving = errors.New("files are being uploaded to the USB drive, wait for them or pause the uploads")
	errRestart   = fmt.Errorf("%w: DezKVM is being restarted", upload.ErrAgain)
)

// Uploads returns the uploads to the drive. It fails with upload.ErrAway while
// there is no drive.
func (i *UsbKvmDeviceInstance) Uploads() (*upload.Store, error) {
	i.uploadsMu.Lock()
	defer i.uploadsMu.Unlock()
	folder, err := i.GetMassStorageMountPoint()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", upload.ErrAway, err)
	}
	if i.uploads == nil {
		var s *upload.Store
		s, err = driveupload.Open(folder, i.pace, func() { i.receiving.follow(s, i.changed) })
		i.uploads = s
	}
	return i.uploads, err
}

func (i *UsbKvmDeviceInstance) endUploads(cause error) {
	i.uploadsMu.Lock()
	defer i.uploadsMu.Unlock()
	i.closeUploads(cause)
}

// closeUploads closes all files on the drive. The caller has locked uploadsMu.
func (i *UsbKvmDeviceInstance) closeUploads(cause error) {
	if i.uploads != nil {
		i.uploads.Close(cause)
		i.uploads = nil
	}
}

// uploadBreak is how long it stays true that files arrive after the last one.
// The next one starts within this time.
const uploadBreak = time.Second

// receiving tells whether files arrive, without a change for every file.
type receiving struct {
	on    atomic.Bool
	mu    sync.Mutex
	store *upload.Store // which said so
	end   *time.Timer   // the break after the last file
}

// follow is called after uploads started or stopped.
func (r *receiving) follow(s *upload.Store, changed func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	busy := s != nil && s.Busy()
	if !busy && r.store != s {
		return // a drive that was there before
	}
	r.store = s
	if r.end != nil {
		r.end.Stop()
		r.end = nil
	}
	if busy {
		if !r.on.Swap(true) {
			changed()
		}
		return
	}
	var end *time.Timer
	end = time.AfterFunc(uploadBreak, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.end == end && r.on.Swap(false) {
			changed()
		}
	})
	r.end = end
}

// takeFromUploads is takeDrive for what cannot be done while files arrive.
func (i *UsbKvmDeviceInstance) takeFromUploads(job string) (func(), error) {
	for end := time.Now().Add(2 * uploadBreak); i.receiving.on.Load(); time.Sleep(uploadBreak / 20) {
		i.uploadsMu.Lock()
		busy := i.uploads != nil && i.uploads.Busy()
		i.uploadsMu.Unlock()
		if busy || time.Now().After(end) {
			return nil, errReceiving
		}
	}
	return i.takeDrive(job)
}

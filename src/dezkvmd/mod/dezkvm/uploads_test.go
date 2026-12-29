package dezkvm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
	"imuslab.com/dezkvm/dezkvmd/mod/upload/uploadtest"
)

// TestUploadKeepsTheDrive checks that nobody takes the drive away while a page
// is sending, and that an upload ends when it is pulled out.
func TestUploadKeepsTheDrive(t *testing.T) {
	d := newTestManager(t)
	a, folder := withDrive(t, d, "a", "1-1")
	uploads, err := a.Uploads()
	if err != nil {
		t.Fatal(err)
	}
	srv := uploadtest.Serve(t, uploads.Open("me"))
	p := uploadtest.Open(t, srv, uploadtest.File(3*upload.ChunkSize), nil)
	p.Want("state")
	p.SendChunks(0, 2)
	p.WaitWritten(2)

	if !a.View().Receiving {
		t.Error("the pages do not know that files arrive")
	}
	if err := a.UnmountMassStorage(); !IsDriveBusy(err) || !strings.Contains(err.Error(), "uploaded") {
		t.Errorf("unmount: %v", err)
	}
	if err := a.FormatDrive("", nil); !IsDriveBusy(err) || strings.Contains(err.Error(), "open") {
		t.Errorf("format: %v", err)
	}
	if again, err := a.Uploads(); again != uploads || err != nil {
		t.Errorf("another store, %v", err)
	}

	// It is pulled out. There is no helper here that could clean up.
	a.mu.Lock()
	a.devices.Disk.Name, a.devices.Disk.Gen = "", "nothing"
	a.mu.Unlock()
	a.syncDrive()
	if e := p.Want("error"); e.Code != "away" {
		t.Errorf("%+v", e)
	}
	if _, err := a.Uploads(); !errors.Is(err, upload.ErrAway) {
		t.Errorf("without a drive: %v", err)
	}

	// The same drive comes back
	a.mu.Lock()
	a.devices.Disk.Name, a.devices.Disk.Gen = "/nowhere/a", "a2"
	a.driveGen, a.mountPoint = "a2", folder
	a.mu.Unlock()
	if uploads, err = a.Uploads(); err != nil {
		t.Fatal(err)
	}
	p = uploadtest.Open(t, uploadtest.Serve(t, uploads.Open("me")), p.Data, map[string]any{"again": true})
	if s := p.Want("state"); s.Have != 2 {
		t.Errorf("%d chunks are here", s.Have)
	}
	p.SendChunks(2, 3)
	p.Finish()
	p.Want("done")
	if info, err := os.Stat(filepath.Join(folder, "debian.iso")); err != nil || info.Size() != int64(len(p.Data)) {
		t.Errorf("%v, %v", info, err)
	}
	a.endUploads(errRestart)
}

// TestDriveIsHeld checks how long the drive cannot be switched: in the break
// between two files and while the page has lost its connection, but not after
// a pause.
func TestDriveIsHeld(t *testing.T) {
	d := newTestManager(t)
	a, _ := withDrive(t, d, "a", "1-1")
	uploads, err := a.Uploads()
	if err != nil {
		t.Fatal(err)
	}
	defer a.endUploads(errRestart)
	srv := uploadtest.Serve(t, uploads.Open("me"))
	held := func() bool {
		release, err := a.takeFromUploads(jobSwitch)
		if err == nil {
			release()
		} else if !IsDriveBusy(err) {
			t.Error(err)
		}
		return err != nil
	}
	open := func(id string, again bool) *uploadtest.Page {
		p := uploadtest.Open(t, srv, uploadtest.File(3*upload.ChunkSize), map[string]any{"id": id, "name": id + ".iso", "again": again})
		p.Want("state")
		return p
	}
	if held() {
		t.Error("held before anything came")
	}

	// One file after the other
	p := open("first-0123456789", false)
	p.SendChunks(0, 3)
	p.Finish()
	p.Want("done")
	if !a.View().Receiving {
		t.Error("the break between two files can be seen")
	}
	p = open("second-0123456789", false)
	p.SendChunks(0, 1)
	p.WaitWritten(1)
	if !held() {
		t.Error("not held while a file arrives")
	}

	// The connection breaks
	p.Conn.UnderlyingConn().Close()
	time.Sleep(uploadBreak * 3 / 2)
	if !held() || !a.View().Receiving {
		t.Error("not held after the connection was lost")
	}
	p = open("second-0123456789", true)

	// The page pauses
	msg := websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")
	if err := p.Conn.WriteMessage(websocket.CloseMessage, msg); err != nil {
		t.Fatal(err)
	}
	time.Sleep(uploadBreak / 5)
	if held() {
		t.Error("held after a pause")
	}
	if a.View().Receiving {
		t.Error("the pages still show that files arrive")
	}
}

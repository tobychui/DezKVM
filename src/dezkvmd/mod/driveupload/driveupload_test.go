package driveupload

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/filecopy"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
	"imuslab.com/dezkvm/dezkvmd/mod/upload/uploadtest"
)

// openDrive returns the uploads to a folder. The uploads come from start.
func openDrive(t *testing.T, folder string) (*upload.Store, func(data []byte, start map[string]any) *uploadtest.Page) {
	t.Helper()
	s, err := Open(folder, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(upload.ErrAway) })
	srv := uploadtest.Serve(t, s.Open("toby"))
	return s, func(data []byte, start map[string]any) *uploadtest.Page {
		t.Helper()
		return uploadtest.Open(t, srv, data, start)
	}
}

func files(t *testing.T, folder string) string {
	t.Helper()
	var names []string
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, ", ")
}

func idle(t *testing.T, s *upload.Store) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); slices.ContainsFunc(s.List(), func(u upload.Unfinished) bool { return u.Active }); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the connection does not end")
		}
	}
}

func TestFiles(t *testing.T) {
	t.Parallel()
	drive := t.TempDir()
	if err := os.WriteFile(filepath.Join(drive, "old.txt"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	s, start := openDrive(t, drive)
	send := func(folder, name string, data []byte, replace bool) string {
		t.Helper()
		id := fmt.Sprintf("upload-with-%d-bytes", len(data))
		p := start(data, map[string]any{"id": id, "folder": folder, "name": name, "replace": replace})
		p.Want("state")
		p.SendChunks(0, p.Chunks())
		p.Finish()
		done := p.Want("done")
		if done.SHA256 != uploadtest.Sum(data) {
			t.Errorf("%s: %+v", name, done)
		}
		got, err := os.ReadFile(filepath.Join(drive, filepath.Join("/", folder), done.Name))
		if err != nil || !bytes.Equal(got, data) {
			t.Errorf("%s has %d bytes, want %d, or they are different (%v)", done.Name, len(got), len(data), err)
		}
		return done.Name
	}
	data := uploadtest.File(2*upload.ChunkSize + 7)
	for _, c := range []struct {
		folder, name string
		data         []byte
		replace      bool
		want         string
	}{
		{"/", "a.txt", data, false, "a.txt"},
		{"/", "empty", nil, false, "empty"},
		{"/new/folder", "b", data[:5], false, "b"}, // created on the way
		{"/", "old.txt", data[:6], false, "old (2).txt"},
		{"/", "old.txt", data[:7], true, "old.txt"},
		{"../../new", "c", data[:8], false, "c"}, // does not leave the drive
	} {
		if name := send(c.folder, c.name, c.data, c.replace); name != c.want {
			t.Errorf("%s got the name %s", c.name, name)
		}
	}
	if got := files(t, drive); got != "a.txt, empty, new, old (2).txt, old.txt" { // and nothing is left
		t.Error(got)
	}
	if len(s.List()) != 0 || s.Busy() {
		t.Errorf("%+v", s.List())
	}
}

// TestDriveLeaves takes the drive away during an upload. It goes on when the
// drive is back.
func TestDriveLeaves(t *testing.T) {
	t.Parallel()
	drive := t.TempDir()
	s, start := openDrive(t, drive)
	where := map[string]any{"folder": "photos", "name": "film.mp4"}
	p := start(uploadtest.File(12*upload.ChunkSize+1), where)
	p.Want("state")
	p.SendChunks(0, 9)
	p.WaitWritten(9)
	if !s.Busy() {
		t.Error("nothing is sent")
	}
	s.Close(upload.ErrAway)
	if e := p.Want("error"); e.Code != "away" {
		t.Errorf("%+v", e)
	}
	if e := start(p.Data, where).Want("error"); e.Code != "away" {
		t.Errorf("while the drive is away: %+v", e)
	}

	s, start = openDrive(t, drive)
	list := s.List()
	if len(list) != 1 || list[0].Have != 9*upload.ChunkSize || list[0].Folder != "/photos" || list[0].Active || list[0].User != "" {
		t.Fatalf("%+v", list)
	}
	where["again"] = true
	p = start(p.Data, where)
	if state := p.Want("state"); state.Have != 9 || !bytes.Equal(state.Hashes, p.Hashes(9)) {
		t.Fatalf("%d chunks are here", state.Have)
	}
	p.SendChunks(9, p.Chunks())
	p.Finish()
	p.Want("done")
	if got, _ := os.ReadFile(filepath.Join(drive, "photos", "film.mp4")); !bytes.Equal(got, p.Data) {
		t.Errorf("%d bytes arrived", len(got))
	}
	if got := files(t, drive); got != "photos" {
		t.Error(got)
	}
}

func TestRefused(t *testing.T) {
	t.Parallel()
	drive := t.TempDir()
	if err := os.Mkdir(filepath.Join(drive, "folder"), 0755); err != nil {
		t.Fatal(err)
	}
	s, start := openDrive(t, drive)
	if runtime.GOOS != "linux" { // there the drive has the file system of the disk
		if e := start(nil, map[string]any{"name": "what?.txt"}).Want("error"); !strings.Contains(e.Message, "does not allow") {
			t.Errorf("%+v", e)
		}
	}
	for what, c := range map[string]struct {
		start map[string]any
		want  string
	}{
		"path":         {map[string]any{"name": "../x"}, "invalid"},
		"no name":      {map[string]any{"name": ""}, "invalid"},
		"parent":       {map[string]any{"name": ".."}, "invalid"},
		"our folder":   {map[string]any{"name": Folder}, "itself"},
		"in it":        {map[string]any{"name": "x", "folder": "/" + Folder + "/y"}, "itself"},
		"size":         {map[string]any{"size": -1}, "large"},
		"space":        {map[string]any{"size": int64(1) << 40}, "space"},
		"a folder":     {map[string]any{"name": "folder", "replace": true}, "a folder with this name"},
		"id":           {map[string]any{"id": "../../../12345"}, "ID"},
		"was not here": {map[string]any{"again": true}, "deleted"},
	} {
		if e := start(uploadtest.File(5), c.start).Want("error"); !strings.Contains(e.Message, c.want) {
			t.Errorf("%s: %+v", what, e)
		}
	}
	if got := files(t, drive); got != "folder" {
		t.Error(got)
	}

	// The space that others wait for counts as well
	root, err := os.OpenRoot(drive)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	free, err := filecopy.CheckFile(root, "x", 1)
	if err != nil || free < 1<<30 || free > 1<<40 {
		t.Skipf("%d bytes are free (%v)", free, err)
	}
	p := start(uploadtest.File(5), map[string]any{"id": "first-upload", "size": free - 100<<20})
	p.Want("state")
	if e := start(nil, map[string]any{"size": 200 << 20}).Want("error"); !strings.Contains(e.Message, "space") {
		t.Errorf("%+v", e)
	}
	p.Conn.Close()
	idle(t, s)
	if err := s.Delete("first-upload"); err != nil || files(t, drive) != "folder" {
		t.Errorf("%v, %s is left", err, files(t, drive))
	}
}

// TestStrangeDrive has things in the folder that no upload left there.
func TestStrangeDrive(t *testing.T) {
	t.Parallel()
	drive, host := t.TempDir(), t.TempDir()
	put := func(name, content string) {
		t.Helper()
		name = filepath.Join(drive, Folder, name)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	add := func(id, info string) {
		put(id+"/info.json", info)
		put(id+"/hashes", strings.Repeat("x", 3*32))
		put(id+"/data", "not much")
	}
	add("wrong-name", `{"name": "../../x", "size": 5}`)
	add("wrong-size", `{"name": "x", "size": -5}`)
	add("much-too-large", `{"name": "x", "size": 9000000000000000000}`)
	add("no-json-here", `hello`)
	add("wrong id", `{"name": "x", "size": 5}`)
	put("no-data-at-all/info.json", `{"name": "x", "size": 5}`)
	put("a-file-here", "")
	add("leaves-the-drive", `{"name": "x", "size": 3000000, "folder": "../../../x"}`)
	secret := filepath.Join(host, "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	links := os.Symlink(host, filepath.Join(drive, "way-out")) == nil

	s, start := openDrive(t, drive)
	if list := s.List(); len(list) != 1 || list[0].ID != "leaves-the-drive" || list[0].Have != 0 {
		t.Fatalf("%+v", list)
	}
	p := start(uploadtest.File(3000000), map[string]any{"id": "leaves-the-drive"})
	p.Want("state")
	p.SendChunks(0, p.Chunks())
	p.Finish()
	p.Want("done")
	if _, err := os.Stat(filepath.Join(drive, "x", "x")); err != nil {
		t.Error(err)
	}
	if links {
		p = start(uploadtest.File(5), map[string]any{"id": "through-a-link", "folder": "/way-out", "name": "secret", "replace": true})
		if e := p.Want("error"); e.Message == "" {
			t.Errorf("%+v", e)
		}
		if got, _ := os.ReadFile(secret); string(got) != "secret" {
			t.Errorf("the file of the host is %q", got)
		}
	}
}

func TestPace(t *testing.T) {
	t.Parallel()
	paced := make(chan int64, 100)
	s, err := Open(t.TempDir(), func(_ context.Context, n int64) error { paced <- n; return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(upload.ErrAway) })
	p := uploadtest.Open(t, uploadtest.Serve(t, s.Open("")), uploadtest.File(upload.ChunkSize+5), nil)
	p.Want("state")
	p.SendChunks(0, 2)
	p.Finish()
	p.Want("done")
	if len(paced) != 4 { // written and read
		t.Errorf("%d times", len(paced))
	}
}

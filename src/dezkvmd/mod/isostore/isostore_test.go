package isostore

import (
	"bytes"
	"encoding/binary"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
	"imuslab.com/dezkvm/dezkvmd/mod/upload/uploadtest"
	"imuslab.com/dezkvm/dezkvmd/mod/winusb"
)

// library serves uploads into a new folder.
func library(t *testing.T, dir string) (*Manager, *httptest.Server) {
	t.Helper()
	m, err := NewManager(dir, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m, uploadtest.Serve(t, m.OpenUpload("toby"))
}

// wantImage checks the file, what the list says, and that nothing is left.
func wantImage(t *testing.T, m *Manager, name string, data []byte) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(m.dir, name))
	if err != nil || !bytes.Equal(got, data) {
		t.Errorf("%s has %d bytes, want %d, or they are different (%v)", name, len(got), len(data), err)
	}
	list, _ := m.List()
	for _, e := range list {
		if e.Name == name && (e.SHA256 != uploadtest.Sum(data) || e.User != "toby" || e.Size != int64(len(data))) {
			t.Errorf("%+v", e)
		}
	}
	left, _ := os.ReadDir(filepath.Join(m.dir, uploadsFolder))
	if len(left) != 0 || len(m.Uploads()) != 0 {
		t.Errorf("%v is left of the uploads", left)
	}
}

func waitIdle(t *testing.T, m *Manager) upload.Unfinished {
	t.Helper()
	for range 500 {
		if list := m.Uploads(); len(list) == 1 && !list[0].Active {
			return list[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%+v", m.Uploads())
	return upload.Unfinished{}
}

func TestUpload(t *testing.T) {
	t.Parallel()
	for _, size := range []int{1, upload.ChunkSize, 20*upload.ChunkSize + 12345} {
		m, srv := library(t, t.TempDir())
		p := uploadtest.Open(t, srv, uploadtest.File(size), nil)
		if s := p.Want("state"); s.Have != 0 || s.Chunk != upload.ChunkSize || s.ID != uploadtest.ID {
			t.Fatalf("%+v", s)
		}
		if list, _ := m.List(); len(list) != 0 {
			t.Error("an image that is not complete is listed")
		}
		p.SendChunks(0, p.Chunks())
		p.WaitWritten(p.Chunks())
		if have := m.Uploads()[0].Have; have != int64(size) {
			t.Errorf("%d of %d bytes are listed", have, size)
		}
		p.Finish()
		if d := p.Want("done"); d.Name != "debian.iso" || d.SHA256 != uploadtest.Sum(p.Data) {
			t.Errorf("%+v", d)
		}
		wantImage(t, m, "debian.iso", p.Data)

		// A page that did not hear about it asks again
		if d := uploadtest.Open(t, srv, p.Data, map[string]any{"again": true}).Want("done"); d.Name != "debian.iso" {
			t.Errorf("%+v", d)
		}
	}
}

// TestGoOn loses the connection, then restarts the host.
func TestGoOn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, srv := library(t, dir)
	data := uploadtest.File(30*upload.ChunkSize + 5)
	p := uploadtest.Open(t, srv, data, nil)
	p.Want("state")
	p.SendChunks(0, 12)
	p.WaitWritten(12)
	p.Conn.Close()
	if u := waitIdle(t, m); u.Have != 12*upload.ChunkSize || u.User != "toby" || u.Name != "debian.iso" {
		t.Errorf("%+v", u)
	}

	p = uploadtest.Open(t, srv, data, map[string]any{"again": true})
	if s := p.Want("state"); s.Have != 12 || !bytes.Equal(s.Hashes, p.Hashes(12)) {
		t.Fatalf("%d chunks, %d bytes of hashes", s.Have, len(s.Hashes))
	}
	p.SendChunks(12, 20)
	p.Conn.Close() // these were not confirmed, but most have arrived
	have := waitIdle(t, m).Have / upload.ChunkSize

	m, srv = library(t, dir)
	p = uploadtest.Open(t, srv, data, map[string]any{"again": true})
	s := p.Want("state")
	if int64(s.Have) != have || !bytes.Equal(s.Hashes, p.Hashes(s.Have)) {
		t.Fatalf("%d chunks after the restart, want %d", s.Have, have)
	}
	p.Send(map[string]any{"type": "begin", "from": 10}) // the page found a difference
	p.SendChunks(10, p.Chunks())
	p.Finish()
	p.Want("done")
	wantImage(t, m, "debian.iso", data)
}

func TestDamaged(t *testing.T) {
	t.Parallel()
	m, srv := library(t, t.TempDir())
	p := uploadtest.Open(t, srv, uploadtest.File(12*upload.ChunkSize), nil)
	p.Want("state")
	p.SendChunks(0, 3)
	raw := append(binary.BigEndian.AppendUint32(nil, 3), make([]byte, 32)...)
	_ = p.Conn.WriteMessage(websocket.BinaryMessage, append(raw, p.Chunk(3)...))
	if e := p.Want("error"); e.Code != "again" {
		t.Errorf("%+v", e)
	}
	waitIdle(t, m)

	p = uploadtest.Open(t, srv, p.Data, map[string]any{"again": true})
	if s := p.Want("state"); s.Have != 3 {
		t.Fatalf("%+v", s)
	}
	p.SendChunks(3, 12)
	p.WaitWritten(12)
	damage := func(at int64) {
		f, err := os.OpenFile(filepath.Join(m.dir, uploadsFolder, uploadtest.ID, "data"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteAt([]byte("this is not what was sent"), at); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{7, 9, 2} { // the disk changes something three times
		damage(int64(n)*upload.ChunkSize + 999)
		p.Finish()
		if s := p.Want("state"); s.Have != n {
			t.Fatalf("%d chunks are good, want %d", s.Have, n)
		}
		p.SendChunks(n, 12)
		p.WaitWritten(12)
	}
	p.Finish()
	if d := p.Want("done"); d.SHA256 != uploadtest.Sum(p.Data) {
		t.Errorf("%+v", d)
	}
	wantImage(t, m, "debian.iso", p.Data)
}

func TestTakeOverAndDelete(t *testing.T) {
	t.Parallel()
	m, srv := library(t, t.TempDir())
	first := uploadtest.Open(t, srv, uploadtest.File(9*upload.ChunkSize), nil)
	first.Want("state")
	first.SendChunks(0, 4)
	first.WaitWritten(4)
	second := uploadtest.Open(t, srv, first.Data, map[string]any{"again": true})
	if e := first.Want("error"); e.Code != "moved" {
		t.Errorf("%+v", e)
	}
	if s := second.Want("state"); s.Have != 4 {
		t.Errorf("%+v", s)
	}
	second.SendChunks(4, 6)
	if err := m.DeleteUpload(uploadtest.ID); err != nil {
		t.Fatal(err)
	}
	if e := second.Want("error"); e.Code != "gone" {
		t.Errorf("%+v", e)
	}
	if left, _ := os.ReadDir(filepath.Join(m.dir, uploadsFolder)); len(left) != 0 || m.DeleteUpload(uploadtest.ID) == nil {
		t.Errorf("%v is left", left)
	}
	if e := uploadtest.Open(t, srv, first.Data, map[string]any{"again": true}).Want("error"); e.Code != "gone" {
		t.Errorf("%+v", e)
	}
}

func TestRefused(t *testing.T) {
	t.Parallel()
	m, srv := library(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(m.dir, "there.iso"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		start map[string]any
		want  string
	}{
		"path":     {map[string]any{"name": "../x.iso"}, "invalid"},
		"hidden":   {map[string]any{"name": ".info.iso"}, "invalid"},
		"type":     {map[string]any{"name": "x.exe"}, "only"},
		"empty":    {map[string]any{"size": 0}, "empty"},
		"too big":  {map[string]any{"size": int64(1) << 39}, "space"},
		"id":       {map[string]any{"id": "../../12345"}, "ID"},
		"exists":   {map[string]any{"name": "there.iso"}, "already exists"},
		"no start": {map[string]any{"again": true}, "deleted"},
	} {
		if e := uploadtest.Open(t, srv, uploadtest.File(5), c.start).Want("error"); !strings.Contains(e.Message, c.want) {
			t.Errorf("%s: %+v", name, e)
		}
	}
	if left, _ := os.ReadDir(filepath.Join(m.dir, uploadsFolder)); len(left) != 0 {
		t.Errorf("%v is left", left)
	}

	p := uploadtest.Open(t, srv, uploadtest.File(5), nil)
	p.Want("state")
	if e := uploadtest.Open(t, srv, uploadtest.File(6), map[string]any{"again": true}).Want("error"); !strings.Contains(e.Message, "size") {
		t.Errorf("another file: %+v", e)
	}
	p.SendChunks(0, 1)
	p.Send(map[string]any{"type": "finish", "hash": "wrong"})
	if e := p.Want("error"); !strings.Contains(e.Message, "not the same") {
		t.Errorf("wrong hash: %+v", e)
	}
	waitIdle(t, m)
	long := uploadtest.Open(t, srv, uploadtest.File(5), map[string]any{"id": "another-upload"})
	long.Want("state")
	long.Data = uploadtest.File(6)
	long.SendChunks(0, 1)
	if e := long.Want("error"); !strings.Contains(e.Message, "size") {
		t.Errorf("more than announced: %+v", e)
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	m, srv := library(t, t.TempDir())
	put := func(id, name string, data []byte, replace bool) string {
		p := uploadtest.Open(t, srv, data, map[string]any{"id": id, "name": name, "replace": replace})
		p.Want("state")
		p.SendChunks(0, p.Chunks())
		if id == "upload-two" { // somebody else was faster
			if err := os.WriteFile(filepath.Join(m.dir, name), []byte("other"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		p.Finish()
		return p.Want("done").Name
	}
	if name := put("upload-one", "a.iso", uploadtest.File(100), false); name != "a.iso" {
		t.Error(name)
	}
	if name := put("upload-two", "b.iso", uploadtest.File(200), false); name != "b (2).iso" {
		t.Error(name)
	}
	if name := put("upload-three", "a.iso", uploadtest.File(300), true); name != "a.iso" {
		t.Error(name)
	}
	wantImage(t, m, "a.iso", uploadtest.File(300))

	if m.Rename("a.iso", "b.iso") == nil || m.Rename("a.iso", "../c.iso") == nil || m.Rename("no.iso", "c.iso") == nil {
		t.Error("a wrong name was accepted")
	}
	if err := m.Rename("a.iso", "c.iso"); err != nil {
		t.Fatal(err)
	}
	m, _ = library(t, m.dir) // what is known about the images survives a restart
	wantImage(t, m, "c.iso", uploadtest.File(300))
	if err := m.Delete("c.iso"); err != nil {
		t.Fatal(err)
	}
	// Another file with the same name must not get the old hash
	if err := os.WriteFile(filepath.Join(m.dir, "b (2).iso"), uploadtest.File(201), 0644); err != nil {
		t.Fatal(err)
	}
	list, _ := m.List()
	if len(list) != 2 || list[0].SHA256 != "" || list[1].Name != "b.iso" || len(m.info) != 2 || list[0].Kind != winusb.Raw {
		t.Errorf("%+v %+v", list, m.info)
	}
	// One that somebody took away is forgotten when a new one comes
	if err := os.Rename(filepath.Join(m.dir, "b.iso"), filepath.Join(m.dir, "d.iso")); err != nil {
		t.Fatal(err)
	}
	if list, _ := m.List(); len(list) != 2 || len(m.info) != 2 || m.info["d.iso"].Kind != winusb.Raw {
		t.Errorf("%+v %+v", list, m.info)
	}
}

func TestOldUploads(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, srv := library(t, dir)
	p := uploadtest.Open(t, srv, uploadtest.File(5*upload.ChunkSize), nil)
	p.Want("state")
	p.SendChunks(0, 2)
	p.WaitWritten(2)
	p.Conn.Close()
	waitIdle(t, m)
	broken := filepath.Join(dir, uploadsFolder, "broken-upload")
	if err := os.Mkdir(broken, 0755); err != nil {
		t.Fatal(err)
	}
	set := func(days int) int {
		old := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		if err := os.Chtimes(filepath.Join(dir, uploadsFolder, uploadtest.ID, "hashes"), old, old); err != nil {
			t.Fatal(err)
		}
		m, _ := library(t, dir)
		return len(m.Uploads())
	}
	if n := set(6); n != 1 {
		t.Errorf("%d uploads after 6 days", n)
	}
	if n := set(8); n != 0 {
		t.Errorf("%d uploads after 8 days", n)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, uploadsFolder)); len(left) != 0 {
		t.Errorf("%v is left", left)
	}
}

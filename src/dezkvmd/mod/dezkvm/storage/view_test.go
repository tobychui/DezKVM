package storage

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Films are asked for in parts, and texts too.
func TestViewParts(t *testing.T) {
	dir := t.TempDir()
	film := make([]byte, 3*readAhead+1234)
	for i := range film {
		film[i] = byte(i * 7 >> 3)
	}
	name := filepath.Join(dir, "film.mp4")
	if err := errors.Join(os.WriteFile(name, film, 0600), os.WriteFile(filepath.Join(dir, "empty"), nil, 0600)); err != nil {
		t.Fatal(err)
	}
	get := func(name string, header ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/", nil)
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		rec := httptest.NewRecorder()
		if err := ViewFile(dir, name, rec, r); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	for _, c := range []struct {
		ask      string
		from, to int
	}{
		{"bytes=0-", 0, len(film)}, {"bytes=0-99", 0, 100}, {"bytes=600000-", 600000, len(film)},
		{"bytes=524280-524299", 524280, 524300}, {"bytes=-10", len(film) - 10, len(film)},
	} {
		if rec := get("film.mp4", "Range", c.ask); rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), film[c.from:c.to]) {
			t.Errorf("%s: %d, %d bytes", c.ask, rec.Code, rec.Body.Len())
		}
	}
	whole := get("film.mp4")
	if whole.Code != http.StatusOK || !bytes.Equal(whole.Body.Bytes(), film) {
		t.Errorf("the whole film: %d, %d bytes", whole.Code, whole.Body.Len())
	}
	if rec := get("empty", "Range", "bytes=0-99"); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("an empty file: %d", rec.Code)
	}

	// The browser may keep a file for as long as it is the same
	tag := whole.Header().Get("ETag")
	if rec := get("film.mp4", "If-None-Match", tag); rec.Code != http.StatusNotModified {
		t.Errorf("the same file: %d", rec.Code)
	}
	if err := os.Chtimes(name, time.Time{}, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if rec := get("film.mp4", "If-None-Match", tag); rec.Code != http.StatusOK {
		t.Errorf("a changed file: %d", rec.Code)
	}
}

// A paused film must not keep the drive busy, and nothing of another drive
// may end up in it.
func TestViewedFileIsNotKeptOpen(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "a")
	if err := os.WriteFile(name, make([]byte, 2*readAhead), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	f := &lentFile{dir: dir, name: "a", info: info}
	if n, err := io.ReadFull(f, make([]byte, 1000)); n != 1000 || err != nil {
		t.Fatal(n, err)
	}
	if open, err := filepath.Glob("/proc/self/fd/*"); err == nil {
		for _, fd := range open {
			if to, _ := os.Readlink(fd); to == name {
				t.Error("the file is still open")
			}
		}
	}
	if err := os.WriteFile(name, make([]byte, 3*readAhead), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := io.Copy(io.Discard, f); n != readAhead-1000 || !errors.Is(err, errFileChanged) {
		t.Errorf("read %d bytes of another file: %v", n, err)
	}
}

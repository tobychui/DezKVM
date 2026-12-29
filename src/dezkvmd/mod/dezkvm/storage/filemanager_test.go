package storage

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"imuslab.com/dezkvm/dezkvmd/mod/driveupload"
)

// A web page on the USB drive must not run inside the DezKVM page.
func TestFilesNeverOpenAsWebPages(t *testing.T) {
	dir := t.TempDir()
	page := []byte("<html><script>alert(1)</script></html>")
	const data = "application/octet-stream"
	for name, kind := range map[string]string{
		"a.html": data, "a.xhtml": data, "a.js": data, "noextension": data, "ä b.html": data, "a.xml": data, "a.txt": data,
		"a.svg": "image/svg+xml", "a.png": "image/png", "a.pdf": "application/pdf", "A.JPG": "image/jpeg", "a.mov": "video/mp4",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), page, 0600); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		if err := ViewFile(dir, name, rec, httptest.NewRequest("GET", "/", nil)); err != nil {
			t.Fatal(err)
		}
		header := rec.Header()
		opens := kind != data && name != "a.svg"
		if got := strings.HasPrefix(header.Get("Content-Disposition"), "inline"); got != opens {
			t.Errorf("%s: %q", name, header.Get("Content-Disposition"))
		}
		if header.Get("Content-Type") != kind || rec.Body.String() != string(page) {
			t.Errorf("%s: type %q, %d bytes", name, header.Get("Content-Type"), rec.Body.Len())
		}
		if policy := header.Get("Content-Security-Policy"); name != "a.pdf" && !strings.HasPrefix(policy, "sandbox; default-src 'none';") {
			t.Errorf("%s: policy %q", name, policy)
		}

		rec = httptest.NewRecorder()
		if err := ServeFile(dir, name, rec, httptest.NewRequest("GET", "/", nil)); err != nil {
			t.Fatal(err)
		}
		if header := rec.Header(); !strings.HasPrefix(header.Get("Content-Disposition"), "attachment") || header.Get("Content-Type") != data ||
			rec.Body.String() != string(page) {
			t.Errorf("saving %s: %v", name, header)
		}
	}
}

// A drive with symbolic links must not give access to the files of this host.
func TestLinksStayOnTheDrive(t *testing.T) {
	host, drive := t.TempDir(), t.TempDir()
	secret := filepath.Join(host, "shadow")
	if err := os.WriteFile(secret, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{"file": secret, "folder": host} {
		if err := os.Symlink(to, filepath.Join(drive, link)); err != nil {
			t.Skip(err)
		}
	}
	if err := os.WriteFile(filepath.Join(drive, "mine"), []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file", "folder/shadow", "../" + filepath.Base(host) + "/shadow"} {
		rec := httptest.NewRecorder()
		if err := ServeFile(drive, name, rec, httptest.NewRequest("GET", "/", nil)); err == nil || rec.Body.Len() > 0 {
			t.Errorf("%s was sent", name)
		}
		if err := ViewFile(drive, name, rec, httptest.NewRequest("GET", "/", nil)); err == nil || rec.Body.Len() > 0 {
			t.Errorf("%s was shown", name)
		}
		if p, err := FilePath(drive, name); err == nil {
			t.Errorf("%s: %s", name, p)
		}
	}
	for what, err := range map[string]error{
		"create": CreateFile(drive, "folder/new"),
		"mkdir":  CreateDir(drive, "folder/new"),
		"move":   Move(drive, "mine", "folder/new"),
		"delete": Delete(drive, "folder/shadow"),
		"all":    Delete(drive, "/"),
	} {
		if err == nil {
			t.Errorf("%s was possible", what)
		}
	}
	if list, err := ListDir(drive, "folder"); err == nil {
		t.Errorf("the folder of the host was listed: %v", list)
	}
	if err := Delete(drive, "folder"); err != nil { // the link itself
		t.Error(err)
	}
	if entries, _ := os.ReadDir(host); len(entries) != 1 {
		t.Errorf("the host has %v now", entries)
	}
}

func TestFileManager(t *testing.T) {
	drive := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(CreateDir(drive, "/a/b"))
	must(CreateFile(drive, "a/empty"))
	must(os.WriteFile(filepath.Join(drive, "a", "b", "up.txt"), []byte("two"), 0600))
	must(CreateDir(drive, driveupload.Folder))
	must(Rename(drive, "a/empty", "full"))
	must(Move(drive, "a/b/up.txt", "c/up.txt"))
	for what, err := range map[string]error{
		"create over a file": CreateFile(drive, "c/up.txt"),
		"rename over a file": Rename(drive, "a/full", "b"),
		"move over a file":   Move(drive, "a/full", "c/up.txt"),
		"slash in the name":  Rename(drive, "a/full", "../x"),
	} {
		if err == nil {
			t.Errorf("%s was possible", what)
		}
	}
	list, err := ListDir(drive, "c")
	must(err)
	if len(list) != 1 || list[0].Name != "up.txt" || list[0].Size != 3 {
		t.Errorf("%+v", list)
	}
	must(Delete(drive, "a"))
	if list, _ = ListDir(drive, "/"); len(list) != 1 { // without the unfinished uploads
		t.Errorf("%+v", list)
	}
}

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/machine"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

const testPassword = "correct horse" // of loggedIn

// tree writes files and returns a function that lists what is there now.
func tree(t *testing.T, files ...string) (dir string, list func() []string) {
	t.Helper()
	dir = t.TempDir()
	for _, name := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, func() []string {
		found := []string{}
		filepath.WalkDir(dir, func(path string, _ os.DirEntry, _ error) error {
			if name, _ := filepath.Rel(dir, path); name != "." {
				found = append(found, filepath.ToSlash(name))
			}
			return nil
		})
		return found
	}
}

func TestFactoryResetDeletes(t *testing.T) {
	config := []string{"cert.pem", "dezkvm.db", "instances/old.json", "key.pem", "machine.json", "machine.json.new"}
	images := []string{".info.json", ".uploads/one/data", "debian.iso", "disk.IMG", "notes.txt", "own/keep.iso"}
	for _, test := range []struct {
		reset factoryReset
		left  []string // of the images
	}{
		{factoryReset{}, []string{".info.json", "debian.iso", "disk.IMG", "notes.txt", "own", "own/keep.iso"}},
		{factoryReset{Images: true, ShutDown: true}, []string{"notes.txt", "own", "own/keep.iso"}},
	} {
		configDir, inConfig := tree(t, config...)
		imageDir, inImages := tree(t, images...)
		previewDir, inPreviews := tree(t, "disk/a.jpg", "b.jpg")
		info := filepath.Join(imageDir, ".info.json")
		if err := os.WriteFile(info, []byte(`{"debian.iso": {"size": 2, "sha256": "ab", "user": "toby"}}`), 0600); err != nil {
			t.Fatal(err)
		}

		// Nothing happens without the note
		before := inConfig()
		if off, err := finishFactoryReset(configDir, imageDir, previewDir); off || err != nil || !slices.Equal(before, inConfig()) || len(inPreviews()) != 3 {
			t.Fatalf("without a note: %v, %v, %v", off, err, inConfig())
		}

		if err := leaveResetNote(configDir, test.reset); err != nil {
			t.Fatal(err)
		}
		off, err := finishFactoryReset(configDir, imageDir, previewDir)
		if off != test.reset.ShutDown || err != nil {
			t.Errorf("%+v: shut down %v, %v", test.reset, off, err)
		}
		if got := inConfig(); !slices.Equal(got, []string{"machine.json"}) {
			t.Errorf("%+v: left in config: %v", test.reset, got)
		}
		if got := inPreviews(); len(got) != 0 {
			t.Errorf("%+v: left of the previews: %v", test.reset, got)
		}
		if got := inImages(); !slices.Equal(got, test.left) {
			t.Errorf("%+v: left of the images: %v, want %v", test.reset, got, test.left)
		}
		if raw, _ := os.ReadFile(info); strings.Contains(string(raw), "toby") || !test.reset.Images && !strings.Contains(string(raw), `"ab"`) {
			t.Errorf("%+v: known about the images: %s", test.reset, raw)
		}
	}
}

func TestDamagedResetNote(t *testing.T) {
	dir, inConfig := tree(t, "dezkvm.db", resetNoteName)
	if err := os.WriteFile(filepath.Join(dir, resetNoteName), []byte(`{"ima`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := finishFactoryReset(dir, dir, dir); err == nil {
		t.Error("no word about it")
	}
	if got := inConfig(); !slices.Equal(got, []string{"dezkvm.db"}) {
		t.Errorf("left: %v", got)
	}
	// Folders that are not there are no problem
	if err := leaveResetNote(dir, factoryReset{Images: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := finishFactoryReset(dir, dir+"/no", dir+"/neither"); err != nil || len(inConfig()) != 0 {
		t.Errorf("%v, left: %v", err, inConfig())
	}
}

// TestFactoryResetRequest checks what the page has to send. It works in a
// folder of its own, because the note is written into ./config.
func TestFactoryResetRequest(t *testing.T) {
	srv := testHost(t)
	b, _ := loggedIn(t, srv)
	t.Chdir(t.TempDir())
	if err := os.Mkdir("config", 0700); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(CONFIG_PATH, resetNoteName)
	const url = "/api/v1/developer/factory-reset"
	refused := func(why string) {
		t.Helper()
		if _, err := os.Stat(note); err == nil {
			t.Errorf("%s: the reset was started", why)
		}
	}

	newBrowser(t, srv).want(http.StatusUnauthorized, "POST", url, `{"password":"`+testPassword+`","confirm":"RESET"}`)
	refused("nobody is logged in")
	b.want(http.StatusBadRequest, "POST", url, `{"password":"`+testPassword+`"}`)
	refused("without the word")
	b.want(http.StatusForbidden, "POST", url, `{"password":"wrong","confirm":"RESET"}`)
	refused("wrong password")

	work := make(chan struct{})
	job := jobManager.Start(jobs.Options{Title: "debian.iso"}, func(context.Context, *jobs.Job) error { <-work; return nil })
	if text := b.want(http.StatusConflict, "POST", url, `{"password":"`+testPassword+`","confirm":"RESET"}`); !strings.Contains(text, "debian.iso") {
		t.Error(text)
	}
	refused("a job is running")
	close(work)
	_ = job.Wait()

	var answer struct{ Port int }
	text := b.want(http.StatusOK, "POST", url, `{"password":"`+testPassword+`","confirm":"RESET","images":true}`)
	if json.Unmarshal([]byte(text), &answer) != nil || answer.Port != settings.DefaultPort {
		t.Error(text)
	}
	if raw, err := os.ReadFile(note); err != nil || string(raw) != `{"images":true,"shut_down":false}` {
		t.Errorf("the note: %s, %v", raw, err)
	}
	select {
	case <-restart:
	case <-time.After(5 * answerTime):
		t.Error("the service does not end")
	}
}

func TestMachineRequest(t *testing.T) {
	srv := testHost(t)
	b, _ := loggedIn(t, srv)
	const url = "/api/v1/developer/machine"
	type answer struct {
		Defaults machine.Defaults
		BuiltIn  machine.Defaults `json:"built_in"`
		Stored   bool
		Problem  string
	}
	ask := func(method, body string) (a answer) {
		t.Helper()
		if err := json.Unmarshal([]byte(b.want(http.StatusOK, method, url, body)), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	if _, err := settingsStore.UpdatePort("one", func(p *settings.Port) { p.Video.Stream = machine.MJPEG }); err != nil {
		t.Fatal(err)
	}

	newBrowser(t, srv).want(http.StatusUnauthorized, "GET", url, "")
	if a := ask("GET", ""); a.Stored || a.Defaults != machine.BuiltIn() || a.BuiltIn != machine.BuiltIn() {
		t.Errorf("%+v", a)
	}
	b.want(http.StatusBadRequest, "POST", url, `{"fps":0}`)
	want := machine.BuiltIn()
	want.Width, want.Height, want.FPS, want.Stream = 1280, 720, 20, machine.WebRTC
	if a := ask("POST", `{"width":1280,"height":720,"fps":20,"stream":"webrtc"}`); !a.Stored || a.Defaults != want {
		t.Errorf("%+v", a)
	}
	if p, _ := settingsStore.Port("one"); p.Video.Stream != machine.MJPEG {
		t.Error("the port lost its own setting")
	}
	if a := ask("POST", `{"everywhere":true}`); a.Defaults != want {
		t.Errorf("%+v", a)
	}
	if p, _ := settingsStore.Port("one"); p.Video != (settings.VideoChoice{}) {
		t.Errorf("the port still has %+v", p.Video)
	}
	if strings.Contains(b.want(http.StatusOK, "GET", "/api/v1/settings/backup", ""), "1280") {
		t.Error("the defaults of the machine are in the backup")
	}
	if a := ask("POST", `{"built_in":true}`); a.Stored || a.Defaults != machine.BuiltIn() {
		t.Errorf("%+v", a)
	}
}

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/isostore"
)

func testLibrary(t *testing.T) *httptest.Server {
	srv := testHost(t)
	var err error
	if isoManager, err = isostore.NewManager(t.TempDir(), libraryChanged); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(isoManager.Close)
	return srv
}

func (b *browser) upload(path string, start map[string]any) (*websocket.Conn, int) {
	b.t.Helper()
	dialer := websocket.Dialer{TLSClientConfig: b.srv.Client().Transport.(*http.Transport).TLSClientConfig, Jar: b.Jar}
	conn, resp, err := dialer.Dial("wss"+strings.TrimPrefix(b.srv.URL, "https")+path, nil)
	if err != nil {
		if resp == nil {
			b.t.Fatal(err)
		}
		return nil, resp.StatusCode
	}
	b.t.Cleanup(func() { conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_ = conn.WriteJSON(start)
	return conn, resp.StatusCode
}

const libraryUpload = "/api/v1/iso/upload"

func TestImageUpload(t *testing.T) {
	srv := testLibrary(t)
	b, _ := loggedIn(t, srv)
	heard := eventHub.Subscribe()
	defer heard.Close()
	start := map[string]any{"type": "start", "id": "the-upload-id", "name": "x.iso", "size": 5}
	conn, _ := b.upload(libraryUpload, start)
	var answer struct{ Type, Name, SHA256, Message string }
	want := func(kind string) {
		t.Helper()
		if err := conn.ReadJSON(&answer); err != nil || answer.Type != kind {
			t.Fatalf("%+v, %v, want %s", answer, err, kind)
		}
	}
	want("state")
	if text := b.want(http.StatusOK, "GET", "/api/v1/iso/list", ""); !strings.Contains(text, `"active":true`) || !strings.Contains(text, `"isos":[]`) {
		t.Error(text)
	}
	sum := sha256.Sum256([]byte("hello"))
	_ = conn.WriteMessage(websocket.BinaryMessage, append(append([]byte{0, 0, 0, 0}, sum[:]...), "hello"...))
	want("written")
	all := sha256.Sum256(sum[:])
	_ = conn.WriteJSON(map[string]any{"type": "finish", "hash": hex.EncodeToString(all[:])})
	for answer.Type != "done" {
		if err := conn.ReadJSON(&answer); err != nil {
			t.Fatal(err)
		}
	}
	if answer.Name != "x.iso" || answer.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("%+v", answer)
	}
	if text := b.want(http.StatusOK, "GET", "/api/v1/iso/list", ""); !strings.Contains(text, answer.SHA256) || !strings.Contains(text, `"user":"toby"`) {
		t.Error(text)
	}
	if text := b.want(http.StatusOK, "GET", "/api/v1/activity", ""); !strings.Contains(text, "Added the image x.iso") {
		t.Error(text)
	}
	found := false
	for !found {
		select {
		case e := <-heard.C:
			found = e.Type == "library" && e.Data == nil
		case <-time.After(5 * time.Second):
			t.Fatal("nobody was told about the new image")
		}
	}
	b.want(http.StatusNotFound, "DELETE", "/api/v1/iso/uploads/the-upload-id", "")
}

// TestUploadEndsWithLogin checks who may upload, and that it stops when the
// permission is gone.
func TestUploadEndsWithLogin(t *testing.T) {
	srv := testLibrary(t)
	if _, status := newBrowser(t, srv).upload(libraryUpload, nil); status != http.StatusUnauthorized {
		t.Errorf("nobody: status %d", status)
	}
	admin, _ := loggedIn(t, srv)
	if _, err := authManager.AddUser(auth.Account{Name: "fay", Password: "correct horse", Role: auth.RoleOperator, Ports: map[string][]auth.Permission{"a": {auth.See, auth.Files}}}); err != nil {
		t.Fatal(err)
	}
	fay := loggedInAs(t, srv, "fay", "correct horse")
	for _, path := range []string{libraryUpload, "/api/v1/storage/a/isowrite/upload"} {
		if _, status := fay.upload(path, nil); status != http.StatusForbidden {
			t.Errorf("%s: status %d without the permission", path, status)
		}
	}
	conn, _ := admin.upload(libraryUpload, map[string]any{"type": "start", "id": "the-upload-id", "name": "x.iso", "size": 5})
	var answer map[string]any
	if err := conn.ReadJSON(&answer); err != nil || answer["type"] != "state" {
		t.Fatalf("%v, %v", answer, err)
	}
	admin.want(http.StatusOK, "POST", "/api/v1/logout", "")
	if err := conn.ReadJSON(&answer); !websocket.IsCloseError(err, closeCodeLoggedOut) {
		t.Errorf("%v after the logout: %v", answer, err)
	}
	conn, _ = loggedInAs(t, srv, "toby", "correct horse").upload("/api/v1/storage/unknown/isowrite/upload", map[string]any{"type": "start", "id": "x", "name": "x.iso", "size": 5})
	if err := conn.ReadJSON(&answer); err != nil || answer["type"] != "error" {
		t.Errorf("unknown port: %v, %v", answer, err)
	}
}

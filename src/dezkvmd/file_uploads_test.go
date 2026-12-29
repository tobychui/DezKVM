package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
)

// This needs the ports of the stand-in for mod/dezkvm, whose drives are
// folders.
func TestFileUploads(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("drives/1", 0755); err != nil {
		t.Fatal(err)
	}
	srv := testHost(t)
	port := ""
	for _, v := range dezkvmManager.Views() {
		if v.StorageBrowsable && port == "" {
			port = v.UUID
		}
	}
	if port == "" {
		t.Skip("there is no port with a drive")
	}
	unit, _ := dezkvmManager.GetInstanceByUUID(port)
	noteAfter = 50 * time.Millisecond
	b, _ := loggedIn(t, srv)
	path := "/api/v1/storage/" + port + "/upload"
	send := func(id, name string, finish bool) {
		t.Helper()
		conn, _ := b.upload(path, map[string]any{"type": "start", "id": id, "name": name, "size": 5, "folder": "/"})
		var answer struct{ Type, Name, Message string }
		if err := conn.ReadJSON(&answer); err != nil || answer.Type != "state" {
			t.Fatalf("%+v, %v", answer, err)
		}
		if !finish {
			conn.Close()
			return
		}
		sum := sha256.Sum256([]byte("hello"))
		_ = conn.WriteMessage(websocket.BinaryMessage, append(append([]byte{0, 0, 0, 0}, sum[:]...), "hello"...))
		all := sha256.Sum256(sum[:])
		_ = conn.WriteJSON(map[string]any{"type": "finish", "hash": hex.EncodeToString(all[:])})
		for answer.Type != "done" {
			if err := conn.ReadJSON(&answer); err != nil || answer.Type == "error" {
				t.Fatalf("%+v, %v", answer, err)
			}
		}
	}
	send("the-first-upload", "one.txt", true)
	send("the-second-upload", "two.txt", true)
	send("the-third-upload", "three.txt", false)
	if text := b.want(http.StatusOK, "GET", path+"s", ""); !strings.Contains(text, "three.txt") || strings.Contains(text, "one.txt") {
		t.Error(text)
	}
	b.want(http.StatusNoContent, "DELETE", path+"s/the-third-upload", "")
	b.want(http.StatusNotFound, "DELETE", path+"s/the-third-upload", "")
	b.want(http.StatusNotFound, "GET", "/api/v1/storage/unknown/uploads", "")

	// The browser asks for a film in many parts, which are one line in the list
	for _, name := range []string{"a", "a", "b", "a"} {
		b.want(http.StatusNotFound, "GET", "/api/v1/storage/unknown/view?path=/"+name+".mp4", "")
	}
	if list := b.want(http.StatusOK, "GET", "/api/v1/activity", ""); strings.Count(list, `"Opened /a.mp4"`) != 1 || strings.Count(list, `"Opened /b.mp4"`) != 1 {
		t.Errorf("the activity list: %s", list)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		text := b.want(http.StatusOK, "GET", "/api/v1/activity", "")
		if strings.Contains(text, "Uploaded one.txt and 1 more to the USB drive") {
			break
		}
		if time.Now().After(end) {
			t.Fatal(text)
		}
	}

	if _, err := authManager.AddUser(auth.Account{Name: "ina", Password: "correct horse", Role: auth.RoleOperator, Ports: map[string][]auth.Permission{port: {auth.See, auth.Power}}}); err != nil {
		t.Fatal(err)
	}
	ina := loggedInAs(t, srv, "ina", "correct horse")
	if _, status := ina.upload(path, nil); status != http.StatusForbidden {
		t.Errorf("status %d without the permission", status)
	}
	ina.want(http.StatusForbidden, "GET", path+"s", "")
	if err := unit.UnmountMassStorage(); err != nil {
		t.Error(err)
	}
	if text := b.want(http.StatusOK, "GET", path+"s", ""); !strings.Contains(text, `"uploads":[]`) {
		t.Error(text)
	}
}

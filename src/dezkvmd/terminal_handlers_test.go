package main

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/terminal"
)

// dial opens the terminal's websocket with the cookies of the browser.
func (b *browser) dial(origin string) (*websocket.Conn, *http.Response, error) {
	dialer := websocket.Dialer{TLSClientConfig: b.srv.Client().Transport.(*http.Transport).TLSClientConfig, Jar: b.Jar}
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	// The jar only has cookies for https
	conn, resp, err := dialer.Dial("wss"+strings.TrimPrefix(b.srv.URL, "https")+"/api/v1/terminal", header)
	if conn != nil {
		b.t.Cleanup(func() { conn.Close() })
	}
	return conn, resp, err
}

func TestTerminalNeedsPermission(t *testing.T) {
	srv := testHost(t)
	if _, err := authManager.SetPassword("toby", "correct horse"); err != nil {
		t.Fatal(err)
	}
	b := newBrowser(t, srv)
	paths := []string{"/api/v1/terminal", "/api/v1/terminal/users", "/api/v1/terminal/key", "/api/v1/terminal/servers"}
	for _, path := range paths {
		b.want(http.StatusUnauthorized, "GET", path, "")
	}
	b.want(http.StatusUnauthorized, "DELETE", "/api/v1/terminal/servers/a:22", "")
	if _, resp, err := b.dial(srv.URL); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("terminal without a login")
	}
	b.want(http.StatusOK, "POST", "/api/v1/login", `{"username":"toby","password":"correct horse"}`)
	for _, path := range paths[1:] {
		b.want(http.StatusOK, "GET", path, "")
	}
	if text := b.want(http.StatusOK, "GET", "/api/v1/terminal/key", ""); !strings.Contains(text, "ssh-ed25519 ") || strings.Contains(text, "PRIVATE") {
		t.Fatalf("key: %s", text)
	}
	b.want(http.StatusNotFound, "DELETE", "/api/v1/terminal/servers/a:22", "")
	if _, resp, err := b.dial("https://evil.example"); err == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatal("another web site opened a terminal")
	}

	// Operators need the permission, and never forget servers
	for name, may := range map[string]bool{"anna": true, "otto": false} {
		addOperator(t, name, may)
		o := newBrowser(t, srv)
		o.want(http.StatusOK, "POST", "/api/v1/login", `{"username":"`+name+`","password":"correct horse"}`)
		status := http.StatusForbidden
		if may {
			status = http.StatusOK
		}
		o.want(status, "GET", "/api/v1/terminal/servers", "")
		o.want(http.StatusForbidden, "DELETE", "/api/v1/terminal/servers/a:22", "")
		o.want(http.StatusForbidden, "POST", "/api/v1/terminal/servers/a:22", `{"old_algorithms":true}`)
		if _, _, err := o.dial(srv.URL); (err == nil) != may {
			t.Errorf("%s: terminal %v", name, err)
		}
	}
}

// addOperator stores an operator with the password of the admin.
func addOperator(t *testing.T, name string, terminal bool) {
	t.Helper()
	users, err := systemDB.Export([]string{auth.UserBucket})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range users[auth.UserBucket] {
		var u auth.User
		if err := json.Unmarshal(raw, &u); err != nil {
			t.Fatal(err)
		}
		if u.Role != auth.RoleAdmin {
			continue
		}
		u.ID, u.Name, u.Role, u.Terminal = name, name, auth.RoleOperator, terminal
		if err := systemDB.Put(auth.UserBucket, name, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := authManager.Reload(); err != nil {
		t.Fatal(err)
	}
}

// Logging out has to end the terminal, not only the next request.
func TestLogoutEndsTerminal(t *testing.T) {
	srv := testHost(t)
	if _, err := authManager.SetPassword("toby", "correct horse"); err != nil {
		t.Fatal(err)
	}
	b := newBrowser(t, srv)
	b.want(http.StatusOK, "POST", "/api/v1/login", `{"username":"toby","password":"correct horse"}`)

	// A server that accepts connections and says nothing keeps it waiting
	conn, _, err := b.dial(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	silent := silentServer(t)
	if err := conn.WriteJSON(terminal.Message{Type: "open", Host: "127.0.0.1", Port: silent, User: "a"}); err != nil {
		t.Fatal(err)
	}
	read := func() (m terminal.Message) {
		_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
		for {
			kind, raw, err := conn.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			if kind == websocket.TextMessage {
				if err := json.Unmarshal(raw, &m); err != nil {
					t.Fatal(err)
				}
				return m
			}
		}
	}
	if m := read(); m.Type != "open" {
		t.Fatalf("%+v", m)
	}
	b.want(http.StatusOK, "POST", "/api/v1/logout", "")
	if m := read(); m.Type != "error" || !strings.Contains(m.Error, "login has ended") {
		t.Fatalf("%+v", m)
	}
}

func silentServer(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener.Addr().(*net.TCPAddr).Port
}

func TestBackupHasServersButNotTheKey(t *testing.T) {
	srv := testHost(t)
	webServer = &server{current: &listening{}, port: settings.DefaultPort} // stays there
	if _, err := authManager.SetPassword("toby", "correct horse"); err != nil {
		t.Fatal(err)
	}
	b := newBrowser(t, srv)
	b.want(http.StatusOK, "POST", "/api/v1/login", `{"username":"toby","password":"correct horse"}`)
	public := strings.Fields(terminals.PublicKey(""))[1]
	server := terminal.Server{Host: "nas", Port: 22, User: "a", Key: "ssh-ed25519 " + public}
	if err := systemDB.Put(terminal.ServerBucket, "nas:22", server); err != nil {
		t.Fatal(err)
	}
	file := b.want(http.StatusOK, "GET", "/api/v1/settings/backup", "")
	if !strings.Contains(file, `"nas:22"`) || strings.Contains(file, "PRIVATE KEY") {
		t.Fatalf("backup: %s", file)
	}
	if err := systemDB.Delete(terminal.ServerBucket, "nas:22"); err != nil {
		t.Fatal(err)
	}
	if err := restoreBackup(strings.NewReader(file)); err != nil {
		t.Fatal(err)
	}
	if servers := terminals.Servers(); len(servers) != 1 || servers[0].Host != "nas" {
		t.Fatalf("restored: %+v", servers)
	}
	if strings.Fields(terminals.PublicKey(""))[1] != public {
		t.Fatal("the key pair changed")
	}
	if restoreBackup(strings.NewReader(strings.Replace(file, `"nas:22"`, `"other:22"`, 1))) == nil {
		t.Fatal("accepted a server under another address")
	}
}

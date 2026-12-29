package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// loggedInAs returns a browser with a login.
func loggedInAs(t *testing.T, srv *httptest.Server, name, password string) *browser {
	t.Helper()
	b := newBrowser(t, srv)
	b.want(http.StatusOK, "POST", "/api/v1/login", `{"username":"`+name+`","password":"`+password+`"}`)
	return b
}

type hello struct {
	Type string
	Data struct {
		Account struct {
			Name                     string
			Administration, Terminal bool
			Ports                    map[string][]string
		}
		Host map[string]any
	}
}

// events opens the event channel. The function returns the next hello.
func (b *browser) events() (*websocket.Conn, func() hello) {
	b.t.Helper()
	dialer := websocket.Dialer{TLSClientConfig: b.srv.Client().Transport.(*http.Transport).TLSClientConfig, Jar: b.Jar}
	conn, _, err := dialer.Dial("wss"+strings.TrimPrefix(b.srv.URL, "https")+"/api/v1/events", nil)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { conn.Close() })
	return conn, func() hello {
		b.t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			var h hello
			_, raw, err := conn.ReadMessage()
			if err != nil {
				b.t.Fatal(err)
			}
			if _ = json.Unmarshal(raw, &h); h.Type == "hello" {
				return h
			}
		}
	}
}

func TestUsersOverTheAPI(t *testing.T) {
	srv := testHost(t)
	admin, _ := loggedIn(t, srv)
	admin.want(http.StatusOK, "POST", "/api/v1/settings/host", `{"reverse_proxy":"192.0.2.7"}`)
	raw := admin.want(http.StatusOK, "POST", "/api/v1/users", `{"name":"ben","role":"operator","password":"ben word","ports":{"one":["see","input"]}}`)
	var ben userView
	if err := json.Unmarshal([]byte(raw), &ben); err != nil || ben.ID == "" || strings.Contains(raw, "password") {
		t.Fatalf("%s, %v", raw, err)
	}
	admin.want(http.StatusBadRequest, "POST", "/api/v1/users", `{"name":"Ben","role":"operator","password":"word"}`)
	list := admin.want(http.StatusOK, "GET", "/api/v1/users", "")
	if !strings.Contains(list, `"ben"`) || strings.Contains(list, "password") || strings.Contains(list, "$2a$") {
		t.Fatalf("list: %s", list)
	}

	op := loggedInAs(t, srv, "ben", "ben word")
	for _, c := range [][2]string{{"GET", "/api/v1/users"}, {"POST", "/api/v1/users"}, {"DELETE", "/api/v1/users/" + ben.ID}, {"POST", "/api/v1/users/" + ben.ID},
		{"GET", "/api/v1/settings/backup"}, {"POST", "/api/v1/settings/host"}, {"GET", "/api/v1/host/summary"}, {"GET", "/api/v1/host/about"}, {"POST", "/api/v1/ports/one"},
		{"GET", "/api/v1/storage/one/files"}, {"GET", "/api/v1/storage/one/view?path=/a"}, {"POST", "/api/v1/atx/one/trigger"}, {"GET", "/api/v1/stream/two/video"}, {"GET", "/api/v1/hid/two/events"}} {
		op.want(http.StatusForbidden, c[0], c[1], "{}")
	}
	if text := op.want(http.StatusOK, "GET", "/api/v1/settings/host", ""); strings.Contains(text, "192.0.2.7") {
		t.Errorf("an operator sees the network settings: %s", text)
	}

	conn, next := op.events()
	h := next()
	if h.Data.Account.Name != "ben" || h.Data.Account.Administration || len(h.Data.Account.Ports["one"]) != 2 || h.Data.Host["reverse_proxy"] != "" {
		t.Fatalf("%+v", h)
	}
	// His own agent, at work
	var added struct {
		Secret string
		Agent  struct{ ID string }
	}
	op.want(http.StatusBadRequest, "POST", "/api/v1/agents", `{"name":"bot","ports":{"*":["see"]}}`)
	op.want(http.StatusBadRequest, "POST", "/api/v1/agents", `{"name":"bot","ports":{"one":["see","power"]}}`)
	if err := json.Unmarshal([]byte(op.want(http.StatusOK, "POST", "/api/v1/agents", `{"name":"bot","ports":{"one":["see","input"]}}`)), &added); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: withToken{added.Secret, srv.Client().Transport}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	hasTool := func(name string) bool {
		tools, err := session.ListTools(t.Context(), nil)
		return err == nil && slices.ContainsFunc(tools.Tools, func(x *mcp.Tool) bool { return x.Name == name })
	}
	if !hasTool("press_keys") {
		t.Fatal("the agent cannot use the keyboard")
	}

	// A change reaches the open page and the agent
	admin.want(http.StatusOK, "POST", "/api/v1/users/"+ben.ID, `{"name":"ben","role":"operator","terminal":true,"ports":{"one":["see"],"two":["see"]}}`)
	if h = next(); !h.Data.Account.Terminal || len(h.Data.Account.Ports) != 2 || len(h.Data.Account.Ports["one"]) != 1 {
		t.Fatalf("after the change: %+v", h)
	}
	if hasTool("press_keys") || !hasTool("screenshot") {
		t.Fatal("the agent did not follow its owner")
	}
	admin.want(http.StatusOK, "DELETE", "/api/v1/users/"+ben.ID, "")
	if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, closeCodeLoggedOut) {
		t.Fatalf("the page of a removed user: %v", err)
	}
	op.want(http.StatusUnauthorized, "GET", "/api/v1/account", "")
	if hasTool("screenshot") {
		t.Fatal("the agent of a removed user goes on")
	}
	log := admin.want(http.StatusOK, "GET", "/api/v1/activity", "")
	for _, part := range []string{"Added the operator ben", "Changed the account of ben", "Removed the operator ben"} {
		if !strings.Contains(log, part) {
			t.Errorf("%q is missing in %s", part, log)
		}
	}
}

// TestLogoutClosesEvents checks that a page hears at once that its login ended.
func TestLogoutClosesEvents(t *testing.T) {
	srv := testHost(t)
	b, _ := loggedIn(t, srv)
	conn, next := b.events()
	next()
	b.want(http.StatusOK, "POST", "/api/v1/logout", "")
	if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, closeCodeLoggedOut) {
		t.Fatalf("after the logout: %v", err)
	}
}

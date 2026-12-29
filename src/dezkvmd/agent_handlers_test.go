package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"imuslab.com/dezkvm/dezkvmd/mod/activity"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

type withToken struct {
	token string
	next  http.RoundTripper
}

func (t withToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	return t.next.RoundTrip(r)
}

// TestAgentLife adds an agent over the API, connects with its token through
// all checks of the real server, and removes it again.
func TestAgentLife(t *testing.T) {
	srv := testHost(t)
	stranger := newBrowser(t, srv)
	stranger.want(http.StatusNotFound, "POST", "/mcp", "{}") // off
	stranger.want(http.StatusUnauthorized, "GET", "/api/v1/agents", "")

	b, cookie := loggedIn(t, srv)
	b.want(http.StatusBadRequest, "POST", "/api/v1/agents", `{"name":"Claude","ports":{"*":["terminal"]}}`)
	b.want(http.StatusBadRequest, "POST", "/api/v1/agents", `{"name":"Claude","ports":{}}`)
	var added struct {
		Secret string
		Agent  struct{ ID, Name, Owner, Hash string }
	}
	raw := b.want(http.StatusOK, "POST", "/api/v1/agents", `{"name":"Claude","ports":{"*":["see","input"]}}`)
	if err := json.Unmarshal([]byte(raw), &added); err != nil || !strings.HasPrefix(added.Secret, "dezkvm_") || added.Agent.Owner != "toby" {
		t.Fatalf("%+v, %v", added, err)
	}
	list := b.want(http.StatusOK, "GET", "/api/v1/agents", "")
	if !strings.Contains(list, `"Claude"`) || strings.Contains(list, "hash") || strings.Contains(list, added.Secret) {
		t.Fatalf("list: %s", list)
	}

	stranger.want(http.StatusUnauthorized, "POST", "/mcp", "{}")
	// The login of a person is no access token
	if resp, _ := stranger.send("POST", "/mcp", "{}", cookie); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("with a cookie: %d", resp.StatusCode)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: withToken{added.Secret, srv.Client().Transport}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(tools.Tools, func(x *mcp.Tool) bool { return x.Name == "press_keys" }) ||
		slices.ContainsFunc(tools.Tools, func(x *mcp.Tool) bool { return x.Name == "power" || x.Name == "write_file" }) {
		t.Fatalf("wrong tools: %+v", tools.Tools)
	}
	if r, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_ports"}); err != nil || r.IsError {
		t.Fatalf("%+v, %v", r, err)
	}

	// The token opens nothing but /mcp
	r, _ := http.NewRequest("GET", srv.URL+"/api/v1/agents", nil)
	r.Header.Set("Authorization", "Bearer "+added.Secret)
	if resp, err := srv.Client().Do(r); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the API with an access token: %v, %v", resp, err)
	}

	log := b.want(http.StatusOK, "GET", "/api/v1/activity", "")
	for _, part := range []string{"Logged in from", "Added the agent Claude", `"agent":"Claude","action":"Listed the ports"`} {
		if !strings.Contains(log, part) {
			t.Errorf("%q is missing in %s", part, log)
		}
	}
	b.want(http.StatusOK, "DELETE", "/api/v1/agents/"+added.Agent.ID, "")
	b.want(http.StatusNotFound, "DELETE", "/api/v1/agents/"+added.Agent.ID, "")
	if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_ports"}); err == nil {
		t.Fatal("a removed agent can go on")
	}
	b.want(http.StatusConflict, "POST", "/api/v1/approvals/unknown", `{"allow":true}`)
}

// TestScriptLife does the same with an API key, and adds a webhook.
func TestScriptLife(t *testing.T) {
	srv := testHost(t)
	b, cookie := loggedIn(t, srv)
	var added struct {
		Secret string
		Key    struct{ ID, Owner string } `json:"api_key"`
	}
	raw := b.want(http.StatusOK, "POST", "/api/v1/api_keys", `{"name":"backup job","ports":{"*":["see","power"]}}`)
	if err := json.Unmarshal([]byte(raw), &added); err != nil || added.Secret == "" || added.Key.Owner != "toby" {
		t.Fatalf("%s, %v", raw, err)
	}
	if list := b.want(http.StatusOK, "GET", "/api/v1/api_keys", ""); !strings.Contains(list, "backup job") || strings.Contains(list, "hash") {
		t.Fatalf("list: %s", list)
	}
	if list := b.want(http.StatusOK, "GET", "/api/v1/agents", ""); strings.Contains(list, "backup job") {
		t.Fatalf("a key is among the agents: %s", list)
	}
	if list := b.want(http.StatusOK, "GET", "/api/v1/users", ""); !strings.Contains(list, `"agents":0,"api_keys":1`) {
		t.Fatalf("users: %s", list)
	}

	script := http.Client{Transport: withToken{added.Secret, srv.Client().Transport}}
	ask := func(path string, want int, parts ...string) {
		t.Helper()
		resp, err := script.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Errorf("%s: %d %s", path, resp.StatusCode, raw)
		}
		for _, part := range parts {
			if !strings.Contains(string(raw), part) {
				t.Errorf("%q is missing in the answer to %s: %s", part, path, raw)
			}
		}
	}
	ask("/api/automation/v1/key", 200, `"name":"backup job"`)
	ask("/api/automation/v1/ports", 200, `"ports":[]`)
	ask("/api/automation/v1/images", 200, `"images":[]`)
	ask("/api/v1/api_keys", 401)
	ask("/mcp", 404) // there is no agent
	// The login of a person is no key, or web sites could use it
	if resp, _ := newBrowser(t, srv).send("GET", "/api/automation/v1/ports", "", cookie); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("with a cookie: %d", resp.StatusCode)
	}

	calls := make(chan string, 5)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls <- r.Header.Get("X-DezKVM-Event") }))
	defer target.Close()
	b.want(http.StatusBadRequest, "POST", "/api/v1/webhooks", `{"name":"home","url":"nowhere","events":["power_on"]}`)
	var hook struct{ ID, Secret string }
	raw = b.want(http.StatusOK, "POST", "/api/v1/webhooks", `{"name":"home","url":"`+target.URL+`","events":["power_on"]}`)
	if err := json.Unmarshal([]byte(raw), &hook); err != nil || hook.Secret == "" {
		t.Fatalf("%s, %v", raw, err)
	}
	b.want(http.StatusOK, "POST", "/api/v1/webhooks/"+hook.ID+"/test", "")
	if kind := <-calls; kind != "test" {
		t.Error(kind)
	}
	if list := b.want(http.StatusOK, "GET", "/api/v1/webhooks", ""); !strings.Contains(list, `"home"`) || strings.Contains(list, hook.Secret) {
		t.Errorf("webhooks: %s", list)
	}
	// It is part of a backup, and an older backup does not remove it
	webServer = &server{current: &listening{}, port: settings.DefaultPort} // stays there
	backup := b.want(http.StatusOK, "GET", "/api/v1/settings/backup", "")
	b.want(http.StatusOK, "DELETE", "/api/v1/webhooks/"+hook.ID, "")
	if err := restoreBackup(strings.NewReader(backup)); err != nil {
		t.Fatal(err)
	}
	if list := scriptServer.Webhooks.List(); len(list) != 1 || list[0].ID != hook.ID {
		t.Errorf("after the backup: %+v", list)
	}
	if err := restoreBackup(strings.NewReader(strings.Replace(backup, `"webhooks":`, `"unknown":`, 1))); err != nil || len(scriptServer.Webhooks.List()) != 1 {
		t.Errorf("an older backup: %v, %+v", err, scriptServer.Webhooks.List())
	}

	log := activityLog.List(0, 100, func(activity.Entry) bool { return true })
	for _, action := range []string{"Added the API key backup job", "Added the webhook home", "Removed the webhook home"} {
		if !slices.ContainsFunc(log, func(e activity.Entry) bool { return e.Action == action }) {
			t.Errorf("%q is not in the log", action)
		}
	}
	if _, err := authManager.DeleteToken(authManager.FindUser("toby"), added.Key.ID); err != nil {
		t.Fatal(err)
	}
	ask("/api/automation/v1/ports", 401)
}

func TestWhoHearsWhat(t *testing.T) {
	admin := &auth.User{Name: "anna", Role: auth.RoleAdmin}
	ben := &auth.User{Name: "ben", Role: auth.RoleOperator, Ports: map[string][]auth.Permission{"a": {auth.See, auth.Power}, "b": {auth.See}}}
	entry := func(user, port string) events.Event {
		return events.Event{Type: "activity", Port: port, Data: activity.Entry{User: user, Port: port}}
	}
	for name, c := range map[string]struct {
		event events.Event
		ben   bool
	}{
		"host":            {events.Event{Type: "host"}, true},
		"own port":        {events.Event{Port: "b"}, true},
		"other port":      {events.Event{Port: "c"}, false},
		"job on both":     {events.Event{Ports: []string{"a", "b"}}, true},
		"job elsewhere":   {events.Event{Ports: []string{"a", "c"}}, false},
		"may approve":     {events.Event{Port: "a", Need: "power"}, true},
		"may not approve": {events.Event{Port: "b", Need: "power"}, false},
		"own login":       {entry("ben", ""), true},
		"other login":     {entry("anna", ""), false},
		"other on port":   {entry("anna", "a"), true},
		"hidden port":     {entry("anna", "c"), false},
	} {
		if got := mayHear(ben, c.event); got != c.ben {
			t.Errorf("%s: ben hears it %v, want %v", name, got, c.ben)
		}
		if !mayHear(admin, c.event) {
			t.Errorf("%s: the admin does not hear it", name)
		}
	}
	if mayHear(nil, entry("", "")) {
		t.Error("nobody hears something")
	}
}

// TestNotes checks that the log says what happened and why it failed, and that
// the handler still gets the whole request.
func TestNotes(t *testing.T) {
	srv := testHost(t)
	b, _ := loggedIn(t, srv)
	newBrowser(t, srv).want(http.StatusUnauthorized, "POST", "/api/v1/login", `{"username":"toby","password":"wrong"}`)
	newBrowser(t, srv).want(http.StatusUnauthorized, "POST", "/api/v1/login", `{"username":"my secret","password":"x"}`)
	b.want(http.StatusNotFound, "POST", "/api/v1/atx/none/trigger", `{"action":"reset_click"}`)
	b.want(http.StatusBadRequest, "POST", "/api/v1/settings/host", `{"name":""}`)
	log := activityLog.List(0, 100, func(activity.Entry) bool { return true })
	find := func(action string) activity.Entry {
		for _, e := range log {
			if strings.HasPrefix(e.Action, action) {
				return e
			}
		}
		t.Errorf("%q is not in %+v", action, log)
		return activity.Entry{}
	}
	if e := find("Tried to log in"); e.User != "toby" || !strings.Contains(e.Problem, "wrong") {
		t.Errorf("%+v", e)
	}
	if e := find("Pressed the reset button"); e.Port != "none" || e.Problem == "" {
		t.Errorf("%+v", e)
	}
	if e := find("Changed the host settings"); e.Problem == "" {
		t.Errorf("%+v", e)
	}
	for _, e := range log {
		if strings.Contains(e.User+e.Action+e.Problem, "my secret") {
			t.Errorf("a mistyped name is in the log: %+v", e)
		}
	}
}

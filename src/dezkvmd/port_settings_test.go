package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

// TestSwitchOffAPart switches the power buttons of a port off like the page
// does, and checks that a script and the backup know it.
func TestSwitchOffAPart(t *testing.T) {
	srv := testHost(t)
	if _, err := settingsStore.UpdatePort("one", func(p *settings.Port) { p.Name = "Small PC" }); err != nil {
		t.Fatal(err)
	}
	dezkvmManager = dezkvm.NewKvmHostInstance(dezkvm.RuntimeOptions{Settings: settingsStore, Events: eventHub, Jobs: jobManager})
	b, _ := loggedIn(t, srv)
	var added struct{ Secret string }
	if err := json.Unmarshal([]byte(b.want(http.StatusOK, "POST", "/api/v1/api_keys", `{"name":"job","ports":{"*":["see","input","files","power"]}}`)), &added); err != nil {
		t.Fatal(err)
	}
	ask := func(method, path, body string, status int, parts ...string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+"/api/automation/v1"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+added.Secret)
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var answer json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil || resp.StatusCode != status {
			t.Fatalf("%s %s: %d %s, %v", method, path, resp.StatusCode, answer, err)
		}
		for _, part := range parts {
			if !strings.Contains(string(answer), part) {
				t.Errorf("%s %s: %q is missing in %s", method, path, part, answer)
			}
		}
	}

	b.want(http.StatusBadRequest, "POST", "/api/v1/ports/one", `{"not_connected":["coffee"]}`)
	b.want(http.StatusOK, "POST", "/api/v1/ports/one", `{"not_connected":["power","drive"]}`)
	ask("GET", "/ports/one", "", http.StatusOK, `"name":"Small PC"`, `"not_connected":["drive","power"]`, `"power_light":"unknown"`)
	ask("POST", "/ports/one/power", `{"action":"press"}`, http.StatusConflict, `"code":"not_connected"`, "power buttons")
	ask("GET", "/ports/one/files", "", http.StatusConflict, `"code":"not_connected"`, "USB drive")
	if text := b.want(http.StatusServiceUnavailable, "POST", "/api/v1/atx/one/trigger", `{"action":"power_click"}`); !strings.Contains(text, "switched off in the settings") {
		t.Error(text)
	}

	backup := b.want(http.StatusOK, "GET", "/api/v1/settings/backup", "")
	b.want(http.StatusOK, "POST", "/api/v1/ports/one", `{"name":"Desk"}`) // leaves the switches alone
	ask("GET", "/ports/one", "", http.StatusOK, `"name":"Desk"`, `"not_connected":["drive","power"]`)
	b.want(http.StatusOK, "POST", "/api/v1/ports/one", `{"not_connected":[]}`)
	if p, _ := settingsStore.Port("one"); len(p.NotConnected) != 0 {
		t.Errorf("still switched off: %q", p.NotConnected)
	}
	webServer = &server{current: &listening{}, port: settings.DefaultPort} // stays there
	if err := restoreBackup(strings.NewReader(backup)); err != nil {
		t.Fatal(err)
	}
	ask("POST", "/ports/one/power", `{"action":"press"}`, http.StatusConflict, `"code":"not_connected"`)
}

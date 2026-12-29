package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/activity"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/db"
	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/isostore"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/logger"
	"imuslab.com/dezkvm/dezkvmd/mod/machine"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

// testHost runs the real routes with an empty settings file. The port units
// are not started.
func testHost(t *testing.T) *httptest.Server {
	t.Helper()
	var err error
	systemDB, err = db.Open(filepath.Join(t.TempDir(), "test.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { systemDB.Close() })
	if settingsStore, err = settings.New(systemDB); err != nil {
		t.Fatal(err)
	}
	if authManager, err = auth.NewAuthManager(auth.Options{DB: systemDB}); err != nil {
		t.Fatal(err)
	}
	systemLogger = logger.NewLogger(logger.WithLogLevel(logger.InfoLevel))
	if err = openTerminals(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(terminals.Close)
	eventHub = events.NewHub()
	if activityLog, err = activity.Open(systemDB, eventHub); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(activityLog.Close)
	jobManager = jobs.New(eventHub)
	if isoManager, err = isostore.NewManager(t.TempDir(), libraryChanged); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(isoManager.Close)
	machineFile = machine.Open(filepath.Join(t.TempDir(), machineFileName))
	dezkvmManager = dezkvm.NewKvmHostInstance(dezkvm.RuntimeOptions{Settings: settingsStore, Events: eventHub, Jobs: jobManager, Machine: machineFile})
	if err := startAgents(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(scriptServer.Close)

	srv := httptest.NewTLSServer(newHandler())
	t.Cleanup(srv.Close)
	return srv
}

// browser is a client that keeps cookies and does not follow redirects.
type browser struct {
	t   *testing.T
	srv *httptest.Server
	http.Client
}

func newBrowser(t *testing.T, srv *httptest.Server) *browser {
	b := &browser{t: t, srv: srv, Client: *srv.Client()}
	b.Jar, _ = cookiejar.New(nil)
	b.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return b
}

func (b *browser) send(method, path, body, cookie string) (*http.Response, string) {
	b.t.Helper()
	req, _ := http.NewRequest(method, b.srv.URL+path, strings.NewReader(body))
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := b.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(resp.Body)
	return resp, string(text)
}

func (b *browser) want(status int, method, path, body string) string {
	b.t.Helper()
	resp, text := b.send(method, path, body, "")
	if resp.StatusCode != status {
		b.t.Fatalf("%s %s: status %d, want %d (%s)", method, path, resp.StatusCode, status, strings.TrimSpace(text))
	}
	return text
}

func (b *browser) wantRedirect(path, to string) {
	b.t.Helper()
	resp, _ := b.send("GET", path, "", "")
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != to {
		b.t.Fatalf("GET %s: %d to %q, want a redirect to %q", path, resp.StatusCode, resp.Header.Get("Location"), to)
	}
}

// TestRoutingRejectsForgedCookie runs the real root router and auth APIs
// over HTTPS: the old constant cookie value must not open anything, a
// login must, and a logout must close it again.
func TestRoutingRejectsForgedCookie(t *testing.T) {
	srv := testHost(t)
	if _, err := authManager.SetPassword("toby", "correct horse"); err != nil {
		t.Fatal(err)
	}

	// Forged cookie: pages redirect to the login, APIs answer 401
	stranger := newBrowser(t, srv)
	resp, _ := stranger.send("GET", "/index.html", "", "dezkvm_auth=1")
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login.html" {
		t.Fatalf("forged cookie on a page: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := stranger.send("GET", "/api/v1/instances", "", "dezkvm_auth=1"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged cookie on an API: %d", resp.StatusCode)
	}
	stranger.want(http.StatusOK, "GET", "/login.html", "")

	// What these pages load must not need a login either
	for _, page := range []string{"/login.html", "/forgot-password.html"} {
		_, body := stranger.send("GET", page, "", "")
		files := regexp.MustCompile(`(?:href|src)="(/[^"]+\.(?:css|js|svg|png))"`).FindAllStringSubmatch(body, -1)
		if len(files) == 0 {
			t.Errorf("%s loads no files", page)
		}
		for _, f := range files {
			stranger.want(http.StatusOK, "GET", f[1], "")
		}
	}

	// Real login through the API, with a cookie jar like a browser
	b := newBrowser(t, srv)
	b.want(http.StatusUnauthorized, "POST", "/api/v1/login", `{"username":"toby","password":"wrong"}`)
	b.want(http.StatusUnauthorized, "POST", "/api/v1/login", `{"username":"other","password":"correct horse"}`)
	resp, _ = b.send("POST", "/api/v1/login", `{"username":"toby","password":"correct horse"}`, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %d", resp.StatusCode)
	}
	var session *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == auth.CookieName {
			session = c
		}
	}
	if session == nil || !session.Secure || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie flags: %+v", session)
	}
	b.want(http.StatusOK, "GET", "/api/v1/instances", "")
	b.want(http.StatusOK, "GET", "/index.html", "")

	// Logout ends the session server side: replaying the old token fails
	b.want(http.StatusOK, "POST", "/api/v1/logout", "")
	u, _ := url.Parse(srv.URL)
	if len(b.Jar.Cookies(u)) != 0 {
		t.Error("cookie not cleared by logout")
	}
	if resp, _ := stranger.send("GET", "/api/v1/instances", "", auth.CookieName+"="+session.Value); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed token after logout: %d", resp.StatusCode)
	}
}

// TestFirstStart walks through the setup page's requests.
func TestFirstStart(t *testing.T) {
	srv := testHost(t)
	b := newBrowser(t, srv)
	b.wantRedirect("/", "/setup.html")
	b.wantRedirect("/login.html", "/setup.html")
	b.want(http.StatusOK, "GET", "/setup.html", "")
	b.want(http.StatusOK, "GET", "/js/jquery-3.7.1.min.js", "")
	b.want(http.StatusUnauthorized, "GET", "/api/v1/instances", "")
	if text := b.want(http.StatusOK, "GET", "/api/v1/setup", ""); !strings.Contains(text, `"needed":true`) {
		t.Errorf("setup state: %s", text)
	}

	request := func(name, password, host string) string {
		raw, _ := json.Marshal(setupRequest{name, password, host})
		return string(raw)
	}
	b.want(http.StatusBadRequest, "POST", "/api/v1/setup", request("toby", "abc", "Rack"))
	b.want(http.StatusBadRequest, "POST", "/api/v1/setup", request("toby", "a long one", ""))
	b.want(http.StatusOK, "POST", "/api/v1/setup", request("toby", "a long one", "Rack"))

	// Logged in right away, and the setup is over
	b.want(http.StatusOK, "GET", "/index.html", "")
	b.wantRedirect("/setup.html", "/")
	if text := b.want(http.StatusOK, "GET", "/api/v1/settings/host", ""); !strings.Contains(text, `"Rack"`) {
		t.Errorf("host settings: %s", text)
	}
	other := newBrowser(t, srv)
	other.want(http.StatusConflict, "POST", "/api/v1/setup", request("eve", "a long one", "Mine"))
	other.wantRedirect("/", "/login.html")

	// The password can be changed, which ends other logins
	other.want(http.StatusOK, "POST", "/api/v1/login", `{"username":"toby","password":"a long one"}`)
	b.want(http.StatusForbidden, "POST", "/api/v1/account/password", `{"old_password":"nope","new_password":"another one"}`)
	b.want(http.StatusOK, "POST", "/api/v1/account/password", `{"old_password":"a long one","new_password":"another one"}`)
	b.want(http.StatusOK, "GET", "/api/v1/account", "")
	other.want(http.StatusUnauthorized, "GET", "/api/v1/account", "")
}

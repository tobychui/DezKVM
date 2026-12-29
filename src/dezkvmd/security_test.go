package main

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

// loggedIn returns a browser with a login and its cookie.
func loggedIn(t *testing.T, srv *httptest.Server) (*browser, string) {
	t.Helper()
	if _, err := authManager.SetPassword("toby", "correct horse"); err != nil {
		t.Fatal(err)
	}
	b := newBrowser(t, srv)
	b.want(http.StatusOK, "POST", "/api/v1/login", `{"username":"toby","password":"correct horse"}`)
	u, _ := url.Parse(srv.URL)
	return b, b.Jar.Cookies(u)[0].String()
}

// TestOtherWebSites sends what a browser sends when a page of another web site
// makes requests with the user's login.
func TestOtherWebSites(t *testing.T) {
	srv := testHost(t)
	b, cookie := loggedIn(t, srv)
	own := srv.URL
	for _, c := range []struct {
		method, path, origin, fetchSite string
		want                            int
	}{
		{"POST", "/api/v1/settings/host", "https://evil.example", "", 403},
		{"POST", "/api/v1/settings/host", "https://evil.example", "cross-site", 403},
		{"POST", "/api/v1/settings/host", "null", "", 403},
		{"POST", "/api/v1/login", "https://evil.example", "", 403},
		{"POST", "/api/v1/logout", "", "same-site", 403},
		{"DELETE", "/api/v1/ports/x", "", "cross-site", 403},
		{"GET", "/api/v1/instances", "", "cross-site", 403},
		{"GET", "/api/v1/settings/backup", "", "cross-site", 403},
		{"GET", "/api/v1/instances", own, "", 200},
		{"GET", "/api/v1/instances", "", "same-origin", 200},
		{"GET", "/api/v1/settings/backup", "", "none", 200}, // typed into the address bar
		{"POST", "/api/v1/settings/host", own, "same-origin", 400},
		{"POST", "/api/v1/settings/host", "", "", 400}, // a program, not a browser
		{"GET", "/index.html", "", "cross-site", 200},  // a link to the page
	} {
		req, _ := http.NewRequest(c.method, own+c.path, strings.NewReader("no json"))
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.fetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", c.fetchSite)
		}
		resp, err := b.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("%s %s from %q %q: %d, want %d (%.80s)", c.method, c.path, c.origin, c.fetchSite, resp.StatusCode, c.want, text)
		}
		if resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s %s: headers missing", c.method, c.path)
		}
	}

	// Websockets are not covered by the browser's own rules at all
	dialer := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	for origin, allowed := range map[string]bool{"https://evil.example": false, own: true, "": true} {
		header := http.Header{"Cookie": {cookie}}
		if origin != "" {
			header.Set("Origin", origin)
		}
		conn, _, err := dialer.Dial("wss"+strings.TrimPrefix(own, "https")+"/api/v1/events", header)
		if (err == nil) != allowed {
			t.Errorf("event channel from %q: %v", origin, err)
		}
		if err == nil {
			conn.Close()
		}
	}
}

func TestLoginWaits(t *testing.T) {
	srv := testHost(t)
	b, _ := loggedIn(t, srv)
	for i := 0; i < 5; i++ {
		b.want(http.StatusUnauthorized, "POST", "/api/v1/login", `{"username":"toby","password":"wrong"}`)
	}
	resp, text := b.send("POST", "/api/v1/login", `{"username":"toby","password":"correct horse"}`, "")
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "1" || !strings.Contains(text, "Too many wrong passwords") {
		t.Fatalf("6th try: %d %s", resp.StatusCode, text)
	}
	b.want(http.StatusTooManyRequests, "POST", "/api/v1/account/password", `{"old_password":"wrong","new_password":"another one"}`)
	time.Sleep(1100 * time.Millisecond)
	b.want(http.StatusOK, "POST", "/api/v1/login", `{"username":"toby","password":"correct horse"}`)
}

func TestReverseProxy(t *testing.T) {
	testHost(t)
	setProxy := func(address string) {
		if _, err := settingsStore.UpdateHost(func(h *settings.Host) { h.ReverseProxy = address }); err != nil {
			t.Fatal(err)
		}
	}
	var seen *http.Request
	handler := secured(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = r }))
	send := func(remote string, headers ...string) int {
		seen = nil
		r := httptest.NewRequest("POST", "/api/v1/x", nil)
		r.TLS, r.RemoteAddr, r.Host = nil, remote, "backend:9000"
		for i := 0; i < len(headers); i += 2 {
			r.Header.Add(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	proxied := []string{"X-Forwarded-For", "6.6.6.6, 198.51.100.4", "X-Forwarded-Host", "kvm.example", "X-Forwarded-Proto", "https", "Origin", "https://kvm.example"}

	// Nobody is believed unless it is the proxy from the settings
	if code := send("127.0.0.1:1", proxied...); code != 403 {
		t.Errorf("headers of an unknown proxy were used: %d", code)
	}
	setProxy("127.0.0.1")
	if code := send("192.0.2.9:1", proxied...); code != 403 {
		t.Errorf("headers of another computer were used: %d", code)
	}
	if code := send("127.0.0.1:1", proxied...); code != 200 {
		t.Fatalf("request through the proxy: %d", code)
	}
	if seen.RemoteAddr != "198.51.100.4:0" || seen.Host != "kvm.example" || seen.URL.Scheme != "https" {
		t.Errorf("the browser looks like %s, %s, %q", seen.RemoteAddr, seen.Host, seen.URL.Scheme)
	}
	if code := send("127.0.0.1:1", append(proxied[:6:6], "Origin", "https://evil.example")...); code != 403 {
		t.Errorf("another web site through the proxy: %d", code)
	}
}

// TestPlainAndSecurePort runs the real server on one port.
func TestPlainAndSecurePort(t *testing.T) {
	testHost(t)
	if _, err := authManager.SetPassword("toby", "correct horse"); err != nil {
		t.Fatal(err)
	}
	cert, err := loadCertificate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pages := newHandler()
	running, finish := make(chan bool, 1), make(chan bool)
	s := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			running <- true
			<-finish
		}
		pages.ServeHTTP(w, r)
	}), cert)
	port := freePort(t)
	for try := 0; s.listen(port) != nil; try++ { // another test may take it first
		if try == 5 {
			t.Fatal("no free port")
		}
		port = freePort(t)
	}
	client := &http.Client{
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	get := func(target string, headers ...string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", target, nil)
		for i := 0; i < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}
	plain, secure := fmt.Sprintf("http://127.0.0.1:%d", port), fmt.Sprintf("https://127.0.0.1:%d", port)
	if resp := get(secure + "/login.html"); resp.StatusCode != 200 || resp.ProtoMajor != 2 {
		t.Errorf("HTTPS: %d, HTTP/%d", resp.StatusCode, resp.ProtoMajor)
	}
	if resp := get(plain + "/login.html?a=b"); resp.StatusCode != 307 || resp.Header.Get("Location") != secure+"/login.html?a=b" {
		t.Errorf("plain HTTP: %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp := get(plain+"/login.html", "X-Forwarded-For", "192.0.2.1"); resp.StatusCode != 403 {
		t.Errorf("unknown proxy: %d", resp.StatusCode)
	}
	settingsStore.UpdateHost(func(h *settings.Host) { h.ReverseProxy = "127.0.0.0/8" })
	if resp := get(plain+"/login.html", "X-Forwarded-For", "192.0.2.1"); resp.StatusCode != 200 {
		t.Errorf("known proxy: %d", resp.StatusCode)
	}
	if resp := get(secure + "/login.html"); resp.StatusCode != 200 {
		t.Errorf("HTTPS next to a proxy: %d", resp.StatusCode)
	}

	// The login cookie is Secure exactly when the browser uses HTTPS
	for proto, want := range map[string]bool{"https": true, "http": false} {
		req, _ := http.NewRequest("POST", plain+"/api/v1/login", strings.NewReader(`{"username":"toby","password":"correct horse"}`))
		req.Header.Set("X-Forwarded-Proto", proto)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if c := resp.Cookies(); len(c) != 1 || c[0].Name != auth.CookieName || c[0].Secure != want {
			t.Errorf("cookie behind a proxy with %s: %v", proto, c)
		}
	}

	// A client that says nothing does not block the others
	for i := 0; i < 20; i++ {
		silent, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		defer silent.Close()
	}
	get(secure + "/login.html")

	// The server moves, and a request that is still running can finish
	slow, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	fmt.Fprintf(slow, "GET /slow HTTP/1.1\r\nHost: x\r\n\r\n")
	<-running
	client.CloseIdleConnections()
	next := freePort(t)
	if err := s.listen(next); err != nil {
		t.Fatal(err)
	}
	get(fmt.Sprintf("https://127.0.0.1:%d/login.html", next))
	time.Sleep(100 * time.Millisecond)
	if conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
		conn.Close()
		t.Error("the old port still answers")
	}
	finish <- true
	if resp, err := http.ReadResponse(bufio.NewReader(slow), nil); err != nil || resp.StatusCode != 302 {
		t.Errorf("request during the move: %v %v", resp, err)
	}
	select {
	case err := <-s.failed:
		t.Errorf("the server reports a failure: %v", err)
	default:
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestCertificateRenewal(t *testing.T) {
	dir := t.TempDir()
	c, err := loadCertificate(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	home := certNames{hosts: []string{"localhost", "kvm", "kvm.local"}, addresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv4(192, 168, 0, 15)}}
	leaf := func() *x509.Certificate { pair, _ := c.get(nil); return pair.Leaf }
	first := leaf()
	c.renewFor(home, now)
	atHome := leaf()
	if atHome.Equal(first) || atHome.VerifyHostname("192.168.0.15") != nil || atHome.VerifyHostname("kvm.local") != nil {
		t.Fatalf("not renewed for a new address: %v %v", atHome.IPAddresses, atHome.DNSNames)
	}
	c.renewFor(home, now)
	if !leaf().Equal(atHome) {
		t.Fatal("renewed without a reason")
	}
	// Another network and back: one new certificate, not two
	away := certNames{hosts: home.hosts, addresses: []net.IP{net.IPv4(10, 0, 0, 5), net.ParseIP("2001:db8::5")}}
	c.renewFor(away, now)
	c.renewFor(home, now)
	moved := leaf()
	if moved.VerifyHostname("10.0.0.5") != nil || moved.VerifyHostname("192.168.0.15") != nil || moved.VerifyHostname("2001:db8::5") != nil {
		t.Fatalf("addresses: %v", moved.IPAddresses)
	}
	c.renewFor(certNames{hosts: home.hosts, addresses: []net.IP{net.ParseIP("2001:db8::6")}}, now)
	if !leaf().Equal(moved) {
		t.Fatal("renewed for an IPv6 address")
	}
	c.renewFor(home, moved.NotAfter.Add(-24*time.Hour))
	if leaf().Equal(moved) {
		t.Fatal("not renewed before it runs out")
	}

	// What is on disk is what is in use, with the same key
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, TLS_CERT_FILE), filepath.Join(dir, TLS_KEY_FILE))
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := x509.ParseCertificate(pair.Certificate[0])
	if !stored.Equal(leaf()) || string(stored.RawSubjectPublicKeyInfo) != string(first.RawSubjectPublicKeyInfo) {
		t.Error("the stored certificate differs or has a new key")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.new")); len(left) != 0 {
		t.Errorf("left over: %v", left)
	}

	// A certificate of somebody else stays
	foreign := *leaf()
	foreign.Subject.CommonName = "kvm.example"
	c.pair = &tls.Certificate{Certificate: pair.Certificate, PrivateKey: pair.PrivateKey, Leaf: &foreign}
	before, _ := os.ReadFile(filepath.Join(dir, TLS_CERT_FILE))
	c.renewFor(certNames{addresses: []net.IP{net.IPv4(1, 2, 3, 4)}}, now)
	if after, _ := os.ReadFile(filepath.Join(dir, TLS_CERT_FILE)); string(before) != string(after) || leaf() != &foreign {
		t.Error("a foreign certificate was replaced")
	}
}

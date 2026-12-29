package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/db"
)

func openDB(t *testing.T, path string) *db.DB {
	t.Helper()
	d, err := db.Open(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func newManager(t *testing.T, d *db.DB) *AuthManager {
	t.Helper()
	a, err := NewAuthManager(Options{DB: d})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// withAdmin returns a manager with the admin "admin" and the given password.
func withAdmin(t *testing.T, password string) (*AuthManager, *db.DB) {
	t.Helper()
	d := openDB(t, filepath.Join(t.TempDir(), "dezkvm.db"))
	a := newManager(t, d)
	if _, err := a.SetPassword("", password); err != nil {
		t.Fatal(err)
	}
	return a, d
}

func cookieOf(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == CookieName {
			return c
		}
	}
	return nil
}

// signInAs posts name and password and returns the cookie (nil on failure)
func signInAs(t *testing.T, a *AuthManager, name, password string) *http.Cookie {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": name, "password": password})
	rec := httptest.NewRecorder()
	if err := a.LoginUser(rec, httptest.NewRequest(http.MethodPost, "/api/v1/login", strings.NewReader(string(body)))); err != nil {
		return nil
	}
	c := cookieOf(rec)
	if c == nil {
		t.Fatal("login succeeded without a cookie")
	}
	return c
}

func requestWith(cookie *http.Cookie) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

func TestForgedCookieRejected(t *testing.T) {
	a, _ := withAdmin(t, "hunter2")
	for _, value := range []string{"1", "true", "", strings.Repeat("A", 43)} {
		if a.UserIsLoggedIn(requestWith(&http.Cookie{Name: CookieName, Value: value})) {
			t.Errorf("forged cookie %q accepted", value)
		}
	}

	// The wrapped handlers answer 401 to it
	mux := http.NewServeMux()
	a.Handle(mux, "/api/v1/instances", SignedIn, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("secret")) })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, requestWith(&http.Cookie{Name: CookieName, Value: "1"}))
	if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("forged cookie got %d %q", rec.Code, rec.Body.String())
	}
}

func TestLoginLogout(t *testing.T) {
	a, _ := withAdmin(t, "hunter2")
	for _, wrong := range [][2]string{{"admin", "wrong"}, {"nobody", "hunter2"}, {"", "hunter2"}, {"admin", ""}, {"nobody", "no such user"}} {
		if signInAs(t, a, wrong[0], wrong[1]) != nil {
			t.Fatalf("logged in as %q with %q", wrong[0], wrong[1])
		}
	}
	a.limit.from = nil                           // that was one wrong password too many
	cookie := signInAs(t, a, "Admin", "hunter2") // upper and lower case don't matter
	if cookie == nil {
		t.Fatal("correct password rejected")
	}
	if len(cookie.Value) < 40 {
		t.Errorf("weak session token %q", cookie.Value)
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != int(SessionTTL.Seconds()) {
		t.Errorf("cookie flags: %+v", cookie)
	}
	if u := a.UserOf(requestWith(cookie)); u == nil || u.Name != "admin" {
		t.Fatalf("fresh login belongs to %+v", u)
	}
	if other := signInAs(t, a, "admin", "hunter2"); other == nil || other.Value == cookie.Value {
		t.Fatal("tokens must be unique per login")
	}

	rec := httptest.NewRecorder()
	a.LogoutUser(rec, requestWith(cookie))
	if a.UserIsLoggedIn(requestWith(cookie)) {
		t.Fatal("still logged in after logout")
	}
	if c := cookieOf(rec); c == nil || c.MaxAge >= 0 {
		t.Errorf("logout did not clear the cookie: %+v", c)
	}
}

func TestSecureCookieOverTLS(t *testing.T) {
	a, _ := withAdmin(t, "word")
	req := httptest.NewRequest(http.MethodPost, "https://kvm/api/v1/login", strings.NewReader(`{"username":"admin","password":"word"}`))
	rec := httptest.NewRecorder()
	if err := a.LoginUser(rec, req); err != nil {
		t.Fatal(err)
	}
	if c := cookieOf(rec); c == nil || !c.Secure {
		t.Fatalf("cookie over HTTPS must be Secure: %+v", c)
	}
}

func TestLoginExpiry(t *testing.T) {
	a, _ := withAdmin(t, "word")
	now := time.Now()
	a.now = func() time.Time { return now }
	cookie := signInAs(t, a, "admin", "word")

	now = now.Add(SessionTTL - time.Minute)
	if !a.UserIsLoggedIn(requestWith(cookie)) {
		t.Fatal("login expired early")
	}
	now = now.Add(2 * time.Minute)
	if a.UserIsLoggedIn(requestWith(cookie)) {
		t.Fatal("expired login accepted")
	}
}

func TestLoginsSurviveRestart(t *testing.T) {
	a, d := withAdmin(t, "word")
	cookie := signInAs(t, a, "admin", "word")

	b := newManager(t, d)
	if !b.UserIsLoggedIn(requestWith(cookie)) {
		t.Fatal("login lost across a restart")
	}
	// The file holds a hash of the token, never the token itself
	all, err := d.Export([]string{LoginBucket, UserBucket})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(all)
	if strings.Contains(string(raw), cookie.Value) || strings.Contains(string(raw), `"word"`) {
		t.Error("raw token or password stored in the settings file")
	}
}

func TestPasswordChangeEndsOtherLogins(t *testing.T) {
	a, _ := withAdmin(t, "first")
	here := signInAs(t, a, "admin", "first")
	elsewhere := signInAs(t, a, "admin", "first")

	if err := a.ChangePassword(requestWith(here), "nope", "second one"); err == nil {
		t.Fatal("password changed with a wrong old password")
	}
	if err := a.ChangePassword(requestWith(here), "first", "abc"); err == nil {
		t.Fatal("password with 3 characters accepted")
	}
	if err := a.ChangePassword(requestWith(nil), "first", "second one"); err == nil {
		t.Fatal("password changed without a login")
	}
	if err := a.ChangePassword(requestWith(here), "first", "second one"); err != nil {
		t.Fatal(err)
	}
	if !a.UserIsLoggedIn(requestWith(here)) {
		t.Fatal("the browser that changed the password was logged out")
	}
	if a.UserIsLoggedIn(requestWith(elsewhere)) {
		t.Fatal("another login survived the password change")
	}
	if signInAs(t, a, "admin", "first") != nil || signInAs(t, a, "admin", "second one") == nil {
		t.Fatal("password change not applied")
	}
	if err := a.ConfirmPassword(requestWith(here), "second one"); err != nil {
		t.Fatalf("ConfirmPassword refused the right password: %v", err)
	}
	if err := a.ConfirmPassword(requestWith(here), "first"); !errors.Is(err, ErrWrongOwnPassword) {
		t.Fatalf("ConfirmPassword with the old password: %v", err)
	}
}

func TestSetPassword(t *testing.T) {
	a := newManager(t, openDB(t, filepath.Join(t.TempDir(), "dezkvm.db")))
	if a.HasAdmin() {
		t.Fatal("new settings file has an admin")
	}
	if name, err := a.SetPassword("toby", "word"); err != nil || name != "toby" {
		t.Fatalf("first admin: %q %v", name, err)
	}
	cookie := signInAs(t, a, "toby", "word")
	if name, err := a.SetPassword("", "other word"); err != nil || name != "toby" {
		t.Fatalf("without a name the first admin is meant: %q %v", name, err)
	}
	if a.UserIsLoggedIn(requestWith(cookie)) || signInAs(t, a, "toby", "other word") == nil {
		t.Fatal("password not replaced")
	}
	if _, err := a.SetPassword("nobody", "word"); err == nil {
		t.Fatal("a second admin was created by a typo")
	}
	for _, bad := range []string{"", "abc", strings.Repeat("x", 73)} {
		if _, err := a.SetPassword("", bad); err == nil {
			t.Errorf("password with %d characters accepted", len(bad))
		}
	}
	if _, err := a.SetPassword("", "日本語字"); err != nil {
		t.Errorf("4 characters in another script refused: %v", err)
	}
}

func TestLoginCountBounded(t *testing.T) {
	a, _ := withAdmin(t, "word")
	admin := a.firstAdminLocked().ID
	for i := 0; i < maxSessions+10; i++ {
		if _, err := a.createLogin(admin); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.logins) > maxSessions {
		t.Fatalf("%d logins kept, limit %d", len(a.logins), maxSessions)
	}
}

func TestSetup(t *testing.T) {
	a := newManager(t, openDB(t, filepath.Join(t.TempDir(), "dezkvm.db")))
	finish := func(name, password string) (*http.Cookie, error) {
		rec := httptest.NewRecorder()
		err := a.FinishSetup(rec, httptest.NewRequest(http.MethodPost, "/", nil), name, password)
		return cookieOf(rec), err
	}
	if _, err := finish("toby", "abc"); err == nil {
		t.Fatal("short password accepted")
	}
	if _, err := finish("to by", "word"); err == nil {
		t.Fatal("user name with a space accepted")
	}
	cookie, err := finish("toby", "my word")
	if err != nil || !a.UserIsLoggedIn(requestWith(cookie)) {
		t.Fatalf("setup: %v", err)
	}
	if _, err := finish("eve", "word"); err != ErrSetupDone {
		t.Fatalf("second setup: %v", err)
	}
}

func TestPermissions(t *testing.T) {
	a, d := withAdmin(t, "word")
	hash, _ := hashPassword("op word")
	d.Put(UserBucket, "op", User{ID: "op", Name: "op", Role: RoleOperator, Password: hash,
		Ports: map[string][]Permission{"one": {See, Input}, "two": {See}, AllPorts: {Files}}})
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, r *http.Request) {}
	a.Handle(mux, "/see/{uuid}", Port(See), ok)
	a.Handle(mux, "/input/{uuid}", Port(Input), ok)
	a.Handle(mux, "/prefs/{uuid}", ReadWrite(Port(See), Port(Input)), ok)
	a.Handle(mux, "/power/{uuid}", Port(Power), ok)
	a.Handle(mux, "/switch", PortField(Files), ok)
	a.Handle(mux, "/resolution", PortField(Input), ok)
	a.Handle(mux, "/iso", AnyPort(Power), ok)
	a.Handle(mux, "/host", Host(Administration), ok)
	a.Handle(mux, "/terminal", Host(Terminal), ok)
	a.Handle(mux, "/list", SignedIn, ok)

	admin, op := signInAs(t, a, "admin", "word"), signInAs(t, a, "op", "op word")
	for _, c := range []struct {
		method, path, field string
		operator            int
	}{
		{"GET", "/see/one", "", 200},
		{"GET", "/see/three", "", 403},
		{"GET", "/input/one", "", 200},
		{"GET", "/input/two", "", 403},
		{"GET", "/prefs/two", "", 200},
		{"POST", "/prefs/two", "", 403},
		{"POST", "/power/one", "", 403},
		{"POST", "/switch", "three", 200},
		{"POST", "/resolution", "one", 200},
		{"POST", "/resolution", "two", 403},
		{"POST", "/resolution", "", 403},
		{"POST", "/resolution", AllPorts, 403},
		{"POST", "/iso", "", 403},
		{"GET", "/host", "", 403},
		{"GET", "/terminal", "", 403},
		{"GET", "/list", "", 200},
	} {
		for who, cookie := range map[string]*http.Cookie{"admin": admin, "op": op, "nobody": nil} {
			want := map[string]int{"admin": 200, "op": c.operator, "nobody": 401}[who]
			req := httptest.NewRequest(c.method, c.path, strings.NewReader(url.Values{"uuid": {c.field}}.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if cookie != nil {
				req.AddCookie(cookie)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Errorf("%s %s %s (%s): %d, want %d", who, c.method, c.path, c.field, rec.Code, want)
			}
		}
	}
}

func TestCheckBackupUsers(t *testing.T) {
	_, d := withAdmin(t, "word")
	all, _ := d.Export([]string{UserBucket})
	if err := CheckBackupUsers(all[UserBucket]); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{}`, `7`, `{"name":"x","role":"admin","password":"plain"}`, `{"name":"x","role":"operator","password":"plain"}`} {
		if CheckBackupUsers(map[string]json.RawMessage{"u": json.RawMessage(bad)}) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if CheckBackupUsers(nil) == nil {
		t.Error("accepted a backup without users")
	}
}

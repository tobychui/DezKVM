package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var onlySee = map[string][]Permission{"one": {See}}

func TestAccounts(t *testing.T) {
	a, d := withAdmin(t, "word")
	admin := a.FindUser("admin")
	add := func(c Account) User {
		t.Helper()
		u, err := a.AddUser(c)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	op := add(Account{Name: " Ben ", Role: RoleOperator, Password: "ben's word", Terminal: true, Ports: map[string][]Permission{"one": {See, Input}, "two": {}}})
	if op.Name != "Ben" || len(op.Ports) != 1 {
		t.Fatalf("%+v", op)
	}
	for what, c := range map[string]Account{
		"the same name":        {Name: "ben", Role: RoleOperator, Password: "word"},
		"no name":              {Role: RoleOperator, Password: "word"},
		"no password":          {Name: "carl", Role: RoleOperator},
		"no role":              {Name: "carl", Password: "word"},
		"an unknown right":     {Name: "carl", Role: RoleOperator, Password: "word", Ports: map[string][]Permission{"one": {See, "root"}}},
		"terminal on a port":   {Name: "carl", Role: RoleOperator, Password: "word", Ports: map[string][]Permission{"one": {See, Terminal}}},
		"input without seeing": {Name: "carl", Role: RoleOperator, Password: "word", Ports: map[string][]Permission{"one": {Input}}},
	} {
		if _, err := a.AddUser(c); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}

	// The last admin stays
	if _, _, err := a.DeleteUser(nil, admin.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("the last admin was removed: %v", err)
	}
	if _, err := a.ChangeUser(nil, admin.ID, Account{Name: "admin", Role: RoleOperator}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("the last admin is an operator: %v", err)
	}
	second := add(Account{Name: "anna", Role: RoleAdmin, Password: "word", Ports: onlySee, Terminal: true})
	if second.Ports != nil || second.Terminal {
		t.Fatalf("an admin with limits: %+v", second)
	}
	// Nobody gives up the own account by accident
	if _, _, err := a.DeleteUser(admin, admin.ID); err == nil {
		t.Fatal("removed the own account")
	}
	if _, err := a.ChangeUser(admin, admin.ID, Account{Name: "admin", Role: RoleOperator}); err == nil {
		t.Fatal("gave up the own role")
	}
	if _, err := a.ChangeUser(admin, admin.ID, Account{Name: "admin", Role: RoleAdmin, Password: "new word"}); err == nil {
		t.Fatal("changed the own password without the old one")
	}
	if _, err := a.ChangeUser(admin, admin.ID, Account{Name: "boss", Role: RoleAdmin}); err != nil {
		t.Fatal(err)
	}

	// A change without a password keeps it and the logins
	cookie := signInAs(t, a, "ben", "ben's word")
	if _, err := a.ChangeUser(admin, op.ID, Account{Name: "boss", Role: RoleOperator}); err == nil {
		t.Fatal("two users with one name")
	}
	if _, err := a.ChangeUser(admin, op.ID, Account{Name: "benjamin", Role: RoleOperator, Ports: onlySee}); err != nil {
		t.Fatal(err)
	}
	if u := a.UserOf(requestWith(cookie)); u == nil || u.Name != "benjamin" || u.May(Input, "one") || !u.May(See, "one") || u.May(Terminal, "") {
		t.Fatalf("after the change: %+v", u)
	}
	if _, err := a.ChangeUser(admin, op.ID, Account{Name: "benjamin", Role: RoleOperator, Ports: onlySee, Password: "another"}); err != nil {
		t.Fatal(err)
	}
	if a.UserOf(requestWith(cookie)) != nil || signInAs(t, a, "benjamin", "ben's word") != nil {
		t.Fatal("the old password still works")
	}

	// The tokens go with the user, also after a restart
	cookie = signInAs(t, a, "benjamin", "another")
	owner := a.UserOf(requestWith(cookie))
	if _, _, err := a.CreateToken(owner, Token{Name: "bot", Ports: map[string][]Permission{"one": {See, Input}}}); err == nil {
		t.Fatal("a token with more than its owner may do")
	}
	secret, _, err := a.CreateToken(owner, Token{Name: "bot", Ports: onlySee})
	if err != nil {
		t.Fatal(err)
	}
	_, ended, err := a.DeleteUser(admin, op.ID)
	if err != nil || len(ended) != 1 || ended[0].Name != "bot" {
		t.Fatalf("%+v, %v", ended, err)
	}
	r := requestWith(nil)
	r.Header.Set("Authorization", "Bearer "+secret)
	for _, m := range []*AuthManager{a, newManager(t, d)} {
		if m.UserOf(requestWith(cookie)) != nil || m.AgentOf(r) != nil || m.HasTokens(AgentToken) || len(m.Users()) != 2 {
			t.Fatal("something of the removed user is left")
		}
	}
	if _, _, err := a.DeleteUser(admin, op.ID); err == nil {
		t.Fatal("removed twice")
	}
}

// TestTokenFollowsItsOwner checks that a token loses what its owner loses.
func TestTokenFollowsItsOwner(t *testing.T) {
	a, _ := withAdmin(t, "word")
	u, err := a.AddUser(Account{Name: "ben", Role: RoleOperator, Password: "word", Ports: map[string][]Permission{"one": {See, Input}}})
	if err != nil {
		t.Fatal(err)
	}
	secret, _, err := a.CreateToken(&u, Token{Name: "bot", Ports: map[string][]Permission{"one": {See, Input}}})
	if err != nil {
		t.Fatal(err)
	}
	r := requestWith(nil)
	r.Header.Set("Authorization", "Bearer "+secret)
	if !a.AgentOf(r).May(Input, "one") {
		t.Fatal("the token does not work")
	}
	if _, err := a.ChangeUser(nil, u.ID, Account{Name: "ben", Role: RoleOperator, Ports: onlySee}); err != nil {
		t.Fatal(err)
	}
	if agent := a.AgentOf(r); agent.May(Input, "one") || !agent.May(See, "one") {
		t.Fatal("the token kept what its owner lost")
	}
}

func TestFollow(t *testing.T) {
	a, _ := withAdmin(t, "word")
	ben, err := a.AddUser(Account{Name: "ben", Role: RoleOperator, Password: "word", Ports: map[string][]Permission{"one": {See, Input}}})
	if err != nil {
		t.Fatal(err)
	}
	may := func(p Permission) func(*User) bool { return func(u *User) bool { return u.May(p, "one") } }
	follow := func(login string, p Permission) context.Context {
		ctx, release := a.Follow(context.Background(), login, may(p))
		t.Cleanup(release)
		return ctx
	}
	first, second := signInAs(t, a, "ben", "word"), signInAs(t, a, "ben", "word")
	loginOf := func(c *http.Cookie) string { return a.LoginOf(requestWith(c)) }
	see, input, other := follow(loginOf(first), See), follow(loginOf(first), Input), follow(loginOf(second), See)

	if _, err := a.ChangeUser(nil, ben.ID, Account{Name: "ben", Role: RoleOperator, Ports: onlySee}); err != nil {
		t.Fatal(err)
	}
	if see.Err() != nil || other.Err() != nil || context.Cause(input) != ErrTakenAway {
		t.Fatalf("after taking the keyboard away: %v, %v, %v", see.Err(), other.Err(), context.Cause(input))
	}
	if ctx := follow(loginOf(first), Input); context.Cause(ctx) != ErrTakenAway {
		t.Fatal("it was not checked at the start")
	}
	r := requestWith(first)
	if err := a.LogoutUser(httptest.NewRecorder(), r); err != nil {
		t.Fatal(err)
	}
	if context.Cause(see) != ErrLoggedOut || other.Err() != nil {
		t.Fatalf("after the logout: %v, %v", context.Cause(see), other.Err())
	}
	if _, _, err := a.DeleteUser(nil, ben.ID); err != nil {
		t.Fatal(err)
	}
	if context.Cause(other) != ErrLoggedOut {
		t.Fatal("the user is gone, but not what was open")
	}

	// A login that runs out
	cookie := signInAs(t, a, "admin", "word")
	a.mu.Lock()
	key := loginOfLocked(cookie)
	l := a.logins[key]
	l.Expires = time.Now().Add(50 * time.Millisecond)
	a.logins[key] = l
	a.mu.Unlock()
	ctx := follow(key, See)
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("still open after the login ran out")
	}

	ctx, release := a.Follow(context.Background(), loginOf(signInAs(t, a, "admin", "word")), may(See))
	release()
	if cause := context.Cause(ctx); cause != context.Canceled {
		t.Fatalf("released: %v", cause)
	}
}

func loginOfLocked(c *http.Cookie) string { return hashToken(c.Value) }

// TestOpenRequestsEnd checks uploads and downloads that do not look at the
// context of their request.
func TestOpenRequestsEnd(t *testing.T) {
	a, _ := withAdmin(t, "word")
	ben, err := a.AddUser(Account{Name: "ben", Role: RoleOperator, Password: "word", Ports: map[string][]Permission{"one": {See, Files}}})
	if err != nil {
		t.Fatal(err)
	}
	running, over := make(chan struct{}, 2), make(chan error, 2)
	mux := http.NewServeMux()
	a.Handle(mux, "POST /upload/{uuid}", Port(Files), func(w http.ResponseWriter, r *http.Request) {
		running <- struct{}{}
		_, err := io.Copy(io.Discard, r.Body)
		over <- err
		http.Error(w, "cut off", http.StatusBadRequest)
	})
	a.Handle(mux, "GET /download/{uuid}", Port(Files), func(w http.ResponseWriter, r *http.Request) {
		running <- struct{}{}
		var err error
		for err == nil {
			_, err = w.Write(make([]byte, 64<<10))
		}
		over <- err
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	cookie := signInAs(t, a, "ben", "word")
	send := func(method, path string, body io.Reader) *http.Request {
		r, _ := http.NewRequest(method, srv.URL+path, body)
		r.AddCookie(cookie)
		return r
	}
	body, more := io.Pipe()
	defer more.Close()
	go func() { _, _ = more.Write([]byte("the first part")) }()
	answer := make(chan string, 1)
	go func() {
		resp, err := srv.Client().Do(send("POST", "/upload/one", body))
		if err != nil {
			answer <- err.Error()
			return
		}
		defer resp.Body.Close()
		answer <- resp.Status
	}()
	resp, err := srv.Client().Do(send("GET", "/download/one", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	go func() { _, _ = io.Copy(io.Discard, resp.Body) }()
	<-running
	<-running
	if _, err := a.ChangeUser(nil, ben.ID, Account{Name: "ben", Role: RoleOperator, Ports: onlySee}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case err := <-over:
			if err == nil {
				t.Error("it was complete")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("still running")
		}
	}
	if text := <-answer; !strings.HasPrefix(text, "400") && !strings.Contains(text, "EOF") && !strings.Contains(text, "reset") {
		t.Errorf("the upload got %q", text)
	}
}

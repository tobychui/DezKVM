package auth

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func agentWith(a *AuthManager, header string) *Agent {
	r := httptest.NewRequest("POST", "/mcp", nil)
	r.Header.Set("Authorization", header)
	return a.AgentOf(r)
}

func TestTokens(t *testing.T) {
	d := openDB(t, filepath.Join(t.TempDir(), "dezkvm.db"))
	a := newManager(t, d)
	admin, err := a.createUserLocked("anna", "password", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	ben, err := a.createUserLocked("ben", "password", RoleOperator)
	if err != nil {
		t.Fatal(err)
	}
	ben.Ports = map[string][]Permission{"p1": {See, Input}}
	if a.HasTokens(AgentToken) {
		t.Fatal("tokens out of nothing")
	}

	for name, bad := range map[string]Token{
		"no name":                 {Ports: map[string][]Permission{"p1": {See}}},
		"no port":                 {Name: "x"},
		"nothing on a port":       {Name: "x", Ports: map[string][]Permission{"p1": {}}},
		"input without see":       {Name: "x", Ports: map[string][]Permission{"p1": {Input}}},
		"terminal":                {Name: "x", Ports: map[string][]Permission{"p1": {See, Terminal}}},
		"more than the owner may": {Name: "x", Ports: map[string][]Permission{"p1": {See, Power}}},
		"all ports":               {Name: "x", Ports: map[string][]Permission{AllPorts: {See}}},
	} {
		if _, _, err := a.CreateToken(ben, bad); err == nil {
			t.Errorf("%s: the token was made", name)
		}
	}

	secret, token, err := a.CreateToken(ben, Token{Name: " Claude ", Ports: map[string][]Permission{"p1": {See, Input}, "p2": nil}})
	if err != nil {
		t.Fatal(err)
	}
	if token.Name != "Claude" || strings.Contains(token.Hash, secret) || !a.HasTokens(AgentToken) {
		t.Fatalf("token %+v", token)
	}
	if _, _, err := a.CreateToken(ben, Token{Name: "claude", Ports: token.Ports}); err == nil {
		t.Error("two agents with the same name")
	}
	for _, wrong := range []string{"", secret, "Basic " + secret, "Bearer ", "Bearer " + secret + "x", "Bearer " + token.Hash, "Bearer " + token.ID} {
		if agentWith(a, wrong) != nil {
			t.Errorf("%q was let in", wrong)
		}
	}

	if err := a.Reload(); err != nil { // as after a restart
		t.Fatal(err)
	}
	agent := agentWith(a, "bearer "+secret)
	if agent == nil || agent.Token.LastUsed.IsZero() || agent.Owner.Name != "ben" {
		t.Fatalf("agent %+v", agent)
	}
	a.users[ben.ID].Ports = map[string][]Permission{"p1": {See, Input}, "p2": {See}}
	if !agent.May(See, "p1") || !agent.May(Input, "p1") || agent.May(Files, "p1") || agent.May(See, "p2") || agent.May(See, "") || agent.May(Terminal, "p1") {
		t.Fatal("wrong permissions")
	}
	// The owner loses a permission, so the token does too
	a.users[ben.ID].Ports = map[string][]Permission{"p1": {See}}
	if agent = agentWith(a, "Bearer "+secret); !agent.May(See, "p1") || agent.May(Input, "p1") {
		t.Fatal("the token allows more than its owner may do")
	}

	if len(a.Tokens(admin, AgentToken)) != 1 || len(a.Tokens(ben, AgentToken)) != 1 {
		t.Fatal("the token is not listed")
	}
	carl, _ := a.createUserLocked("carl", "password", RoleOperator)
	if _, err := a.DeleteToken(carl, token.ID); err == nil || len(a.Tokens(carl, AgentToken)) != 0 {
		t.Fatal("someone else could see or delete the token")
	}
	if _, err := a.DeleteToken(admin, token.ID); err != nil {
		t.Fatal(err)
	}
	if agentWith(a, "Bearer "+secret) != nil {
		t.Fatal("a deleted token still works")
	}

	// A token ends with its user
	secret, _, _ = a.CreateToken(admin, Token{Name: "x", Ports: map[string][]Permission{AllPorts: {See}}})
	if err := d.Delete(UserBucket, admin.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	if agentWith(a, "Bearer "+secret) != nil || a.HasTokens(AgentToken) {
		t.Fatal("the token of a deleted user still works")
	}
}

// TestKindsOfTokens keeps agents and scripts apart.
func TestKindsOfTokens(t *testing.T) {
	a := newManager(t, openDB(t, filepath.Join(t.TempDir(), "dezkvm.db")))
	admin, _ := a.createUserLocked("anna", "password", RoleAdmin)
	ports := map[string][]Permission{AllPorts: {See, Power}}
	secret, key, err := a.CreateToken(admin, Token{Name: "backup", Kind: ScriptToken, Ports: ports})
	if err != nil || !key.NoApproval {
		t.Fatalf("%+v, %v: a script cannot wait for a person", key, err)
	}
	if a.HasTokens(AgentToken) || !a.HasTokens(ScriptToken) || len(a.Tokens(admin, AgentToken)) != 0 || len(a.Tokens(admin, ScriptToken)) != 1 {
		t.Fatal("the key of a script counts as an agent")
	}
	if _, _, err := a.CreateToken(admin, Token{Name: "Backup", Ports: ports}); err == nil {
		t.Fatal("an agent has the name of a script, nobody can tell them apart in the log")
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	if agent := agentWith(a, "Bearer "+secret); agent == nil || agent.Token.Kind != ScriptToken {
		t.Fatalf("after a restart: %+v", agent)
	}
}

func TestLastUseIsStoredOnceAMinute(t *testing.T) {
	a := newManager(t, openDB(t, filepath.Join(t.TempDir(), "dezkvm.db")))
	now := time.Now()
	a.now = func() time.Time { return now }
	admin, _ := a.createUserLocked("anna", "password", RoleAdmin)
	secret, _, _ := a.CreateToken(admin, Token{Name: "x", Ports: map[string][]Permission{AllPorts: {See}}})
	first := agentWith(a, "Bearer "+secret).Token.LastUsed
	now = now.Add(30 * time.Second)
	if again := agentWith(a, "Bearer "+secret).Token.LastUsed; again != first {
		t.Fatal("stored too often")
	}
	now = now.Add(time.Minute)
	if again := agentWith(a, "Bearer "+secret).Token.LastUsed; !again.After(first) {
		t.Fatal("not stored any more")
	}
}

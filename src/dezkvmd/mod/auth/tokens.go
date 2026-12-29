package auth

/*
	tokens.go - access tokens for AI agents (/mcp) and for scripts, where the
	page calls them API keys (/api/automation/v1)

	A token belongs to the user who made it. It never allows more than that
	user may do, and ends with the user. Only its SHA-256 is stored, so it can
	be shown once. Tokens are not part of a backup: restoring one must not bring
	back a token that was deleted since.
*/

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// TokenBucket holds the access tokens.
	TokenBucket = "tokens"

	tokenPrefix = "dezkvm_" // so that people and secret scanners recognize it
	maxTokens   = 64        // per user
	// lastUsedEvery is how exact the stored time of the last use is.
	lastUsedEvery = time.Minute
)

// AgentPermissions are those that a token can have, all of them per port.
var AgentPermissions = []Permission{See, Input, Files, Power}

// TokenKind says who uses a token. One for agents does not work for scripts,
// and the other way round.
type TokenKind string

const (
	AgentToken  TokenKind = ""
	ScriptToken TokenKind = "script"
)

// Token lets an agent or a script use some ports.
type Token struct {
	ID    string                  `json:"id"`
	Kind  TokenKind               `json:"kind,omitempty"`
	Name  string                  `json:"name"`
	User  string                  `json:"user"` // ID of its owner
	Hash  string                  `json:"hash"` // SHA-256
	Ports map[string][]Permission `json:"ports"`
	// NoApproval lets the agent use Power without asking a person. Scripts
	// never ask: whoever makes the key decides.
	NoApproval bool      `json:"no_approval,omitempty"`
	Created    time.Time `json:"created"`
	LastUsed   time.Time `json:"last_used,omitzero"`
}

// Agent is a request with an access token, also that of a script.
type Agent struct {
	Token *Token
	Owner *User
}

// May reports whether both the token and its owner have the permission.
func (a *Agent) May(p Permission, port string) bool {
	return a != nil && port != "" && slices.Contains(AgentPermissions, p) &&
		(has(a.Token.Ports[AllPorts], p) || has(a.Token.Ports[port], p)) && a.Owner.May(p, port)
}

// Wants reports whether the token has the permission for any port, and its
// owner too.
func (a *Agent) Wants(p Permission) bool {
	for port, given := range a.Token.Ports {
		if has(given, p) && (a.Owner.May(p, port) || port == AllPorts && a.Owner.MayOnAnyPort(p)) {
			return true
		}
	}
	return false
}

// CheckPorts reports why these permissions make no sense.
func CheckPorts(ports map[string][]Permission) error {
	if len(ports) > 256 {
		return errors.New("too many ports")
	}
	for port, given := range ports {
		if port == "" || len(port) > 64 {
			return errors.New("there is a port without an ID")
		}
		for _, p := range given {
			if !slices.Contains(AgentPermissions, p) {
				return errors.New("there is no permission \"" + string(p) + "\" for a port")
			}
		}
		if len(given) > 0 && !has(given, See) {
			return errors.New("every other permission on a port also needs the one to see it")
		}
	}
	return nil
}

func (a *AuthManager) loadTokensLocked() error {
	a.tokens = map[string]*Token{}
	var stale []string
	err := a.db.Each(TokenBucket, func(key string, value json.RawMessage) error {
		t := &Token{}
		if json.Unmarshal(value, t) != nil || a.users[t.User] == nil {
			stale = append(stale, key)
			return nil
		}
		a.tokens[key] = t
		return nil
	})
	if err != nil {
		return err
	}
	return a.db.Delete(TokenBucket, stale...)
}

// CreateToken makes a token for the user. The secret cannot be read again.
func (a *AuthManager) CreateToken(owner *User, t Token) (secret string, created Token, err error) {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" || len([]rune(t.Name)) > 64 {
		return "", t, errors.New("the name needs 1 to 64 characters")
	}
	if err := CheckPorts(t.Ports); err != nil {
		return "", t, err
	}
	for port, given := range t.Ports {
		if len(given) == 0 {
			delete(t.Ports, port)
		}
		for _, p := range given {
			if !owner.May(p, port) {
				return "", t, errors.New("a token cannot allow more than you may do yourself")
			}
		}
	}
	if len(t.Ports) == 0 {
		return "", t, errors.New("choose at least one port that it may see")
	}
	t.NoApproval = t.NoApproval || t.Kind == ScriptToken
	random, err := newToken()
	if err != nil {
		return "", t, err
	}
	secret = tokenPrefix + random
	t.ID, t.User, t.Hash, t.Created, t.LastUsed = uuid.NewString(), owner.ID, hashToken(secret), a.now().UTC(), time.Time{}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.users[owner.ID] == nil {
		return "", t, errors.New("the user does not exist any more")
	}
	mine := 0
	for _, other := range a.tokens {
		if other.User == owner.ID {
			mine++
			if strings.EqualFold(other.Name, t.Name) {
				return "", t, errors.New("you have an agent or an API key with this name already")
			}
		}
	}
	if mine >= maxTokens {
		return "", t, errors.New("there are too many agents and API keys, remove one that is not used any more")
	}
	if err := a.db.Put(TokenBucket, t.ID, t); err != nil {
		return "", t, err
	}
	a.tokens[t.ID] = &t
	return secret, t, nil
}

// Tokens lists the tokens of a user, the oldest first. An admin gets all.
func (a *AuthManager) Tokens(u *User, kind TokenKind) []Token {
	a.mu.Lock()
	defer a.mu.Unlock()
	list := []Token{}
	for _, t := range a.tokens {
		if t.Kind == kind && (t.User == u.ID || u.Role == RoleAdmin) {
			list = append(list, *t)
		}
	}
	slices.SortFunc(list, func(x, y Token) int { return x.Created.Compare(y.Created) })
	return list
}

// HasTokens reports whether anybody of this kind may connect.
func (a *AuthManager) HasTokens(kind TokenKind) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.tokens {
		if t.Kind == kind {
			return true
		}
	}
	return false
}

// HasToken reports whether the token was not deleted yet.
func (a *AuthManager) HasToken(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.tokens[id] != nil
}

// DeleteToken ends a token. Users can only delete their own, admins all.
func (a *AuthManager) DeleteToken(u *User, id string) (Token, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.tokens[id]
	if t == nil || t.User != u.ID && u.Role != RoleAdmin {
		return Token{}, errors.New("this access token does not exist any more")
	}
	if err := a.db.Delete(TokenBucket, id); err != nil {
		return Token{}, err
	}
	delete(a.tokens, id)
	return *t, nil
}

// AgentOf returns the agent that sent the request, nil without a valid access
// token.
func (a *AuthManager) AgentOf(r *http.Request) *Agent {
	scheme, secret, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	secret = strings.TrimSpace(secret)
	if !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(secret, tokenPrefix) || len(secret) > 128 {
		return nil
	}
	hash := hashToken(secret) // the time to find it says nothing about the token
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, t := range a.tokens {
		if t.Hash != hash || a.users[t.User] == nil {
			continue
		}
		if now := a.now().UTC(); now.Sub(t.LastUsed) >= lastUsedEvery {
			next := *t
			next.LastUsed = now
			a.tokens[id], t = &next, &next
			if err := a.db.Put(TokenBucket, id, next); err != nil {
				a.logf("Auth: could not store when a token was used: %v", err)
			}
		}
		return &Agent{Token: t, Owner: a.users[t.User]}
	}
	return nil
}

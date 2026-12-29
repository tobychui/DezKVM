package auth

/*
	auth - users, logins and the permission check of every request

	A login issues a random token (32 bytes from crypto/rand) in the
	dezkvm_auth cookie. The server keeps only the SHA-256 of each token, with
	its user and expiry, in memory and in the settings file, so logins survive
	a restart and a leaked settings file cannot be replayed as a cookie. Logout
	and password changes end logins on the server.
*/

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"imuslab.com/dezkvm/dezkvmd/mod/db"
)

// LogFunc is a function type for logging.
type LogFunc func(format string, v ...interface{})

// Options holds configuration for AuthManager.
type Options struct {
	DB  *db.DB
	Log LogFunc
}

// login is one signed-in browser.
type login struct {
	User    string    `json:"user"`
	Expires time.Time `json:"expires"`
}

// AuthManager handles users, logins and permissions.
type AuthManager struct {
	db  *db.DB
	log LogFunc

	mu      sync.Mutex
	users   map[string]*User       // entries are replaced, never changed
	logins  map[string]login       // sha256(token) hex -> login
	tokens  map[string]*Token      // by ID, entries are replaced, never changed
	follows map[*followed]struct{} // what is open now

	verifyMu sync.Mutex // one bcrypt comparison at a time, they need the CPU
	limit    limiter

	now func() time.Time // swappable in tests
}

const (
	// LoginBucket holds the logins. It never goes into a backup.
	LoginBucket = "logins"

	// CookieName is the session cookie.
	CookieName = "dezkvm_auth"
	// SessionTTL is how long a login lasts.
	SessionTTL = 24 * time.Hour
	// maxSessions bounds the stored logins; the oldest are dropped.
	maxSessions = 64

	bcryptCost = bcrypt.DefaultCost
)

// ErrWrongPassword is returned for a wrong user name or password.
var ErrWrongPassword = errors.New("wrong user name or password")

// ErrWrongOwnPassword is returned when the user was asked for the own password
// again and it was wrong.
var ErrWrongOwnPassword = errors.New("the password is wrong")

// NewAuthManager loads the users and logins.
func NewAuthManager(opt Options) (*AuthManager, error) {
	if opt.DB == nil {
		return nil, errors.New("DB instance is required")
	}
	a := &AuthManager{db: opt.DB, log: opt.Log, now: time.Now, follows: map[*followed]struct{}{}}
	if err := a.Reload(); err != nil {
		return nil, err
	}
	return a, nil
}

// Reload reads users, logins and access tokens again, after a backup was restored.
func (a *AuthManager) Reload() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.loadUsersLocked(); err != nil {
		return err
	}
	a.logins = map[string]login{}
	var stale []string
	err := a.db.Each(LoginBucket, func(key string, value json.RawMessage) error {
		var l login
		if json.Unmarshal(value, &l) != nil || !l.Expires.After(a.now()) || a.users[l.User] == nil {
			stale = append(stale, key)
			return nil
		}
		a.logins[key] = l
		return nil
	})
	if err != nil {
		return err
	}
	if err := a.db.Delete(LoginBucket, stale...); err != nil {
		return err
	}
	if err := a.loadTokensLocked(); err != nil {
		return err
	}
	a.recheckLocked()
	return nil
}

func (a *AuthManager) logf(format string, v ...interface{}) {
	if a.log != nil {
		a.log(format, v...)
	}
}

/* ------------------------------------------------------------ password */

// unknownUserHash is compared against when the user does not exist, so the
// answer takes as long as for an existing one.
var unknownUserHash = sync.OnceValue(func() []byte {
	hash, _ := bcrypt.GenerateFromPassword([]byte("no such user"), bcryptCost)
	return hash
})

// verify checks a password against a user, nil for an unknown one. It returns
// ErrWrongPassword, or *TooManyTries without checking anything.
func (a *AuthManager) verify(r *http.Request, u *User, password string) error {
	address := addressOf(r)
	if wait := a.limit.begin(address, a.now()); wait > 0 {
		return &TooManyTries{Wait: wait}
	}
	hash := unknownUserHash()
	if u != nil {
		hash = []byte(u.Password)
	}
	a.verifyMu.Lock()
	ok := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil && u != nil
	a.verifyMu.Unlock()
	if !ok {
		a.logf("Auth: wrong password from %s", r.RemoteAddr)
		return ErrWrongPassword
	}
	a.limit.right(address)
	return nil
}

// ConfirmPassword checks the password of the user who sent the request, for
// actions that ask for it again. It returns ErrWrongOwnPassword or
// *TooManyTries.
func (a *AuthManager) ConfirmPassword(r *http.Request, password string) error {
	u := a.UserOf(r)
	if u == nil {
		return errors.New("not logged in")
	}
	err := a.verify(r, u, password)
	if errors.Is(err, ErrWrongPassword) {
		return ErrWrongOwnPassword
	}
	return err
}

// ChangePassword changes the password of the user who sent the request and
// ends all other logins of that user.
func (a *AuthManager) ChangePassword(r *http.Request, oldPassword, newPassword string) error {
	u := a.UserOf(r)
	if u == nil {
		return errors.New("not logged in")
	}
	if err := CheckPassword(newPassword); err != nil {
		return err
	}
	if err := a.ConfirmPassword(r, oldPassword); err != nil {
		return err
	}
	return a.storePassword(u.ID, newPassword, tokenOf(r))
}

/* -------------------------------------------------------------- logins */

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// createLogin stores a new login and returns its token.
func (a *AuthManager) createLogin(userID string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	key := hashToken(token)
	l := login{User: userID, Expires: a.now().Add(SessionTTL)}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneLocked()
	a.logins[key] = l
	if err := a.db.Put(LoginBucket, key, l); err != nil {
		a.logf("Auth: could not store the login: %v", err)
	}
	return token, nil
}

// dropLocked ends logins by their key. Caller holds a.mu.
func (a *AuthManager) dropLocked(keys ...string) {
	for _, key := range keys {
		delete(a.logins, key)
	}
	if err := a.db.Delete(LoginBucket, keys...); err != nil {
		a.logf("Auth: could not remove a login: %v", err)
	}
	if len(keys) > 0 {
		a.recheckLocked()
	}
}

// pruneLocked drops expired logins, and the oldest ones beyond
// maxSessions - 1 to make room for a new one. Caller holds a.mu.
func (a *AuthManager) pruneLocked() {
	var drop, keep []string
	for key, l := range a.logins {
		if l.Expires.After(a.now()) {
			keep = append(keep, key)
		} else {
			drop = append(drop, key)
		}
	}
	if extra := len(keep) - maxSessions + 1; extra > 0 {
		sort.Slice(keep, func(i, j int) bool {
			return a.logins[keep[i]].Expires.Before(a.logins[keep[j]].Expires)
		})
		drop = append(drop, keep[:extra]...)
	}
	a.dropLocked(drop...)
}

// revokeLoginsLocked ends the logins of a user, except the one with the token
// keep. Caller holds a.mu.
func (a *AuthManager) revokeLoginsLocked(userID, keep string) {
	keepKey := hashToken(keep)
	var drop []string
	for key, l := range a.logins {
		if l.User == userID && key != keepKey {
			drop = append(drop, key)
		}
	}
	a.dropLocked(drop...)
}

func (a *AuthManager) revokeToken(token string) {
	if token == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dropLocked(hashToken(token))
}

/* ---------------------------------------------------------------- HTTP */

func tokenOf(r *http.Request) string {
	cookie, err := r.Cookie(CookieName)
	if err != nil || len(cookie.Value) > 128 {
		return ""
	}
	return cookie.Value
}

// LoginOf names the login that sent the request, without giving away its
// cookie. It is empty without one, and says nothing about whether the login is
// still valid.
func (a *AuthManager) LoginOf(r *http.Request) string {
	if token := tokenOf(r); token != "" {
		return hashToken(token)
	}
	return ""
}

// UserOf returns the user who sent the request, nil if not logged in.
func (a *AuthManager) UserOf(r *http.Request) *User {
	return a.UserOfLogin(a.LoginOf(r))
}

// UserOfLogin returns the user of a login from LoginOf, nil once it has ended.
func (a *AuthManager) UserOfLogin(key string) *User {
	a.mu.Lock()
	defer a.mu.Unlock()
	l, ok := a.logins[key]
	if !ok {
		return nil
	}
	if !l.Expires.After(a.now()) {
		a.dropLocked(key)
		return nil
	}
	return a.users[l.User]
}

// UserIsLoggedIn checks the session cookie of the request.
func (a *AuthManager) UserIsLoggedIn(r *http.Request) bool {
	return a.UserOf(r) != nil
}

func sessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		// Browsers refuse Secure cookies over plain HTTP. The scheme is set
		// when a reverse proxy says that the browser uses HTTPS.
		Secure: r.TLS != nil || r.URL.Scheme == "https",
		// Not sent with cross-site requests: blocks CSRF and cross-site
		// websocket hijacking of the HID / audio / terminal sockets
		SameSite: http.SameSiteLaxMode,
	}
}

// signIn starts a login for the user and sends its cookie.
func (a *AuthManager) signIn(w http.ResponseWriter, r *http.Request, u *User) error {
	// A previous login of this browser is replaced
	a.revokeToken(tokenOf(r))
	token, err := a.createLogin(u.ID)
	if err != nil {
		return err
	}
	http.SetCookie(w, sessionCookie(r, token, int(SessionTTL.Seconds())))
	return nil
}

// LoginUser starts a login if user name and password are correct. Otherwise it
// returns ErrWrongPassword, or *TooManyTries after too many wrong ones.
func (a *AuthManager) LoginUser(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		return errors.New("invalid request")
	}
	a.mu.Lock()
	u := a.userByNameLocked(req.Username)
	a.mu.Unlock()
	if err := a.verify(r, u, req.Password); err != nil {
		return err
	}
	return a.signIn(w, r, u)
}

// LogoutUser ends the login of the request and clears its cookie.
func (a *AuthManager) LogoutUser(w http.ResponseWriter, r *http.Request) error {
	a.revokeToken(tokenOf(r))
	http.SetCookie(w, sessionCookie(r, "", -1))
	return nil
}

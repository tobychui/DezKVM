package auth

/*
	follow.go - ends what is open when it is not allowed any more

	Requests are checked when they come in, but a stream or a websocket can
	stay open for hours. So everything that is open is checked again whenever a
	login ends or an account changes.
*/

import (
	"context"
	"errors"
	"net/http"
	"time"
)

var (
	// ErrLoggedOut is why something ends together with its login.
	ErrLoggedOut = errors.New("the login has ended")
	// ErrTakenAway is why something ends after an admin changed the account.
	ErrTakenAway = errors.New("the permission for this was taken away")
)

// followed is something open that belongs to a login.
type followed struct {
	login string
	may   func(*User) bool
	end   context.CancelCauseFunc
}

// Follow returns a context that ends when the login from LoginOf is over or
// may says no. release has to be called when nothing needs the context any
// more.
func (a *AuthManager) Follow(parent context.Context, login string, may func(*User) bool) (ctx context.Context, release func()) {
	ctx, end := context.WithCancelCause(parent)
	f := &followed{login: login, may: may, end: end}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.follows[f] = struct{}{}
	a.checkLocked(f)
	expiry := time.AfterFunc(a.logins[login].Expires.Sub(a.now()), func() { end(ErrLoggedOut) })
	return ctx, func() {
		expiry.Stop()
		end(nil)
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.follows, f)
	}
}

func (a *AuthManager) checkLocked(f *followed) {
	u := a.users[a.logins[f.login].User]
	switch {
	case u == nil:
		f.end(ErrLoggedOut)
	case !f.may(u):
		f.end(ErrTakenAway)
	}
}

// recheckLocked is called after every change to logins and users.
func (a *AuthManager) recheckLocked() {
	for f := range a.follows {
		a.checkLocked(f)
	}
}

// longAgo is a time in the past, which ends reading and writing at once.
var longAgo = time.Unix(1, 0)

// followRequest runs the handler. When the login ends or the permission is
// taken away, the context of the request ends, and with it uploads and
// downloads that do not look at it. Websockets have to look at it.
func (a *AuthManager) followRequest(w http.ResponseWriter, r *http.Request, need Need, handler http.HandlerFunc) {
	ctx, release := a.Follow(r.Context(), a.LoginOf(r), func(u *User) bool { return need(u, r) })
	defer release()
	stop := context.AfterFunc(ctx, func() {
		if cause := context.Cause(ctx); cause != ErrLoggedOut && cause != ErrTakenAway {
			return // over in the normal way
		}
		if r.Header.Get("Upgrade") != "" {
			return // a websocket says goodbye by itself
		}
		c := http.NewResponseController(w)
		_ = c.SetReadDeadline(longAgo)
		if r.Method == http.MethodGet {
			_ = c.SetWriteDeadline(longAgo) // everything else still gets its answer
		}
	})
	defer stop()
	handler(w, r.WithContext(ctx))
}

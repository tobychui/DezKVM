package auth

/*
	setup.go - creating the first admin on the first-start page

	Whoever opens the page first creates the admin. After that the page is
	closed for good.
*/

import (
	"errors"
	"net/http"
)

// ErrSetupDone is returned when an admin exists already.
var ErrSetupDone = errors.New("this host is already set up")

// FinishSetup creates the first admin and logs the browser in.
func (a *AuthManager) FinishSetup(w http.ResponseWriter, r *http.Request, name, password string) error {
	a.mu.Lock()
	if a.firstAdminLocked() != nil {
		a.mu.Unlock()
		return ErrSetupDone
	}
	u, err := a.createUserLocked(name, password, RoleAdmin)
	a.mu.Unlock()
	if err != nil {
		return err
	}
	a.logf("Auth: %s set up this host from %s", u.Name, r.RemoteAddr)
	return a.signIn(w, r, u)
}

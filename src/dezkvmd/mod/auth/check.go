package auth

/*
	check.go - the one place where requests are checked

	Every API is registered with Handle and a Need, which says what the user
	must be allowed to do for this request. Without a login the answer is 401,
	without the permission 403. follow.go ends the request if that changes.
*/

import (
	"encoding/json"
	"net/http"
)

// Need decides whether the user may send this request.
type Need func(u *User, r *http.Request) bool

// SignedIn lets every user through.
func SignedIn(*User, *http.Request) bool { return true }

// Host needs a permission for the whole host.
func Host(p Permission) Need {
	return func(u *User, _ *http.Request) bool { return u.May(p, "") }
}

// Port needs a permission on the port in the {uuid} part of the path.
func Port(p Permission) Need {
	return func(u *User, r *http.Request) bool { return u.May(p, r.PathValue("uuid")) }
}

// PortField needs a permission on the port in the form field uuid.
func PortField(p Permission) Need {
	return func(u *User, r *http.Request) bool { return u.May(p, r.PostFormValue("uuid")) }
}

// AnyPort needs a permission on at least one port, for things that all ports
// share.
func AnyPort(p Permission) Need {
	return func(u *User, _ *http.Request) bool { return u.MayOnAnyPort(p) }
}

// ReadWrite uses read for GET and HEAD, and write for everything else.
func ReadWrite(read, write Need) Need {
	return func(u *User, r *http.Request) bool {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return read(u, r)
		}
		return write(u, r)
	}
}

// Handle registers handler behind the login and permission check.
func (a *AuthManager) Handle(mux *http.ServeMux, pattern string, need Need, handler http.HandlerFunc) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		u := a.UserOf(r)
		switch {
		case u == nil:
			refuse(w, http.StatusUnauthorized, "not logged in")
		case !need(u, r):
			refuse(w, http.StatusForbidden, "you do not have the permission for this")
		default:
			a.followRequest(w, r, need, handler)
		}
	})
}

func refuse(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

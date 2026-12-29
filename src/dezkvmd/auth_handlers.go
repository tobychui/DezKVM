package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

// handleCheck validates user session
func handleCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ok := authManager.UserIsLoggedIn(r)
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("{\"status\":\"ok\"}"))
}

// handleLogin processes user login
func handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// The name of somebody unknown is left out, it may be a mistyped password
	u := authManager.FindUser(text(peek(r), "username"))
	if err := authManager.LoginUser(w, r); err != nil {
		if u != nil {
			note(u, "", "Tried to log in from "+addressOnly(r.RemoteAddr), err.Error())
		}
		respondError(w, http.StatusUnauthorized, err)
		return
	}
	note(u, "", "Logged in from "+addressOnly(r.RemoteAddr), "")
	respondJSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleLogout processes user logout
func handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	u := authManager.UserOf(r)
	err := authManager.LogoutUser(w, r)
	if err != nil {
		http.Error(w, "Logout failed", http.StatusInternalServerError)
		return
	}
	if u != nil {
		note(u, "", "Logged out", "")
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("{\"status\":\"logged out\"}"))
}

/* ---- First start ---- */

// handleSetupState tells the page whether the host still has to be set up.
func handleSetupState(w http.ResponseWriter, r *http.Request) {
	needed := !authManager.HasAdmin()
	state := map[string]any{"needed": needed}
	if needed {
		state["host_name"] = settingsStore.Host().Name
	}
	respondJSON(w, http.StatusOK, state)
}

type setupRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	HostName string `json:"host_name"`
}

func setupError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, auth.ErrSetupDone) {
		status = http.StatusConflict
	}
	respondError(w, status, err)
}

// handleSetup creates the first admin, names the host and logs in.
func handleSetup(w http.ResponseWriter, r *http.Request) {
	var req setupRequest
	if !readJSON(w, r, &req) {
		return
	}
	if err := settings.CheckName(req.HostName); err != nil {
		respondError(w, http.StatusBadRequest, errors.New("host name: "+err.Error()))
		return
	}
	if err := authManager.FinishSetup(w, r, req.Username, req.Password); err != nil {
		setupError(w, err)
		return
	}
	if _, err := settingsStore.UpdateHost(func(h *settings.Host) { h.Name = req.HostName }); err != nil {
		systemLogger.Info("The host name could not be saved: %v", err) // the user exists, so go on
	}
	note(authManager.FindUser(req.Username), "", "Set up DezKVM", "")
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

/* ---- Own account ---- */

// handleAccount tells the page who is logged in and what it can offer.
func handleAccount(w http.ResponseWriter, r *http.Request) {
	u := authManager.UserOf(r)
	if u == nil {
		respondError(w, http.StatusUnauthorized, errors.New("not logged in"))
		return
	}
	respondJSON(w, http.StatusOK, accountOf(u))
}

// accountOf is what a page needs to know about its user.
func accountOf(u *auth.User) map[string]any {
	return map[string]any{
		"id":             u.ID,
		"name":           u.Name,
		"terminal":       u.May(auth.Terminal, ""),
		"administration": u.May(auth.Administration, ""),
		"ports":          u.Ports,
	}
}

// handleChangePassword changes the own password and ends all other logins.
func handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Old string `json:"old_password"`
		New string `json:"new_password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	err := authManager.ChangePassword(r, req.Old, req.New)
	if errors.Is(err, auth.ErrWrongOwnPassword) {
		respondError(w, http.StatusForbidden, errors.New("the current password is wrong"))
		return
	}
	if err != nil {
		respondError(w, http.StatusBadRequest, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

/* ---- Helpers ---- */

func addressOnly(remote string) string {
	if host, _, err := net.SplitHostPort(remote); err == nil {
		return host
	}
	return remote
}

func respondJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// respondError sends an error for the user to read, as a sentence. After too
// many wrong passwords the status is always 429.
func respondError(w http.ResponseWriter, status int, err error) {
	var wait *auth.TooManyTries
	if errors.As(err, &wait) {
		status = http.StatusTooManyRequests
		w.Header().Set("Retry-After", strconv.Itoa(wait.Seconds()))
	}
	text := err.Error()
	if text != "" {
		text = strings.ToUpper(text[:1]) + text[1:]
	}
	respondJSON(w, status, map[string]string{"error": text})
}

// readJSON reads a small request body, or answers 400.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(v); err != nil {
		respondError(w, http.StatusBadRequest, errors.New("invalid request"))
		return false
	}
	return true
}

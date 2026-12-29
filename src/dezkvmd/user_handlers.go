package main

/*
	user_handlers.go - the accounts, for admins

	  GET    /api/v1/users       all accounts, without the passwords
	  POST   /api/v1/users       adds one, see auth.Account
	  POST   /api/v1/users/{id}  replaces one, an empty password keeps the old one
	  DELETE /api/v1/users/{id}  also ends the logins, agents and API keys of the
                             user

	A change reaches the open pages of the user at once: what is not allowed any
	more ends, and the event channel sends the full state again.
*/

import (
	"net/http"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

type userView struct {
	ID       string                       `json:"id"`
	Name     string                       `json:"name"`
	Role     auth.Role                    `json:"role"`
	Ports    map[string][]auth.Permission `json:"ports,omitempty"`
	Terminal bool                         `json:"terminal,omitempty"`
	Created  time.Time                    `json:"created"`
	Agents   int                          `json:"agents"` // how many
	Keys     int                          `json:"api_keys"`
}

func viewUser(u auth.User) userView {
	v := userView{ID: u.ID, Name: u.Name, Role: u.Role, Ports: u.Ports, Terminal: u.Terminal, Created: u.Created}
	for _, t := range authManager.TokensOf(u.ID) {
		if t.Kind == auth.ScriptToken {
			v.Keys++
		} else {
			v.Agents++
		}
	}
	return v
}

func handleUsers(w http.ResponseWriter, r *http.Request) {
	list := []userView{}
	for _, u := range authManager.Users() {
		list = append(list, viewUser(u))
	}
	respondJSON(w, http.StatusOK, list)
}

func handleAddUser(w http.ResponseWriter, r *http.Request) {
	var req auth.Account
	if !readJSON(w, r, &req) {
		return
	}
	u, err := authManager.AddUser(req)
	if err != nil {
		respondError(w, http.StatusBadRequest, err)
		return
	}
	note(authManager.UserOf(r), "", "Added the "+string(u.Role)+" "+u.Name, "")
	respondJSON(w, http.StatusOK, viewUser(u))
}

func handleChangeUser(w http.ResponseWriter, r *http.Request) {
	var req auth.Account
	if !readJSON(w, r, &req) {
		return
	}
	by, id := authManager.UserOf(r), r.PathValue("id")
	before := authManager.NameOf(id)
	u, err := authManager.ChangeUser(by, id, req)
	if err != nil {
		respondError(w, http.StatusBadRequest, err)
		return
	}
	// What the agents of the user are doing was allowed before the change
	stopAgents(operate.ErrChanged, authManager.TokensOf(id)...)
	eventHub.Publish(events.Event{Type: eventAccount, User: id})
	action := "Changed the account of " + before
	if u.Name != before {
		action += ", now " + u.Name
	}
	if req.Password != "" {
		action += ", with a new password"
	}
	note(by, "", action, "")
	respondJSON(w, http.StatusOK, viewUser(u))
}

func handleRemoveUser(w http.ResponseWriter, r *http.Request) {
	by := authManager.UserOf(r)
	u, tokens, err := authManager.DeleteUser(by, r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, err)
		return
	}
	stopAgents(operate.ErrRemoved, tokens...)
	note(by, "", "Removed the "+string(u.Role)+" "+u.Name, "")
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

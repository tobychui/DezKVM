package main

/*
	terminal_handlers.go - SSH terminals, the servers they know and the key
	pair of this host (see mod/terminal)
*/

import (
	"bufio"
	"errors"
	"net/http"
	"os"
	"os/user"
	"strings"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/activity"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/terminal"
)

var terminals *terminal.Manager

// openTerminals loads the known servers. The settings file has to be open.
func openTerminals() error {
	var err error
	terminals, err = terminal.New(terminal.Options{
		DB:  systemDB,
		Log: systemLogger.Info,
		Note: func(user, action string) {
			activityLog.Add(activity.Entry{User: user, Action: action})
		},
		Allowed: func(login string) bool {
			return authManager.UserOfLogin(login).May(auth.Terminal, "")
		},
	})
	return err
}

// Requests from other web sites never get here, see security.go
var terminalUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 32 << 10,
	CheckOrigin:     func(*http.Request) bool { return true },
}

func handleTerminal(w http.ResponseWriter, r *http.Request) {
	u := authManager.UserOf(r)
	conn, err := terminalUpgrader.Upgrade(w, r, nil)
	if err != nil || u == nil {
		return
	}
	terminals.Serve(conn, authManager.LoginOf(r), u.Name)
}

// handleTerminalUsers lists who can log in on this host, for its own terminal.
func handleTerminalUsers(w http.ResponseWriter, r *http.Request) {
	current, err := user.Current()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"current": current.Username, "users": loginUsers()})
}

// loginUsers reads the users with a login shell from /etc/passwd.
func loginUsers() []string {
	users := []string{}
	file, err := os.Open("/etc/passwd")
	if err != nil {
		return users
	}
	defer file.Close()
	for lines := bufio.NewScanner(file); lines.Scan(); {
		fields := strings.Split(lines.Text(), ":")
		if len(fields) < 7 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		switch shell := fields[6]; {
		case shell == "", strings.HasSuffix(shell, "/false"), strings.HasSuffix(shell, "/nologin"), strings.HasSuffix(shell, "/sync"):
		default:
			users = append(users, fields[0])
		}
	}
	return users
}

func handleTerminalServers(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, terminals.Servers())
}

// handleSetTerminalServer switches outdated algorithms for a known server.
func handleSetTerminalServer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldAlgorithms bool `json:"old_algorithms"`
	}
	if readJSON(w, r, &req) {
		answerServerChange(w, terminals.SetOldAlgorithms(r.PathValue("address"), req.OldAlgorithms))
	}
}

func handleForgetTerminalServer(w http.ResponseWriter, r *http.Request) {
	answerServerChange(w, terminals.ForgetServer(r.PathValue("address")))
}

func answerServerChange(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, terminal.ErrUnknownServer):
		respondError(w, http.StatusNotFound, err)
	case err != nil:
		respondError(w, http.StatusInternalServerError, err)
	default:
		respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

func handleTerminalKey(w http.ResponseWriter, r *http.Request) {
	comment := "dezkvm"
	if name := fileNamePart(settingsStore.Host().Name); name != "" {
		comment += "-" + name
	}
	respondJSON(w, http.StatusOK, map[string]string{"public_key": terminals.PublicKey(comment)})
}

package main

/*
	activity_handlers.go - writes down what people do in the page. What agents
	and scripts do is written down by mod/operate.

	  GET /api/v1/activity  the newest entries first, ?before= an ID for more,
	                        ?port= for one port only
*/

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/activity"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
)

const activityPage = 50 // entries

var activityLog *activity.Log

// note adds something that a user did. problem is why it did not work.
func note(u *auth.User, port, action, problem string) {
	activityLog.Add(activity.Entry{User: u.NameOrNone(), Port: port, Action: action, Problem: problem})
}

// maySeeActivity lets users see what happened on their ports and what they did
// themselves. An admin sees everything.
func maySeeActivity(u *auth.User, e activity.Entry) bool {
	switch {
	case u.May(auth.Administration, ""):
		return true
	case e.Port != "":
		return u.May(auth.See, e.Port) && (e.Other == "" || u.May(auth.See, e.Other))
	}
	return u != nil && e.User == u.Name
}

func handleActivity(w http.ResponseWriter, r *http.Request) {
	u, q := authManager.UserOf(r), r.URL.Query()
	before, _ := strconv.ParseUint(q.Get("before"), 10, 64)
	port := q.Get("port")
	respondJSON(w, http.StatusOK, activityLog.List(before, activityPage, func(e activity.Entry) bool {
		return (port == "" || e.Port == port) && maySeeActivity(u, e)
	}))
}

// noted writes down a request when it is over. what names the action, "" to
// leave it out.
func noted(what func(*http.Request) string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		action := what(r)
		if action == "" {
			next(w, r)
			return
		}
		u, port := authManager.UserOf(r), r.PathValue("uuid")
		if port == "" && !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			port = r.FormValue("uuid")
		}
		answer := &answerWatcher{ResponseWriter: w}
		next(answer, r)
		note(u, port, action, answer.problem())
	}
}

// always is for requests that do only one thing.
func always(action string) func(*http.Request) string {
	return func(*http.Request) string { return action }
}

// changes leaves out requests that only read.
func changes(action string) func(*http.Request) string {
	return func(r *http.Request) string {
		if r.Method == http.MethodGet {
			return ""
		}
		return action
	}
}

// peek reads a small JSON body and leaves it for the handler.
func peek(r *http.Request) map[string]any {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(raw), r.Body), r.Body}
	var v map[string]any
	_ = json.Unmarshal(raw, &v)
	return v
}

func text(v map[string]any, field string) string {
	s, _ := v[field].(string)
	return cutText(s)
}

// cutText keeps the log short, whatever somebody sends.
func cutText(s string) string {
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}

// answerWatcher remembers why a request failed.
type answerWatcher struct {
	http.ResponseWriter
	status int
	body   []byte
}

func (a *answerWatcher) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
	a.ResponseWriter.WriteHeader(status)
}

func (a *answerWatcher) Write(p []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	if a.status >= 400 && len(a.body) < 1024 {
		a.body = append(a.body, p[:min(len(p), 1024)]...)
	}
	return a.ResponseWriter.Write(p)
}

// Flush is called by handlers that ask for an http.Flusher.
func (a *answerWatcher) Flush() { _ = http.NewResponseController(a.ResponseWriter).Flush() }

// Unwrap is for http.ResponseController.
func (a *answerWatcher) Unwrap() http.ResponseWriter { return a.ResponseWriter }

func (a *answerWatcher) problem() string {
	if a.status < 400 {
		return ""
	}
	var answer struct{ Error string }
	if json.Unmarshal(a.body, &answer) == nil && answer.Error != "" {
		return cutText(answer.Error)
	}
	if message := strings.TrimSpace(string(a.body)); message != "" {
		return cutText(message)
	}
	return http.StatusText(a.status)
}

/* ---- Names of the actions ---- */

func onDrive(p string) string { return cutText(path.Clean("/" + p)) }

func pressedButton(r *http.Request) string {
	switch text(peek(r), "action") {
	case "power_click":
		return "Pressed the power button"
	case "power_hold":
		return "Held the power button for 6 seconds"
	case "reset_click":
		return "Pressed the reset button"
	}
	return "Pressed a button"
}

func switchedDrive(r *http.Request) string {
	if r.FormValue("side") == "kvm" {
		return "Connected the USB drive to the KVM"
	}
	return "Connected the USB drive to the computer"
}

func changedResolution(r *http.Request) string {
	return cutText("Changed the resolution to " + r.FormValue("width") + " x " + r.FormValue("height") + " at " + r.FormValue("fps") + " fps")
}

func wroteStoredImage(r *http.Request) string {
	return "Started to write " + text(peek(r), "iso_name") + " to the USB drive"
}

func changedFiles(r *http.Request) string {
	switch r.Method {
	case http.MethodPost:
		body := peek(r)
		if text(body, "type") == "dir" {
			return "Made the folder " + onDrive(text(body, "path"))
		}
		return "Made the file " + onDrive(text(body, "path"))
	case http.MethodDelete:
		return "Deleted " + onDrive(r.URL.Query().Get("path"))
	}
	return ""
}

func renamedFile(r *http.Request) string {
	body := peek(r)
	return "Renamed " + onDrive(text(body, "path")) + " to " + text(body, "new_name")
}

func movedFile(r *http.Request) string {
	body := peek(r)
	return "Moved " + onDrive(text(body, "src")) + " to " + onDrive(text(body, "dst"))
}

func downloadedFile(r *http.Request) string {
	return "Downloaded " + onDrive(r.URL.Query().Get("path"))
}

// openedFiles remembers who opened which file. A browser asks for a film in
// many parts, which are one line in the list.
var openedFiles = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

const openedAgain = 10 * time.Minute

func openedFile(r *http.Request) string {
	action, now := "Opened "+onDrive(r.URL.Query().Get("path")), time.Now()
	who := ""
	if u := authManager.UserOf(r); u != nil {
		who = u.Name
	}
	key := who + "\n" + r.PathValue("uuid") + "\n" + action
	openedFiles.Lock()
	defer openedFiles.Unlock()
	last, known := openedFiles.at[key]
	openedFiles.at[key] = now
	if known && now.Sub(last) < openedAgain {
		return ""
	}
	for k, at := range openedFiles.at {
		if now.Sub(at) >= openedAgain {
			delete(openedFiles.at, k)
		}
	}
	return action
}

func changedLibrary(what string) func(*http.Request) string {
	return func(r *http.Request) string {
		if what == "Renamed" {
			body := peek(r)
			return "Renamed the image " + text(body, "name") + " to " + text(body, "new_name")
		}
		return what + " the image " + cutText(r.URL.Query().Get("name"))
	}
}

func hostPower(r *http.Request) string {
	if text(peek(r), "action") == "reboot" {
		return "Restarted the KVM host"
	}
	return "Shut down the KVM host"
}

func aboutServer(what string) func(*http.Request) string {
	return func(r *http.Request) string { return what + " " + cutText(r.PathValue("address")) }
}

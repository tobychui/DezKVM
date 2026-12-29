package main

/*
	job_handlers.go - copies between the ports and everything that takes long

	  POST   /api/v1/transfers/check  what a copy would do, changes nothing
	  POST   /api/v1/transfers        starts it, the answer is the job
	  GET    /api/v1/jobs             all jobs, the newest first
	  GET    /api/v1/jobs/{id}        one with the names of the copied files
	  DELETE /api/v1/jobs/{id}        cancels it, or takes it off the list when
	                                  it is over
*/

import (
	"encoding/json"
	"net/http"
	"slices"

	"imuslab.com/dezkvm/dezkvmd/mod/activity"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
)

func sendJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func visibleJobs(u *auth.User) []jobs.View {
	visible := []jobs.View{}
	for _, v := range jobManager.List() {
		if u.MayOnAllPorts(auth.See, v.Ports) {
			visible = append(visible, v)
		}
	}
	return visible
}

// readTransfer reads the request and checks the permission on both ports.
func readTransfer(w http.ResponseWriter, r *http.Request) (t dezkvm.Transfer, ok bool) {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&t); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return t, false
	}
	if !authManager.UserOf(r).MayOnAllPorts(auth.Files, []string{t.From, t.To}) {
		http.Error(w, "You may not use the files of both ports", http.StatusForbidden)
		return t, false
	}
	return t, true
}

func handleCheckTransfer(w http.ResponseWriter, r *http.Request) {
	t, ok := readTransfer(w, r)
	if !ok {
		return
	}
	plan, err := dezkvmManager.CheckTransfer(r.Context(), t)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	sendJSON(w, plan)
}

func handleStartTransfer(w http.ResponseWriter, r *http.Request) {
	t, ok := readTransfer(w, r)
	if !ok {
		return
	}
	u := authManager.UserOf(r)
	job, err := dezkvmManager.StartTransfer(t, u.NameOrNone())
	if err != nil {
		note(u, t.From, "Started a copy", err.Error())
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	noteTransfer(u, t, job.View())
	sendJSON(w, job.View())
}

// noteTransfer writes a copy down on both ports.
func noteTransfer(u *auth.User, t dezkvm.Transfer, v jobs.View) {
	what := "copy "
	if v.Kind == jobs.Move {
		what = "move "
	}
	name := func(port string) string {
		p, _ := settingsStore.Port(port)
		return p.Name
	}
	if t.From == t.To {
		note(u, t.From, "Started to "+what+v.Title+" on the USB drive", "")
		return
	}
	add := func(port, other, action string) {
		activityLog.Add(activity.Entry{User: u.NameOrNone(), Port: port, Other: other, Action: action})
	}
	add(t.From, t.To, "Started to "+what+v.Title+" to "+name(t.To))
	add(t.To, t.From, "Started to "+what+v.Title+" from "+name(t.From))
}

func handleJobs(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, visibleJobs(authManager.UserOf(r)))
}

// jobOrError returns the job if the user may see it.
func jobOrError(w http.ResponseWriter, r *http.Request) (*jobs.Job, bool) {
	job, err := jobManager.Get(r.PathValue("id"))
	if err != nil || !authManager.UserOf(r).MayOnAllPorts(auth.See, job.View().Ports) {
		http.Error(w, jobs.ErrUnknown.Error(), http.StatusNotFound)
		return nil, false
	}
	return job, true
}

func handleJob(w http.ResponseWriter, r *http.Request) {
	job, ok := jobOrError(w, r)
	if !ok {
		return
	}
	sendJSON(w, struct {
		jobs.View
		Results []string `json:"results"`
	}{job.View(), job.Results()})
}

// jobPermission is what somebody needs to start or cancel a job.
func jobPermission(kind jobs.Kind) auth.Permission {
	if kind == jobs.Image {
		return auth.Power
	}
	return auth.Files
}

func handleEndJob(w http.ResponseWriter, r *http.Request) {
	job, ok := jobOrError(w, r)
	if !ok {
		return
	}
	u, v := authManager.UserOf(r), job.View()
	if !u.MayOnAllPorts(jobPermission(v.Kind), v.Ports) {
		http.Error(w, "You may not cancel this", http.StatusForbidden)
		return
	}
	if err := jobManager.Cancel(v.ID, u.NameOrNone()); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if !v.Over() {
		for _, port := range slices.Compact(slices.Clone(v.Ports)) {
			note(u, port, "Stopped the job "+v.Title, "")
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

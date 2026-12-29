package main

import (
	"net/http"
	"runtime"
	"runtime/debug"
	"strings"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/hostmgr"
)

/*
	maintenance_handlers.go

	APIs of the maintenance mode (shell landing page, no KVM session): live
	state of the dezkvmd host, its usage history and processes, and restart /
	shutdown of the host, which needs the own password again.
*/

var hostManager *hostmgr.Manager

// register_maintenance_apis starts the host sampling and registers the
// maintenance mode APIs.
func register_maintenance_apis(mux *http.ServeMux) {
	hostManager = hostmgr.New(hostmgr.Options{
		ConfirmPassword: authManager.ConfirmPassword,
		Power:           rootHelper.Power,
	})
	hostManager.Start()

	admin := auth.Host(auth.Administration)
	authManager.Handle(mux, "GET /api/v1/host/about", admin, handleAbout)
	authManager.Handle(mux, "/api/v1/host/summary", admin, hostManager.HandleSummary)
	authManager.Handle(mux, "/api/v1/host/cpuinfo", admin, hostManager.HandleCPUInfo)
	authManager.Handle(mux, "/api/v1/host/history", admin, hostManager.HandleHistory)
	authManager.Handle(mux, "/api/v1/host/processes", admin, hostManager.HandleProcesses)
	authManager.Handle(mux, "/api/v1/host/power", admin, noted(hostPower, hostManager.HandlePower))
}

// handleAbout says which version is running. Go writes the commit into the
// program when it is built from the repository.
func handleAbout(w http.ResponseWriter, r *http.Request) {
	about := map[string]string{"go": strings.TrimPrefix(runtime.Version(), "go"), "commit": "", "date": "", "changed": ""}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				about["commit"] = s.Value
			case "vcs.time":
				about["date"] = s.Value
			case "vcs.modified":
				about["changed"] = s.Value // "true" with files that are not committed
			}
		}
	}
	respondJSON(w, http.StatusOK, about)
}

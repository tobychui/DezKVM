package main

import (
	"log"
	"net/http"

	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/machine"
)

/*
	machine_handlers.go

	The defaults of this machine in the developer settings: the resolution and
	the stream that suit its hardware. See mod/machine for the file.
*/

var machineFile *machine.File

func openMachineFile() {
	machineFile = machine.Open(MACHINE_FILE_PATH)
	if err := machineFile.Problem(); err != nil {
		log.Printf("%s cannot be used, going on with the built-in defaults: %v\n", MACHINE_FILE_PATH, err)
	}
}

func machineAnswer() map[string]any {
	answer := map[string]any{
		"defaults": machineFile.Defaults(), "built_in": machine.BuiltIn(), "stored": machineFile.Stored(), "file": "config/" + machineFileName,
	}
	if err := machineFile.Problem(); err != nil {
		answer["problem"] = err.Error()
	}
	return answer
}

func handleGetMachine(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, machineAnswer())
}

// handleSetMachine changes the defaults. Fields that are left out stay as they
// are. With "built_in" the file is removed instead, and with "everywhere" the
// ports lose the video settings that somebody chose for them.
func handleSetMachine(w http.ResponseWriter, r *http.Request) {
	req := struct {
		machine.Defaults
		BuiltIn    bool `json:"built_in"`
		Everywhere bool `json:"everywhere"`
	}{Defaults: machineFile.Defaults()}
	if !readJSON(w, r, &req) {
		return
	}
	if req.BuiltIn {
		if err := machineFile.Clear(); err != nil {
			respondError(w, http.StatusInternalServerError, err)
			return
		}
	} else {
		if err := req.Check(); err != nil {
			respondError(w, http.StatusBadRequest, err)
			return
		}
		if err := machineFile.Set(req.Defaults); err != nil {
			respondError(w, http.StatusInternalServerError, err)
			return
		}
	}
	err := dezkvmManager.MachineChanged(req.Everywhere)
	note(authManager.UserOf(r), "", "Changed the defaults of this machine", "")
	eventHub.Publish(events.Event{Type: "defaults", Data: machineFile.Defaults()}) // open pages read the settings of their port again
	if err != nil {
		respondError(w, http.StatusInternalServerError, err)
		return
	}
	respondJSON(w, http.StatusOK, machineAnswer())
}

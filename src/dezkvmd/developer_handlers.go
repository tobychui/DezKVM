package main

import (
	"errors"
	"net/http"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
)

/*
	developer_handlers.go

	The developer settings: setting up and resetting the CH9329 keyboard chip
	of a port unit that somebody built or repairs. The page explains the risk
	and asks twice before a reset, see www/js/host-developer.js.
*/

// resetWord has to be typed before a chip is reset. The page sends it along,
// so that no request resets a chip by accident.
const resetWord = "RESET"

func handleChips(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, dezkvmManager.KeyboardChips())
}

func handleReadChip(w http.ResponseWriter, r *http.Request) {
	var now kvmhid.ChipState
	err := dezkvmManager.UseKeyboardChip(r.PathValue("path"), func(_ dezkvm.KeyboardChip, open kvmhid.Opener) (err error) {
		now, err = kvmhid.ReadChip(open)
		return err
	})
	if err != nil {
		chipError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"now": now})
}

func handleSetUpChip(w http.ResponseWriter, r *http.Request) {
	changeChip(w, r, "Set up the keyboard chip", kvmhid.SetUpChip)
}

func handleResetChip(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirm string `json:"confirm"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Confirm != resetWord {
		respondError(w, http.StatusBadRequest, errors.New("type "+resetWord+" to confirm the reset"))
		return
	}
	changeChip(w, r, "Reset the keyboard chip", kvmhid.ResetChip)
}

func changeChip(w http.ResponseWriter, r *http.Request, action string, change func(kvmhid.Opener) (before, after kvmhid.ChipState, err error)) {
	user, path := authManager.UserOf(r), r.PathValue("path")
	var before, now kvmhid.ChipState
	port := ""
	err := dezkvmManager.UseKeyboardChip(path, func(chip dezkvm.KeyboardChip, open kvmhid.Opener) (err error) {
		if port = chip.Port; port == "" {
			action += " at USB " + path
		}
		before, now, err = change(open)
		return err
	})
	if err != nil {
		note(user, port, action, err.Error())
		chipError(w, err)
		return
	}
	note(user, port, action, "")
	respondJSON(w, http.StatusOK, map[string]any{"before": before, "now": now})
}

func chipError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	if errors.Is(err, dezkvm.ErrChipBusy) || errors.Is(err, kvmhid.ErrNoAnswer) {
		status = http.StatusConflict
	}
	respondError(w, status, err)
}

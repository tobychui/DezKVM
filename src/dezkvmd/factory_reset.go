package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/isostore"
	"imuslab.com/dezkvm/dezkvmd/mod/roothelper"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

/*
	factory_reset.go

	The factory reset in the developer settings. It deletes everything that
	dezkvmd stored: settings, users, keys, certificate, activity and previews,
	and the disk images if that is wanted. The defaults of the machine stay
	(config/machine.json), they belong to the hardware.

	The files are in use while dezkvmd runs. So the request only leaves a note
	in the config folder and ends the service. The next start finds the note
	and deletes the files before it opens them. That way the reset is also
	complete when the power fails in the middle of it.

	With "shut_down" the host is switched off right after that, before dezkvmd
	makes a new ID, certificate and SSH key. An SD card that is copied then
	gives every copy its own ones.
*/

const (
	resetNoteName = "factory-reset.json"
	// answerTime lets the answer reach the browser before the service ends
	answerTime = time.Second
)

type factoryReset struct {
	Images   bool `json:"images"`    // the disk images too
	ShutDown bool `json:"shut_down"` // instead of starting again
}

var (
	errRestart = errors.New("restart")
	restart    = make(chan struct{}, 1) // ends runService with errRestart
)

func handleFactoryReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		factoryReset
		Password string `json:"password"`
		Confirm  string `json:"confirm"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Confirm != resetWord {
		respondError(w, http.StatusBadRequest, errors.New("type "+resetWord+" to confirm the reset"))
		return
	}
	if err := authManager.ConfirmPassword(r, req.Password); err != nil {
		respondError(w, http.StatusForbidden, err)
		return
	}
	for _, job := range jobManager.List() {
		if !job.Over() {
			respondError(w, http.StatusConflict, fmt.Errorf("“%s” is not finished yet. Wait for it or cancel it first", job.Title))
			return
		}
	}
	if err := leaveResetNote(CONFIG_PATH, req.factoryReset); err != nil {
		respondError(w, http.StatusInternalServerError, fmt.Errorf("the reset cannot be started: %w", err))
		return
	}
	log.Printf("Factory reset by %s from %s, disk images: %v, shut down: %v\n", authManager.UserOf(r).Name, r.RemoteAddr, req.Images, req.ShutDown)
	port := *webPort
	if port == 0 {
		port = settings.DefaultPort
	}
	respondJSON(w, http.StatusOK, map[string]int{"port": port}) // where the page is after that
	time.AfterFunc(answerTime, endForRestart)
}

func endForRestart() {
	select {
	case restart <- struct{}{}:
	default:
	}
}

func leaveResetNote(configDir string, reset factoryReset) error {
	raw, err := json.Marshal(reset)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(configDir, resetNoteName), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(raw)
	return errors.Join(err, file.Sync(), file.Close())
}

// finishFactoryReset deletes the files if the note is there. shutDown tells
// that the host should be switched off now.
func finishFactoryReset(configDir, imageDir, previewDir string) (shutDown bool, err error) {
	name := filepath.Join(configDir, resetNoteName)
	raw, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var reset factoryReset
	if json.Unmarshal(raw, &reset) != nil {
		// The power failed while it was written, and nothing was deleted yet
		return false, errors.Join(errors.New("the note about it is damaged, nothing was deleted"), os.Remove(name))
	}
	err = errors.Join(
		emptyFolder(configDir, resetNoteName, machineFileName),
		emptyFolder(previewDir),
		isostore.Reset(imageDir, reset.Images),
		// Last, and always: a reset that cannot be completed must not come
		// again some day and delete what is new by then
		os.Remove(name))
	return reset.ShutDown, err
}

// emptyFolder deletes what is in the folder, but not the folder itself, which
// may be a link to another disk.
func emptyFolder(dir string, keep ...string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var problems []error
next:
	for _, e := range entries {
		for _, name := range keep {
			if e.Name() == name {
				continue next
			}
		}
		problems = append(problems, os.RemoveAll(filepath.Join(dir, e.Name())))
	}
	return errors.Join(problems...)
}

// startAfterReset completes a factory reset. It returns false if the host is
// going down now.
func startAfterReset() bool {
	shutDown, err := finishFactoryReset(CONFIG_PATH, ISO_STORE_PATH, THUMB_CACHE_PATH)
	if err != nil {
		log.Printf("The factory reset is not complete: %v\n", err)
	}
	if !shutDown {
		return true
	}
	log.Println("The factory reset is complete, shutting down the host")
	if err := rootHelper.Power(roothelper.Shutdown); err != nil {
		log.Printf("The host cannot be shut down, starting again instead: %v\n", err)
		return true
	}
	return false
}

// startAgain replaces this process with a new one. It only returns if that
// fails.
func startAgain() error {
	program, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(program, os.Args, os.Environ())
}

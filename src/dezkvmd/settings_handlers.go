package main

/*
	settings_handlers.go - host settings, backup and the settings of the ports
*/

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/automation"
	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/terminal"
	"imuslab.com/dezkvm/dezkvmd/mod/wol"
)

type hostSettings struct {
	Name         string `json:"name"`
	Port         int    `json:"port"`
	PortFixed    bool   `json:"port_fixed"` // set with -port, so it cannot be changed here
	ReverseProxy string `json:"reverse_proxy"`
	STUNServer   string `json:"stun_server"`
	PageTheme    string `json:"page_theme"`
	ViewerTheme  string `json:"viewer_theme"`
}

func currentHostSettings() hostSettings {
	h := settingsStore.Host()
	s := hostSettings{
		Name: h.Name, Port: h.Port, ReverseProxy: h.ReverseProxy, STUNServer: h.STUNServer,
		PageTheme: h.PageTheme, ViewerTheme: h.ViewerTheme,
	}
	if *webPort != 0 {
		s.Port, s.PortFixed = *webPort, true
	}
	return s
}

// forUser leaves out what only admins need to know.
func (s hostSettings) forUser(u *auth.User) hostSettings {
	if !u.May(auth.Administration, "") {
		s.ReverseProxy = "" // the page needs the STUN server for WebRTC
	}
	return s
}

func handleGetHostSettings(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, currentHostSettings().forUser(authManager.UserOf(r)))
}

// handleSetHostSettings changes the host settings. Fields that are left out
// stay as they are. The page moves to a new port by itself.
func handleSetHostSettings(w http.ResponseWriter, r *http.Request) {
	req := currentHostSettings()
	if !readJSON(w, r, &req) {
		return
	}
	before := currentHostSettings()
	if before.PortFixed && req.Port != before.Port {
		respondError(w, http.StatusConflict, errors.New("the port is set with the -port option"))
		return
	}
	change := func(h *settings.Host) {
		h.Name = req.Name
		h.ReverseProxy, h.STUNServer = strings.TrimSpace(req.ReverseProxy), strings.TrimSpace(req.STUNServer)
		h.PageTheme, h.ViewerTheme = req.PageTheme, req.ViewerTheme
		if !before.PortFixed {
			h.Port = req.Port
		}
	}
	next := settingsStore.Host()
	change(&next)
	if err := settings.CheckHost(next); err != nil {
		respondError(w, http.StatusBadRequest, err)
		return
	}
	// Only a port that works is stored
	if err := webServer.listen(req.Port); err != nil {
		respondError(w, http.StatusConflict, err)
		return
	}
	if _, err := settingsStore.UpdateHost(change); err != nil {
		_ = webServer.listen(before.Port)
		respondError(w, http.StatusInternalServerError, err)
		return
	}
	publishHost()
	respondJSON(w, http.StatusOK, currentHostSettings())
}

func publishHost() {
	eventHub.Publish(events.Event{Type: "host", Data: currentHostSettings()})
}

func handleBackup(w http.ResponseWriter, r *http.Request) {
	var file bytes.Buffer
	if err := settingsStore.WriteBackup(&file, auth.UserBucket, terminal.ServerBucket, automation.WebhookBucket); err != nil {
		respondError(w, http.StatusInternalServerError, err)
		return
	}
	name := fmt.Sprintf("dezkvm-backup-%s-%s.json", fileNamePart(settingsStore.Host().Name), time.Now().Format("2006-01-02"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	file.WriteTo(w)
}

// fileNamePart keeps only what is safe in every file name.
func fileNamePart(s string) string {
	return strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, s), "-")
}

// handleRestore replaces all settings and users with those in a backup file.
// Multipart form: password (of the current user), then file. Everyone has to
// log in again.
func handleRestore(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, settings.MaxBackupSize+64<<10)
	if err := r.ParseMultipartForm(settings.MaxBackupSize); err != nil {
		respondError(w, http.StatusBadRequest, errors.New("the file is too large or the upload was cut off"))
		return
	}
	defer r.MultipartForm.RemoveAll()
	if err := authManager.ConfirmPassword(r, r.PostFormValue("password")); err != nil {
		respondError(w, http.StatusForbidden, err)
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		respondError(w, http.StatusBadRequest, errors.New("no backup file was sent"))
		return
	}
	defer file.Close()
	if err := restoreBackup(file); err != nil {
		respondError(w, http.StatusBadRequest, err)
		return
	}
	// The connection stays on this port until the answer is sent
	respondJSON(w, http.StatusOK, currentHostSettings())
}

func restoreBackup(file io.Reader) error {
	contents, err := settings.ReadBackup(file, []string{automation.WebhookBucket}, auth.UserBucket, terminal.ServerBucket)
	if err != nil {
		return err
	}
	if err := auth.CheckBackupUsers(contents[auth.UserBucket]); err != nil {
		return err
	}
	if err := terminal.CheckBackup(contents[terminal.ServerBucket]); err != nil {
		return err
	}
	if err := automation.CheckBackup(contents[automation.WebhookBucket]); err != nil {
		return err
	}
	if err := systemDB.Import(contents, auth.LoginBucket); err != nil {
		return err
	}
	if err := settingsStore.Reload(); err != nil {
		return err
	}
	if err := authManager.Reload(); err != nil {
		return err
	}
	if err := terminals.Reload(); err != nil {
		return err
	}
	if err := scriptServer.Webhooks.Reload(); err != nil {
		return err
	}
	dezkvmManager.SettingsRestored()
	if err := webServer.listen(currentHostSettings().Port); err != nil {
		// Keep the port that works, or the page would be gone
		systemLogger.Info("The port from the backup cannot be used, staying on the old one: %v", err)
		webServer.keepPort()
	}
	publishHost()
	return nil
}

/* ---- Port units ---- */

// handleSetPortSettings changes the name of a port, where its USB drive goes
// when it starts, the MAC address for Wake-on-LAN, and what is not connected. Fields that are left out
// stay as they are.
func handleSetPortSettings(w http.ResponseWriter, r *http.Request) {
	uuid := r.PathValue("uuid")
	var req struct {
		Name         *string   `json:"name"`
		DriveOnStart *string   `json:"drive_on_start"`
		WakeMAC      *string   `json:"wake_mac"`
		NoDrive      bool      `json:"no_drive"`      // the USB drive was taken out for good
		NotConnected *[]string `json:"not_connected"` // parts to switch off, all others are on
	}
	if !readJSON(w, r, &req) {
		return
	}
	if _, known := settingsStore.Port(uuid); !known {
		respondError(w, http.StatusNotFound, errors.New("there are no settings for this port"))
		return
	}
	err := dezkvmManager.ChangePortSettings(uuid, func(p *settings.Port) {
		if req.Name != nil {
			p.Name = *req.Name
		}
		if req.DriveOnStart != nil {
			p.DriveOnStart = *req.DriveOnStart
		}
		if req.WakeMAC != nil {
			p.WakeMAC = *req.WakeMAC
		}
		if req.NoDrive {
			p.HasDrive = false
		}
		if req.NotConnected != nil {
			p.NotConnected = *req.NotConnected
		}
	})
	if err != nil {
		status := http.StatusBadRequest
		if dezkvm.IsDriveBusy(err) {
			status = http.StatusConflict
		}
		respondError(w, status, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleWake wakes the computer of a port through the network. The port unit
// has no part in it.
func handleWake(w http.ResponseWriter, r *http.Request) {
	port, known := settingsStore.Port(r.PathValue("uuid"))
	if !known {
		respondError(w, http.StatusNotFound, errors.New("there are no settings for this port"))
		return
	}
	if port.WakeMAC == "" {
		respondError(w, http.StatusConflict, errors.New("the settings of this port have no MAC address for Wake-on-LAN"))
		return
	}
	if err := wol.Wake(port.WakeMAC); err != nil {
		respondError(w, http.StatusInternalServerError, fmt.Errorf("the wake-up packet cannot be sent: %w", err))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleForgetPort removes an unplugged port unit with its settings.
func handleForgetPort(w http.ResponseWriter, r *http.Request) {
	if err := dezkvmManager.Forget(r.PathValue("uuid")); err != nil {
		respondError(w, http.StatusConflict, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleDismissWarning hides the bad cable warning until it happens again.
func handleDismissWarning(w http.ResponseWriter, r *http.Request) {
	unit, err := dezkvmManager.GetInstanceByUUID(r.PathValue("uuid"))
	if err != nil {
		respondError(w, http.StatusNotFound, err)
		return
	}
	unit.DismissWarning()
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

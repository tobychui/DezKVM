package main

import (
	"log"
	"net/http"
	"slices"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/keymap"
	"imuslab.com/dezkvm/dezkvmd/mod/usbcapture"
	"imuslab.com/dezkvm/dezkvmd/mod/utils"
)

// handleVideoStream handles video streaming for a specific instance
func handleVideoStream(w http.ResponseWriter, r *http.Request) {
	instanceUUID := r.PathValue("uuid")
	log.Println("Requested video stream for instance UUID:", instanceUUID)
	dezkvmManager.HandleVideoStreams(w, r, instanceUUID)
}

// handleAudioStream handles audio streaming for a specific instance
func handleAudioStream(w http.ResponseWriter, r *http.Request) {
	instanceUUID := r.PathValue("uuid")
	dezkvmManager.HandleAudioStreams(w, r, instanceUUID)
}

// handleHIDEvents is the keyboard and mouse connection of a page
func handleHIDEvents(w http.ResponseWriter, r *http.Request) {
	instanceUUID, u := r.PathValue("uuid"), authManager.UserOf(r)
	if u == nil {
		return // logged out just now
	}
	note(u, instanceUUID, "Opened the port", "")
	// The page connects again when its user may do something else now
	who := personOf(u, instanceUUID)
	ctx, release := authManager.Follow(r.Context(), authManager.LoginOf(r), func(u *auth.User) bool { return personOf(u, instanceUUID) == who })
	defer release()
	dezkvmManager.HandleHIDEvents(w, r.WithContext(ctx), instanceUUID, who, func(from string) {
		note(u, instanceUUID, "Took over keyboard and mouse from "+from, "")
	})
}

// handleMassStorageSwitch switches mass storage between KVM and remote
func handleMassStorageSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	instanceUUID, err := utils.PostPara(r, "uuid")
	if err != nil {
		http.Error(w, "Missing or invalid uuid parameter", http.StatusBadRequest)
		return
	}
	side, err := utils.PostPara(r, "side")
	if err != nil {
		http.Error(w, "Missing or invalid side parameter", http.StatusBadRequest)
		return
	}
	switch side {
	case "kvm":
		dezkvmManager.HandleMassStorageSideSwitch(w, r, instanceUUID, true)
	case "remote":
		dezkvmManager.HandleMassStorageSideSwitch(w, r, instanceUUID, false)
	default:
		http.Error(w, "Invalid side parameter", http.StatusBadRequest)
	}
}

// handleListInstances lists the port units the user may see, or with ?need=
// only those where the user has this permission
func handleListInstances(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	u, need := authManager.UserOf(r), auth.Permission(r.URL.Query().Get("need"))
	list := visiblePorts(u)
	if need != "" {
		list = slices.DeleteFunc(list, func(p dezkvm.PortView) bool { return !u.May(need, p.UUID) })
	}
	respondJSON(w, http.StatusOK, list)
}

// handleGetSupportedResolutions returns supported resolutions for an instance
func handleGetSupportedResolutions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	instanceUUID := r.PathValue("uuid")
	dezkvmManager.HandleGetSupportedResolutions(w, r, instanceUUID)
}

// handleGetCurrentResolution returns the current resolution for an instance
func handleGetCurrentResolution(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	instanceUUID := r.PathValue("uuid")
	dezkvmManager.HandleGetCurrentResolution(w, r, instanceUUID)
}

// handleChangeResolution changes the resolution for an instance
func handleChangeResolution(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	instanceUUID, err := utils.PostPara(r, "uuid")
	if err != nil {
		http.Error(w, "Missing or invalid uuid parameter", http.StatusBadRequest)
		return
	}
	width, err := utils.PostInt(r, "width")
	if err != nil {
		http.Error(w, "Missing or invalid width parameter", http.StatusBadRequest)
		return
	}
	height, err := utils.PostInt(r, "height")
	if err != nil {
		http.Error(w, "Missing or invalid height parameter", http.StatusBadRequest)
		return
	}
	fps, err := utils.PostInt(r, "fps")
	if err != nil {
		http.Error(w, "Missing or invalid fps parameter", http.StatusBadRequest)
		return
	}

	newResolution := &usbcapture.CaptureResolution{
		Width:  width,
		Height: height,
		FPS:    fps,
	}
	dezkvmManager.HandleChangeResolution(w, r, instanceUUID, newResolution)
}

// handleScreenshot captures a single frame from the video device
func handleScreenshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	instanceUUID := r.PathValue("uuid")
	dezkvmManager.HandleScreenshot(w, r, instanceUUID)
}

// handleMouseJiggler toggles mouse jiggler for an instance
func handleMouseJiggler(w http.ResponseWriter, r *http.Request) {
	instanceUUID := r.PathValue("uuid")
	dezkvmManager.HandleMouseJiggler(w, r, instanceUUID)
}

// handleReconnectCapture closes and restarts the V4L2 + audio capture device
func handleReconnectCapture(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	instanceUUID := r.PathValue("uuid")
	dezkvmManager.HandleReconnectCapture(w, r, instanceUUID)
}

// handleLayouts lists the keyboard layouts
func handleLayouts(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, keymap.Layouts)
}

// handlePreferences handles GET/POST for instance preferences
func handlePreferences(w http.ResponseWriter, r *http.Request) {
	instanceUUID := r.PathValue("uuid")
	switch r.Method {
	case http.MethodGet:
		dezkvmManager.HandleGetPreferences(w, r, instanceUUID)
	case http.MethodPost:
		dezkvmManager.HandleSetPreferences(w, r, instanceUUID)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

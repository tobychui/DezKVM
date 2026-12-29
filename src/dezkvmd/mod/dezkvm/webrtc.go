package dezkvm

/*
	webrtc.go

	HTTP handlers for the WebRTC video streaming mode. The browser posts an
	SDP offer together with the desired encoder settings; the server spins up
	a videnc encoder fed from the capture card's MJPEG frames (see
	mod/webrtcstream) and replies with the SDP answer. When the browser asks
	for audio, the capture card's audio is sent as Opus on the same peer
	connection instead of over the audio websocket.

	Only one WebRTC session runs per instance, for the main page (see desk.go).
	A new offer replaces the previous session. Everybody else can watch over
	MJPEG.
*/

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"imuslab.com/dezkvm/dezkvmd/mod/videnc"
	"imuslab.com/dezkvm/dezkvmd/mod/webrtcstream"
)

// closeWebRTCSession tears down the active WebRTC session of an instance,
// if any. Called on new offers, stream reconfiguration and instance stop.
func (i *UsbKvmDeviceInstance) closeWebRTCSession() {
	i.webrtcMu.Lock()
	client := i.webrtcClientID
	i.webrtcMu.Unlock()
	i.closeWebRTCSessionOf(client)
}

// closeWebRTCSessionOf leaves the session alone if another page has started a
// new one meanwhile.
func (i *UsbKvmDeviceInstance) closeWebRTCSessionOf(client string) {
	i.webrtcMu.Lock()
	if i.webrtcClientID != client {
		i.webrtcMu.Unlock()
		return
	}
	session := i.webrtcSession
	i.webrtcSession, i.webrtcClientID = nil, ""
	i.webrtcMu.Unlock()
	if session != nil {
		session.Close()
	}
}

// HandleWebRTCOffer starts a WebRTC session for the instance.
// POST JSON body:
//
//	{
//	  "sdp": "<offer sdp>",
//	  "encoder": "auto|intel-vaapi|rkmpp|v4l2m2m|software",   (optional, falls back to preferences)
//	  "variant": "raspberrypi|orangepi",                (optional)
//	  "bitrate_kbps": 4000,                             (optional)
//	  "client_id": "<random per page load>",            (optional, see desk.go)
//	  "audio": true,                                    (optional, send Opus audio too)
//	  "audio_quality": "low|standard|high"              (optional, Opus bitrate)
//	}
//
// Response: {"sdp": "<answer sdp>", "encoder_name": "...", "audio": true|false,
// "audio_error": "<why audio is not sent>"}
//
// The session ends when allowed does. release is called when nothing needs
// allowed any more.
func (d *DezkVM) HandleWebRTCOffer(w http.ResponseWriter, r *http.Request, instanceUuid string, allowed context.Context, release func()) {
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	capture, err := targetInstance.captureDevice(true)
	if err != nil {
		unavailable(w, err)
		return
	}

	var req struct {
		SDP          string `json:"sdp"`
		Encoder      string `json:"encoder"`
		Variant      string `json:"variant"`
		BitrateKbps  int    `json:"bitrate_kbps"`
		ClientID     string `json:"client_id"`
		Audio        bool   `json:"audio"`
		AudioQuality string `json:"audio_quality"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SDP == "" {
		http.Error(w, "Invalid request body: missing SDP offer", http.StatusBadRequest)
		return
	}

	// Fill unset fields from the stored preferences.
	prefs := targetInstance.Preferences()
	if req.Encoder == "" {
		req.Encoder = prefs.VideoEncoder
	}
	if req.Variant == "" {
		req.Variant = prefs.VideoEncoderVariant
	}
	if req.BitrateKbps <= 0 {
		req.BitrateKbps = prefs.VideoBitrateKbps
	}

	backend, variant := videnc.ParseBackendString(req.Encoder)
	if req.Variant != "" {
		variant = videnc.Variant(req.Variant)
	}

	// There is one encoder and one sound capture, for the main page
	clientID := req.ClientID
	if !targetInstance.desk.IsMain(clientID) {
		http.Error(w, "another page has the WebRTC stream", http.StatusConflict)
		return
	}
	targetInstance.closeWebRTCSession()

	opts := webrtcstream.Options{
		Backend:     backend,
		Variant:     variant,
		BitrateKbps: req.BitrateKbps,
		Allowed:     allowed,
		Release:     release,
	}
	if stun := d.option.Settings.Host().STUNServer; stun != "" {
		opts.STUNServers = []string{"stun:" + stun}
	}
	if req.Audio {
		opts.Audio = capture
		opts.AudioBitrateKbps = webrtcstream.AudioBitrateForQuality(req.AudioQuality)
	}

	started = true
	session, answer, err := webrtcstream.StartSession(capture, req.SDP, opts)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, videnc.ErrBackendUnavailable) {
			status = http.StatusBadRequest
		}
		http.Error(w, "Failed to start WebRTC session: "+err.Error(), status)
		return
	}
	targetInstance.webrtcMu.Lock()
	previous := targetInstance.webrtcSession
	targetInstance.webrtcSession = session
	targetInstance.webrtcClientID = clientID
	targetInstance.webrtcMu.Unlock()
	if previous != nil {
		previous.Close() // another page started one at the same moment
	}

	audioInfo := "no audio"
	if session.HasAudio {
		audioInfo = "Opus audio via " + session.AudioEncoder
	}
	log.Printf("WebRTC session started for instance %s using %s, %s\n", instanceUuid, session.EncoderName, audioInfo)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"sdp":          answer.SDP,
		"type":         answer.Type.String(),
		"encoder_name": session.EncoderName,
		"audio":        session.HasAudio,
		"audio_error":  session.AudioError,
	})
}

// HandleWebRTCStop closes the active WebRTC session of the instance. With
// ?client=, only a session owned by that page is closed: a page that was
// taken over must not end the new owner's stream when it switches modes or
// goes away.
func (d *DezkVM) HandleWebRTCStop(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	targetInstance.webrtcMu.Lock()
	owner := targetInstance.webrtcClientID
	targetInstance.webrtcMu.Unlock()
	if clientID := clientIDFromRequest(r); clientID != "" && clientID != owner {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "not_owner"})
		return
	}
	targetInstance.closeWebRTCSession()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// HandleWebRTCEncoders reports the encoder backends available on this host.
func HandleWebRTCEncoders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(videnc.DetectBackends())
}

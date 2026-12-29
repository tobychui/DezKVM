package main

/*
	webhook_handlers.go - the addresses that get events, for admins

	  GET    /api/v1/webhooks            all, with how the last event went
	  POST   /api/v1/webhooks            adds one, the only answer with its secret
	  POST   /api/v1/webhooks/{id}/test  sends an event now and tells how it went
	  DELETE /api/v1/webhooks/{id}

	What is sent is described in mod/automation/API.md.
*/

import (
	"net/http"

	"imuslab.com/dezkvm/dezkvmd/mod/automation"
)

func handleWebhooks(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, scriptServer.Webhooks.List())
}

func handleAddWebhook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string   `json:"name"`
		URL    string   `json:"url"`
		Events []string `json:"events"`
		Ports  []string `json:"ports"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	h, err := scriptServer.Webhooks.Add(automation.Webhook{Name: req.Name, URL: req.URL, Events: req.Events, Ports: req.Ports})
	if err != nil {
		respondError(w, http.StatusBadRequest, err)
		return
	}
	note(authManager.UserOf(r), "", "Added the webhook "+h.Name, "")
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, h)
}

func handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	d, err := scriptServer.Webhooks.Test(r.Context(), r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, err)
		return
	}
	respondJSON(w, http.StatusOK, d)
}

func handleRemoveWebhook(w http.ResponseWriter, r *http.Request) {
	h, err := scriptServer.Webhooks.Delete(r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, err)
		return
	}
	note(authManager.UserOf(r), "", "Removed the webhook "+h.Name, "")
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

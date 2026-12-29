package main

/*
	agent_handlers.go - AI agents and scripts, and what people decide about them

	       /mcp                          the MCP server for agents (mod/agents)
	       /api/automation/v1/           the REST API for scripts (mod/automation)
	  GET    /api/v1/agents              the access tokens, without the secrets
	  POST   /api/v1/agents              makes one, the only answer with its secret
	  DELETE /api/v1/agents/{id}
	         /api/v1/api_keys            the same for scripts
	         /api/v1/webhooks            see webhook_handlers.go
	  POST   /api/v1/approvals/{id}      {"allow": bool}
	  POST   /api/v1/ports/{uuid}/continue_agents  after somebody took over, for
	                                     scripts as well
*/

import (
	"cmp"
	"errors"
	"net/http"
	"slices"

	"imuslab.com/dezkvm/dezkvmd/mod/agents"
	"imuslab.com/dezkvm/dezkvmd/mod/approval"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/automation"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/filecopy"
	"imuslab.com/dezkvm/dezkvmd/mod/isostore"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/keymap"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmaux"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

var (
	agentServer     *agents.Server
	scriptServer    *automation.Server
	approvals       *approval.Desk
	hostCertificate *certificate // nil in tests
)

// startAgents needs the port units, webhooks look at them from the start.
func startAgents() (err error) {
	approvals = approval.New(eventHub, string(auth.Power))
	operator := operate.New(operate.Options{Host: agentHost{}, Auth: authManager, Log: activityLog, Approvals: approvals})
	agentServer = agents.New(operator)
	scriptServer, err = automation.New(automation.Options{Operator: operator, Hub: eventHub, DB: systemDB,
		HostName: func() string { return settingsStore.Host().Name }, Log: systemLogger.Info})
	return err
}

/* ---- Access tokens ---- */

type tokenView struct {
	auth.Token
	Hash  string `json:"hash,omitempty"` // hides the one of the token
	Owner string `json:"owner"`
}

func viewToken(t auth.Token) tokenView {
	return tokenView{Token: t, Owner: authManager.NameOf(t.User)}
}

// tokenNames are for the activity log, and for the answer to a new one.
var tokenNames = map[auth.TokenKind]struct{ log, field string }{
	auth.AgentToken:  {"the agent ", "agent"},
	auth.ScriptToken: {"the API key ", "api_key"},
}

func handleTokens(kind auth.TokenKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list := []tokenView{}
		for _, t := range authManager.Tokens(authManager.UserOf(r), kind) {
			list = append(list, viewToken(t))
		}
		respondJSON(w, http.StatusOK, list)
	}
}

func handleAddToken(kind auth.TokenKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name       string                       `json:"name"`
			Ports      map[string][]auth.Permission `json:"ports"`
			NoApproval bool                         `json:"no_approval"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		u := authManager.UserOf(r)
		secret, t, err := authManager.CreateToken(u, auth.Token{Kind: kind, Name: req.Name, Ports: req.Ports, NoApproval: req.NoApproval})
		if err != nil {
			respondError(w, http.StatusBadRequest, err)
			return
		}
		note(u, "", "Added "+tokenNames[kind].log+t.Name, "")
		w.Header().Set("Cache-Control", "no-store")
		respondJSON(w, http.StatusOK, map[string]any{"secret": secret, "pin": pinFor(r), tokenNames[kind].field: viewToken(t)})
	}
}

// pinFor returns how scripts recognize the certificate that dezkvmd made
// itself. Nobody needs that for others, and a proxy has one of its own.
func pinFor(r *http.Request) string {
	if hostCertificate == nil || comesFromProxy(r) {
		return ""
	}
	pair, _ := hostCertificate.get(nil)
	if pair == nil || pair.Leaf == nil || !isOwnCertificate(pair.Leaf) {
		return ""
	}
	return automation.PinOf(pair.Leaf)
}

func handleRemoveToken(kind auth.TokenKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := authManager.UserOf(r)
		t, err := authManager.DeleteToken(u, r.PathValue("id"))
		if err != nil {
			respondError(w, http.StatusNotFound, err)
			return
		}
		stopAgents(operate.ErrRemoved, t)
		note(u, "", "Removed "+tokenNames[t.Kind].log+t.Name, "")
		respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

// stopAgents ends what agents and scripts are doing. They can go on if their
// access token still works.
func stopAgents(why error, tokens ...auth.Token) {
	for _, t := range tokens {
		dezkvmManager.ForgetAgent(t.ID)
		agentServer.Stop(t.ID, why) // the scripts have the same operator
	}
}

/* ---- Decisions ---- */

func mayApprove(u *auth.User) func(port string) bool {
	return func(port string) bool { return u.May(auth.Power, port) }
}

func handleApproval(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Allow bool `json:"allow"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u := authManager.UserOf(r)
	asked, err := approvals.Answer(r.PathValue("id"), u.NameOrNone(), req.Allow, mayApprove(u))
	if err != nil {
		respondError(w, http.StatusConflict, err)
		return
	}
	what := "Did not allow "
	if req.Allow {
		what = "Allowed "
	}
	note(u, asked.Port, what+asked.Agent+" to "+asked.Action, "")
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func handleContinueAgents(w http.ResponseWriter, r *http.Request) {
	unit, err := dezkvmManager.GetInstanceByUUID(r.PathValue("uuid"))
	if err != nil {
		respondError(w, http.StatusNotFound, err)
		return
	}
	u := authManager.UserOf(r)
	if unit.Desk().View().Paused != nil {
		unit.Desk().PauseAgents(false, u.NameOrNone())
		note(u, r.PathValue("uuid"), "Let agents and scripts continue", "")
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// personOf is who sits in front of a port with a page.
func personOf(u *auth.User, port string) control.Person {
	return control.Person{ID: u.ID, Name: u.Name, Admin: u.Role == auth.RoleAdmin, OnlyWatch: !u.May(auth.Input, port)}
}

/* ---- What agents and scripts can use ---- */

// machineNames are for agents, which know what to do with them.
var machineNames = map[string]string{
	"windows": "Windows", "mac": "macOS", "linux": "Linux with a desktop", "terminal": "Linux without a desktop, only a text console",
}

type agentHost struct{}

func driveUse(v dezkvm.PortView) string {
	if v.DriveJob == "" && v.Receiving {
		return "receiving files that a person uploads"
	}
	return v.DriveJob
}

func (agentHost) Ports() []operate.Port {
	list := []operate.Port{}
	for _, v := range dezkvmManager.Views() {
		p := operate.Port{ID: v.UUID, Name: v.Name, State: string(v.State), Problems: map[string]string{},
			Picture: cmp.Or(string(v.Signal), "unknown"), PowerLight: "off", Drive: "unknown", DriveBusy: driveUse(v), Layout: keymap.Find(v.Layout).Name, Computer: machineNames[v.Machine],
			NotConnected: v.NotConnected}
		switch {
		case v.Parts["power"].State != dezkvm.PartReady, slices.Contains(v.NotConnected, settings.Power):
			p.PowerLight = "unknown"
		case v.Lights.Power:
			p.PowerLight = "on"
		}
		_, hasDrive := v.Parts["drive"]
		switch {
		case !hasDrive:
			p.Drive = "none"
		case v.MassStorageSide == kvmaux.USB_MASS_STORAGE_KVM:
			p.Drive = "kvm"
		case v.MassStorageSide == kvmaux.USB_MASS_STORAGE_REMOTE:
			p.Drive = "computer"
		}
		if v.State != dezkvm.PortDisconnected {
			for name, part := range v.Parts {
				if part.Reason != "" && part.State != dezkvm.PartOff {
					p.Problems[name] = part.Reason
				}
			}
		}
		list = append(list, p)
	}
	return list
}

func (agentHost) Unit(port string) (operate.Unit, error) {
	unit, err := dezkvmManager.GetInstanceByUUID(port)
	if err != nil {
		return nil, err // not a nil *UsbKvmDeviceInstance in the interface
	}
	return unit, nil
}

func (agentHost) PressButton(port, button string) error {
	unit, err := dezkvmManager.GetInstanceByUUID(port)
	if err != nil {
		return err
	}
	return unit.PressButton(dezkvm.Button(button))
}

func (agentHost) CopyFiles(c operate.Copy, user string) (jobs.View, error) {
	job, err := dezkvmManager.StartTransfer(dezkvm.Transfer{
		From: c.From, Paths: c.Paths, To: c.To, Folder: c.Folder, Existing: filecopy.Existing(c.Existing), HandOver: c.HandOver,
	}, user)
	if err != nil {
		return jobs.View{}, err
	}
	return job.View(), nil
}

func (agentHost) Images() ([]operate.Image, error) {
	entries, err := isoManager.List()
	list := []operate.Image{}
	for _, e := range entries {
		list = append(list, operate.Image{Name: e.Name, Size: e.Size})
	}
	return list, err
}

func (agentHost) WriteImage(port, image, user string) (jobs.View, error) {
	unit, err := dezkvmManager.GetInstanceByUUID(port)
	if err != nil {
		return jobs.View{}, err
	}
	file, err := isoManager.GetPath(image)
	if err != nil {
		return jobs.View{}, err
	}
	job, err := unit.WriteStoredImage(file, user)
	if err != nil {
		return jobs.View{}, err
	}
	return job.View(), nil
}

func (agentHost) DeleteImage(name string) error { return isoManager.Delete(name) }

func (agentHost) ImageUploads() (*upload.Store, func(user string) upload.Open) {
	return isoManager.Store(), isoManager.OpenUpload
}

func (agentHost) Jobs() []jobs.View               { return jobManager.List() }
func (agentHost) CancelJob(id, user string) error { return jobManager.Cancel(id, user) }

func (agentHost) CodeOf(err error) operate.Code {
	switch {
	case dezkvm.IsNotConnected(err):
		return operate.NotConnected
	case dezkvm.IsDriveBusy(err):
		return operate.Busy
	case dezkvm.IsDriveAway(err):
		return operate.DriveAway
	case dezkvm.IsPartMissing(err):
		return operate.Unavailable
	case errors.Is(err, isostore.ErrNotFound), errors.Is(err, jobs.ErrUnknown):
		return operate.NotFound
	}
	return ""
}

package main

import (
	"net/http"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/automation"
)

// register_auth_apis registers authentication-related API endpoints. These and
// the setup APIs are the only ones that work without a login.
func register_auth_apis(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/check", handleCheck)
	mux.HandleFunc("/api/v1/login", handleLogin)
	mux.HandleFunc("/api/v1/logout", handleLogout)

	mux.HandleFunc("GET /api/v1/setup", handleSetupState)
	mux.HandleFunc("POST /api/v1/setup", handleSetup)

	authManager.Handle(mux, "GET /api/v1/account", auth.SignedIn, handleAccount)
	authManager.Handle(mux, "POST /api/v1/account/password", auth.SignedIn, noted(always("Changed the own password"), handleChangePassword))
}

// register_settings_apis registers the host and port settings
func register_settings_apis(mux *http.ServeMux) {
	admin := auth.Host(auth.Administration)
	authManager.Handle(mux, "GET /api/v1/settings/host", auth.SignedIn, handleGetHostSettings)
	authManager.Handle(mux, "POST /api/v1/settings/host", admin, noted(always("Changed the host settings"), handleSetHostSettings))
	authManager.Handle(mux, "GET /api/v1/settings/backup", admin, noted(always("Downloaded a backup of the settings"), handleBackup))
	authManager.Handle(mux, "POST /api/v1/settings/restore", admin, noted(always("Restored a backup of the settings"), handleRestore))

	authManager.Handle(mux, "POST /api/v1/ports/{uuid}", admin, noted(always("Changed the settings of the port"), handleSetPortSettings))
	authManager.Handle(mux, "DELETE /api/v1/ports/{uuid}", admin, noted(always("Removed the port"), handleForgetPort))
	authManager.Handle(mux, "POST /api/v1/ports/{uuid}/dismiss_warning", auth.Port(auth.Input), handleDismissWarning)
}

// register_event_apis registers the event channel
func register_event_apis(mux *http.ServeMux) {
	authManager.Handle(mux, "/api/v1/events", auth.SignedIn, handleEvents)
}

// register_ipkvm_apis registers IP-KVM-related API endpoints
func register_ipkvm_apis(mux *http.ServeMux) {
	see, input := auth.Port(auth.See), auth.Port(auth.Input)
	files, power := auth.Port(auth.Files), auth.Port(auth.Power)
	handle := func(pattern string, need auth.Need, handler http.HandlerFunc) {
		authManager.Handle(mux, pattern, need, handler)
	}

	// USB HID APIs. Without the permission for it, a page only watches.
	handle("/api/v1/hid/{uuid}/events", see, handleHIDEvents)
	handle("/api/v1/mouse_jiggler/{uuid}", auth.ReadWrite(see, input), noted(changes("Switched the mouse jiggler"), handleMouseJiggler))

	// Streaming APIs
	handle("/api/v1/stream/{uuid}/video", see, handleVideoStream)
	handle("/api/v1/stream/{uuid}/audio", see, handleAudioStream)
	handle("/api/v1/resolution/{uuid}", see, handleGetCurrentResolution)
	handle("/api/v1/resolution/change", auth.PortField(auth.Input), noted(changedResolution, handleChangeResolution))
	handle("/api/v1/reconnect/{uuid}", input, noted(always("Restarted the capture card"), handleReconnectCapture))

	// WebRTC streaming APIs
	handle("/api/v1/webrtc/{uuid}/offer", see, handleWebRTCOffer)
	handle("/api/v1/webrtc/{uuid}/stop", see, handleWebRTCStop)
	handle("/api/v1/webrtc/encoders", auth.SignedIn, handleWebRTCEncoders)

	// Mass storage APIs
	handle("/api/v1/mass_storage/switch", auth.PortField(auth.Files), noted(switchedDrive, handleMassStorageSwitch))

	// ATX power control APIs
	handle("/api/v1/atx/{uuid}/state", see, handleATXState)
	handle("/api/v1/atx/{uuid}/trigger", power, noted(pressedButton, handleATXTrigger))
	handle("POST /api/v1/ports/{uuid}/wake", power, noted(always("Sent a wake-up packet to the computer"), handleWake))

	// Storage volume & file-manager APIs
	handle("/api/v1/storage/{uuid}/volume", files, handleStorageVolumeInfo)
	handle("/api/v1/storage/{uuid}/files", files, noted(changedFiles, handleStorageFiles))
	handle("GET /api/v1/storage/{uuid}/upload", files, handleFileUpload)
	handle("GET /api/v1/storage/{uuid}/uploads", files, handleFileUploads)
	handle("DELETE /api/v1/storage/{uuid}/uploads/{id}", files, handleDeleteFileUpload)
	handle("/api/v1/storage/{uuid}/rename", files, noted(renamedFile, handleStorageRename))
	handle("/api/v1/storage/{uuid}/move", files, noted(movedFile, handleStorageMove))
	handle("/api/v1/storage/{uuid}/download", files, noted(downloadedFile, handleStorageDownload))
	handle("GET /api/v1/storage/{uuid}/view", files, noted(openedFile, handleStorageView))
	handle("/api/v1/storage/{uuid}/thumb", files, handleStorageThumbnail)
	handle("/api/v1/storage/{uuid}/unmount", files, noted(always("Unmounted the USB drive"), handleStorageUnmount))

	// Erasing the drive needs the same permission as the power buttons
	handle("/api/v1/storage/{uuid}/format/preview", power, handleStorageFormatPreview)
	handle("/api/v1/storage/{uuid}/format", power, noted(always("Formatted the USB drive"), handleStorageDiskFormat))
	handle("/api/v1/storage/{uuid}/isowrite", power, noted(wroteStoredImage, handleISOWrite))
	handle("GET /api/v1/storage/{uuid}/isowrite/upload", power, handleISOWriteUpload) // a websocket

	// Copies between drives need the permission on two ports, so the handlers
	// check it
	handle("POST /api/v1/transfers", auth.AnyPort(auth.Files), handleStartTransfer)
	handle("POST /api/v1/transfers/check", auth.AnyPort(auth.Files), handleCheckTransfer)

	// Jobs, only those of ports that the user may see
	handle("GET /api/v1/jobs", auth.SignedIn, handleJobs)
	handle("GET /api/v1/jobs/{id}", auth.SignedIn, handleJob)
	handle("DELETE /api/v1/jobs/{id}", auth.SignedIn, handleEndJob)

	// ISO / disk-image library APIs, shared by all ports
	handle("/api/v1/iso/list", auth.AnyPort(auth.Power), handleISOList)
	handle("GET /api/v1/iso/upload", auth.AnyPort(auth.Power), handleISOUpload) // a websocket
	handle("DELETE /api/v1/iso/uploads/{id}", auth.AnyPort(auth.Power), noted(always("Deleted an unfinished upload"), handleISODeleteUpload))
	handle("/api/v1/iso/delete", auth.AnyPort(auth.Power), noted(changedLibrary("Deleted"), handleISODelete))
	handle("/api/v1/iso/rename", auth.AnyPort(auth.Power), noted(changedLibrary("Renamed"), handleISORename))
	handle("/api/v1/iso/download", auth.AnyPort(auth.Power), handleISODownload)

	// Settings APIs
	handle("/api/v1/resolutions/{uuid}", see, handleGetSupportedResolutions)
	handle("/api/v1/preferences/{uuid}", auth.ReadWrite(see, input), noted(changes("Changed the settings of the viewer"), handlePreferences))

	// Others
	handle("GET /api/v1/layouts", auth.SignedIn, handleLayouts)
	handle("/api/v1/instances", auth.SignedIn, handleListInstances) // lists only what the user may see
	handle("/api/v1/screenshot/{uuid}", see, handleScreenshot)
}

// register_terminal_apis registers terminal-related API endpoints. Forgetting a
// server lets another one take its place, so that is left to admins.
func register_terminal_apis(mux *http.ServeMux) {
	terminal, admin := auth.Host(auth.Terminal), auth.Host(auth.Administration)
	authManager.Handle(mux, "GET /api/v1/terminal", terminal, handleTerminal)
	authManager.Handle(mux, "GET /api/v1/terminal/users", terminal, handleTerminalUsers)
	authManager.Handle(mux, "GET /api/v1/terminal/key", terminal, handleTerminalKey)
	authManager.Handle(mux, "GET /api/v1/terminal/servers", terminal, handleTerminalServers)
	authManager.Handle(mux, "POST /api/v1/terminal/servers/{address}", admin, noted(aboutServer("Changed the terminal settings of"), handleSetTerminalServer))
	authManager.Handle(mux, "DELETE /api/v1/terminal/servers/{address}", admin, noted(aboutServer("Forgot the server"), handleForgetTerminalServer))
}

// register_developer_apis registers what people need who build a port unit or
// an image for a board themselves. It can leave a unit without keyboard and
// delete all settings, so only admins may use it.
func register_developer_apis(mux *http.ServeMux) {
	admin := auth.Host(auth.Administration)
	authManager.Handle(mux, "GET /api/v1/developer/chips", admin, handleChips)
	authManager.Handle(mux, "POST /api/v1/developer/chips/{path}/read", admin, handleReadChip)
	authManager.Handle(mux, "POST /api/v1/developer/chips/{path}/setup", admin, handleSetUpChip)
	authManager.Handle(mux, "POST /api/v1/developer/chips/{path}/reset", admin, handleResetChip)
	authManager.Handle(mux, "GET /api/v1/developer/machine", admin, handleGetMachine)
	authManager.Handle(mux, "POST /api/v1/developer/machine", admin, handleSetMachine)
	authManager.Handle(mux, "POST /api/v1/developer/factory-reset", admin, handleFactoryReset)
}

// register_user_apis registers the management of the accounts
func register_user_apis(mux *http.ServeMux) {
	admin := auth.Host(auth.Administration)
	authManager.Handle(mux, "GET /api/v1/users", admin, handleUsers)
	authManager.Handle(mux, "POST /api/v1/users", admin, handleAddUser)
	authManager.Handle(mux, "POST /api/v1/users/{id}", admin, handleChangeUser)
	authManager.Handle(mux, "DELETE /api/v1/users/{id}", admin, handleRemoveUser)
}

// register_agent_apis registers what AI agents and scripts use, which checks
// the access token by itself, and what people decide about them.
func register_agent_apis(mux *http.ServeMux) {
	mux.Handle("/mcp", agentServer)
	mux.Handle(automation.Prefix+"/", scriptServer)
	for path, kind := range map[string]auth.TokenKind{"/api/v1/agents": auth.AgentToken, "/api/v1/api_keys": auth.ScriptToken} {
		authManager.Handle(mux, "GET "+path, auth.SignedIn, handleTokens(kind)) // own ones, admins get all
		authManager.Handle(mux, "POST "+path, auth.SignedIn, handleAddToken(kind))
		authManager.Handle(mux, "DELETE "+path+"/{id}", auth.SignedIn, handleRemoveToken(kind))
	}
	admin := auth.Host(auth.Administration)
	authManager.Handle(mux, "GET /api/v1/webhooks", admin, handleWebhooks)
	authManager.Handle(mux, "POST /api/v1/webhooks", admin, handleAddWebhook)
	authManager.Handle(mux, "POST /api/v1/webhooks/{id}/test", admin, handleTestWebhook)
	authManager.Handle(mux, "DELETE /api/v1/webhooks/{id}", admin, handleRemoveWebhook)
	authManager.Handle(mux, "POST /api/v1/approvals/{id}", auth.AnyPort(auth.Power), handleApproval)
	authManager.Handle(mux, "POST /api/v1/ports/{uuid}/continue_agents", auth.Port(auth.Input), handleContinueAgents)
	authManager.Handle(mux, "GET /api/v1/activity", auth.SignedIn, handleActivity) // lists only what the user may see
}

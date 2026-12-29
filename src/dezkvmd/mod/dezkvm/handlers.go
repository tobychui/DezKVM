package dezkvm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"slices"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm/storage"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/usbcapture"
)

/*
	A part of the unit that is unplugged or does not work makes its APIs answer
	503 with the reason, the other parts go on.
*/

// portOrError returns the port unit, or answers 404.
func (d *DezkVM) portOrError(w http.ResponseWriter, uuid string) (*UsbKvmDeviceInstance, bool) {
	i, err := d.GetInstanceByUUID(uuid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return nil, false
	}
	return i, true
}

func unavailable(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusServiceUnavailable)
}

// driveError answers 409 while something else uses the drive.
func driveError(w http.ResponseWriter, what string, err error) {
	status := http.StatusInternalServerError
	switch {
	case IsDriveBusy(err):
		status = http.StatusConflict
	case errors.Is(err, errDriveNotHere), IsNotConnected(err):
		status = http.StatusServiceUnavailable
	}
	http.Error(w, what+": "+err.Error(), status)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (d *DezkVM) HandleVideoStreams(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	capture, err := targetInstance.captureDevice(false)
	if err != nil {
		unavailable(w, err)
		return
	}
	capture.ServeVideoStream(w, r, clientIDFromRequest(r))
}

func (d *DezkVM) HandleAudioStreams(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	// There is only one sound capture, for the main page
	if !targetInstance.desk.IsMain(clientIDFromRequest(r)) {
		http.Error(w, "another page has the sound", http.StatusConflict)
		return
	}
	capture, err := targetInstance.captureDevice(false)
	if err != nil {
		unavailable(w, err)
		return
	}
	capture.AudioStreamingHandler(w, r)
}

// HandleMassStorageSideSwitch handles the request to switch the USB mass storage side.
// there is only two state for the USB mass storage side, KVM side or Remote side.
// isKvmSide = true means switch to KVM side, otherwise switch to Remote side.
func (d *DezkVM) HandleMassStorageSideSwitch(w http.ResponseWriter, r *http.Request, instanceUuid string, isKvmSide bool) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	if _, err := targetInstance.auxController(); err != nil {
		unavailable(w, err)
		return
	}
	if err := targetInstance.SwitchDrive(isKvmSide); err != nil {
		log.Printf("Port %s: switching the USB drive failed: %v\n", instanceUuid, err)
		driveError(w, "Failed to switch the USB drive", err)
		return
	}
	w.Write([]byte("OK"))
}

// HandleGetSupportedResolutions returns the supported resolutions for a given USB KVM device instance
func (d *DezkVM) HandleGetSupportedResolutions(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	capture, err := targetInstance.captureDevice(false)
	if err != nil {
		unavailable(w, err)
		return
	}
	writeJSON(w, capture.GetSupportedResolutions())
}

// HandleGetCurrentResolution returns the current resolution for a given USB KVM device instance
func (d *DezkVM) HandleGetCurrentResolution(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	writeJSON(w, targetInstance.Resolution())
}

// HandleChangeResolution handles the request to change the capture device resolution
func (d *DezkVM) HandleChangeResolution(w http.ResponseWriter, r *http.Request, instanceUuid string, newResolution *usbcapture.CaptureResolution) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	if err := targetInstance.ChangeResolution(*newResolution); err != nil {
		http.Error(w, "Failed to change resolution: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]interface{}{
		"status":  "success",
		"message": "Resolution changed successfully. Please reconnect to the stream.",
	})
}

// HandleScreenshot handles the request to capture a screenshot from the video device
func (d *DezkVM) HandleScreenshot(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	capture, err := targetInstance.captureDevice(true)
	if err != nil {
		unavailable(w, err)
		return
	}
	capture.ServeScreenshot(w, r)
}

// HandleMouseJiggler toggles the mouse jiggler for a given instance.
// POST enables or disables based on the JSON body {"enabled": true/false}.
// GET returns the current state.
func (d *DezkVM) HandleMouseJiggler(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	prefs := targetInstance.Preferences()
	if r.Method != http.MethodGet {
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Invalid request body", http.StatusBadRequest)
			return
		}
		prefs.EnableMouseJiggler = req.Enabled
		if err := targetInstance.SetPreferences(prefs); err != nil {
			http.Error(w, "Failed to save preferences: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, map[string]bool{"enabled": prefs.EnableMouseJiggler})
}

// HandleGetPreferences returns the current preferences for a given instance.
func (d *DezkVM) HandleGetPreferences(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	writeJSON(w, targetInstance.Preferences())
}

// HandleSetPreferences changes and stores the preferences of a port. What the
// request leaves out stays as it is.
func (d *DezkVM) HandleSetPreferences(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	prefs := targetInstance.Preferences()
	prefs.Shortcuts = slices.Clone(prefs.Shortcuts) // the decoder writes into it
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&prefs); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := checkPreferences(prefs); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := targetInstance.SetPreferences(prefs); err != nil {
		http.Error(w, "Failed to save preferences: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, prefs)
}

// HandleReconnectCapture closes the V4L2 and audio devices and restarts them.
// The frontend should reload the page after this completes to re-establish streams.
func (d *DezkVM) HandleReconnectCapture(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	if err := targetInstance.RestartVideo(); err != nil {
		unavailable(w, fmt.Errorf("the capture card did not restart: %w", err))
		return
	}
	writeJSON(w, map[string]string{
		"status":  "ok",
		"message": "Capture device reconnected",
	})
}

// ---------------------------------------------------------------------------
// Storage volume info
// ---------------------------------------------------------------------------

// HandleStorageVolumeInfo returns disk-usage statistics for the mass storage
// device of the given instance (total, used, free bytes + category breakdown),
// plus the disk model name and filesystem type.
func (d *DezkVM) HandleStorageVolumeInfo(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	mountPoint, ok := d.getMountPointOrError(w, instanceUuid)
	if !ok {
		return
	}
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}

	info, err := storage.GetVolumeInfo(mountPoint)
	if err != nil {
		http.Error(w, "Failed to get volume info: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Enrich the response with disk model and filesystem type.
	diskModel := ""
	fsType := ""
	if devPath, devErr := targetInstance.GetMassStoragePath(); devErr == nil {
		if diskInfo, diskErr := storage.GetDiskInfoFromDevicePath(devPath); diskErr == nil {
			diskModel = diskInfo.Model
			if len(diskInfo.Partitions) > 0 {
				fsType = diskInfo.Partitions[0].FSType
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		*storage.VolumeInfo
		DiskModel string `json:"disk_model"`
		FSType    string `json:"fs_type"`
	}{
		VolumeInfo: info,
		DiskModel:  diskModel,
		FSType:     fsType,
	})
}

// ---------------------------------------------------------------------------
// File manager handlers
// ---------------------------------------------------------------------------

// getMountPointOrError is a shared helper that resolves the mount point for
// the instance and writes an HTTP error when it cannot be found.
func (d *DezkVM) getMountPointOrError(w http.ResponseWriter, instanceUuid string) (string, bool) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return "", false
	}
	mountPoint, err := targetInstance.GetMassStorageMountPoint()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return "", false
	}
	return mountPoint, true
}

// HandleFileManagerListDir lists the directory contents at the path given by
// the "path" query parameter (defaults to "/").
func (d *DezkVM) HandleFileManagerListDir(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	mountPoint, ok := d.getMountPointOrError(w, instanceUuid)
	if !ok {
		return
	}

	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		relPath = "/"
	}

	entries, err := storage.ListDir(mountPoint, relPath)
	if err != nil {
		http.Error(w, "Failed to list directory: "+err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(entries)
}

// HandleFileManagerCreate creates a file or directory. The JSON body must
// contain "path" (relative path) and "type" ("file" or "dir").
func (d *DezkVM) HandleFileManagerCreate(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	mountPoint, ok := d.getMountPointOrError(w, instanceUuid)
	if !ok {
		return
	}

	var req struct {
		Path string `json:"path"`
		Type string `json:"type"` // "file" or "dir"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Path == "" {
		http.Error(w, "Missing path", http.StatusBadRequest)
		return
	}

	var err error
	switch req.Type {
	case "dir":
		err = storage.CreateDir(mountPoint, req.Path)
	default: // "file" or empty
		err = storage.CreateFile(mountPoint, req.Path)
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create %s: %s", req.Type, err.Error()), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// HandleFileManagerDelete deletes the file or directory at the "path" query
// parameter (recursive for directories).
func (d *DezkVM) HandleFileManagerDelete(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	mountPoint, ok := d.getMountPointOrError(w, instanceUuid)
	if !ok {
		return
	}

	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		http.Error(w, "Missing path parameter", http.StatusBadRequest)
		return
	}

	if err := storage.Delete(mountPoint, relPath); err != nil {
		http.Error(w, "Failed to delete: "+err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// HandleFileManagerRename renames the entry at "path" to "new_name"
// (bare filename, no separators). Both are provided in the JSON body.
func (d *DezkVM) HandleFileManagerRename(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	mountPoint, ok := d.getMountPointOrError(w, instanceUuid)
	if !ok {
		return
	}

	var req struct {
		Path    string `json:"path"`
		NewName string `json:"new_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Path == "" || req.NewName == "" {
		http.Error(w, "Missing path or new_name", http.StatusBadRequest)
		return
	}

	if err := storage.Rename(mountPoint, req.Path, req.NewName); err != nil {
		http.Error(w, "Failed to rename: "+err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// HandleFileManagerMove moves the entry at "src" to "dst". Both paths are
// relative and provided in the JSON body.
func (d *DezkVM) HandleFileManagerMove(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	mountPoint, ok := d.getMountPointOrError(w, instanceUuid)
	if !ok {
		return
	}

	var req struct {
		Src string `json:"src"`
		Dst string `json:"dst"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Src == "" || req.Dst == "" {
		http.Error(w, "Missing src or dst", http.StatusBadRequest)
		return
	}

	if err := storage.Move(mountPoint, req.Src, req.Dst); err != nil {
		http.Error(w, "Failed to move: "+err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// HandleFileManagerDownload sends the file at the "path" query parameter for
// saving it.
func (d *DezkVM) HandleFileManagerDownload(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	d.sendFile(w, r, instanceUuid, storage.ServeFile)
}

// HandleFileManagerView sends the file at the "path" query parameter for
// looking at it in the page.
func (d *DezkVM) HandleFileManagerView(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	d.sendFile(w, r, instanceUuid, storage.ViewFile)
}

func (d *DezkVM) sendFile(w http.ResponseWriter, r *http.Request, instanceUuid string,
	send func(rootDir, relPath string, w http.ResponseWriter, r *http.Request) error) {
	mountPoint, ok := d.getMountPointOrError(w, instanceUuid)
	if !ok {
		return
	}
	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		http.Error(w, "Missing path parameter", http.StatusBadRequest)
		return
	}
	if err := send(mountPoint, relPath, w, r); errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "This file is not on the drive any more", http.StatusNotFound)
	} else if err != nil {
		http.Error(w, "The file cannot be read: "+err.Error(), http.StatusInternalServerError)
	}
}

// ---------------------------------------------------------------------------
// Disk format handlers
// ---------------------------------------------------------------------------

// formatRequestToSpecs converts a format API request body to a partition-spec
// list.  A request either carries an explicit "partitions" array or the legacy
// single-partition "filesystem"/"label" fields.
func formatRequestToSpecs(filesystem, label string, partitions []storage.PartitionSpec) ([]storage.PartitionSpec, error) {
	if len(partitions) > 0 {
		return partitions, nil
	}
	if filesystem == "" {
		return nil, fmt.Errorf("missing required field: filesystem or partitions")
	}
	return []storage.PartitionSpec{{Filesystem: filesystem, Label: label}}, nil
}

// formatRequest is the body of the format and format preview APIs.
type formatRequest struct {
	PartTable  string                  `json:"part_table"`
	Filesystem string                  `json:"filesystem"`
	Label      string                  `json:"label"`
	Partitions []storage.PartitionSpec `json:"partitions"`
}

func readFormatRequest(r *http.Request) (string, []storage.PartitionSpec, error) {
	var req formatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return "", nil, errors.New("Invalid request body")
	}
	specs, err := formatRequestToSpecs(req.Filesystem, req.Label, req.Partitions)
	return req.PartTable, specs, err
}

// HandleStorageFormatPreview returns a JSON description of the partition layout
// that would result from formatting the mass storage device.  No data is
// written to disk.
//
//	GET  – legacy single-partition preview; query parameters: filesystem
//	       (required), label (optional).
//	POST – multi-partition preview; JSON body:
//	       {"part_table":"msdos|gpt|" , "partitions":[{"size_mb":...,"filesystem":"...","label":"..."}]}
func (d *DezkVM) HandleStorageFormatPreview(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	devPath, err := targetInstance.GetMassStoragePath()
	if err != nil {
		unavailable(w, err)
		return
	}

	partTable := ""
	specs := []storage.PartitionSpec{{
		Filesystem: r.URL.Query().Get("filesystem"),
		Label:      r.URL.Query().Get("label"),
	}}
	if r.Method == http.MethodPost {
		if partTable, specs, err = readFormatRequest(r); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	preview, err := storage.GetFormatPreviewParts(devPath, partTable, specs)
	if err != nil {
		http.Error(w, "Format preview failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, preview)
}

// HandleStorageDiskFormat formats the mass storage device with the requested
// partition layout.  Accepts POST only.  The JSON body contains either a
// "partitions" array (with optional "part_table") or the legacy single
// partition "filesystem"/"label" fields.
//
// The disk must currently be on the KVM side.  All partitions are unmounted
// and all data on the disk is permanently erased.
func (d *DezkVM) HandleStorageDiskFormat(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	partTable, specs, err := readFormatRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := targetInstance.FormatDrive(partTable, specs); err != nil {
		log.Printf("Port %s: formatting the USB drive failed: %v\n", instanceUuid, err)
		driveError(w, "Format failed", err)
		return
	}
	writeJSON(w, map[string]string{
		"status":  "ok",
		"message": "Disk formatted successfully",
	})
}

// ---------------------------------------------------------------------------
// ISO / disk-image write handlers
// ---------------------------------------------------------------------------

// validateImageFitsDisk errors when the image is larger than the target disk.
// A size of 0 (unknown) is accepted.
func validateImageFitsDisk(devPath string, imageSize int64) error {
	diskInfo, err := storage.GetDiskInfoFromDevicePath(devPath)
	if err != nil {
		return fmt.Errorf("cannot read disk info: %w", err)
	}
	if imageSize > 0 && uint64(imageSize) > diskInfo.Size {
		return fmt.Errorf("image (%d bytes) is larger than the disk (%d bytes)", imageSize, diskInfo.Size)
	}
	return nil
}

// HandleISOWriteStart writes a stored image file (isoPath, resolved by the
// caller from the ISO library) to the instance's mass storage device. The
// answer is the job that does it.
func (d *DezkVM) HandleISOWriteStart(w http.ResponseWriter, r *http.Request, instanceUuid, isoPath, user string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	job, err := targetInstance.WriteStoredImage(isoPath, user)
	if err != nil {
		driveError(w, "The image cannot be written", err)
		return
	}
	writeJSON(w, job.View())
}

// ---------------------------------------------------------------------------
// ATX power control handlers
// ---------------------------------------------------------------------------

// HandleATXState returns the remote computer's ATX front-panel LED states.
func (d *DezkVM) HandleATXState(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	if err := targetInstance.needs(settings.Power); err != nil {
		unavailable(w, err)
		return
	}
	aux, err := targetInstance.auxController()
	if err != nil {
		unavailable(w, err)
		return
	}
	status, err := aux.GetStatus()
	if err != nil {
		unavailable(w, fmt.Errorf("Failed to read ATX state: %w", err))
		return
	}
	writeJSON(w, map[string]bool{
		"power_led": status.PowerLEDOn,
		"hdd_led":   status.HDDLEDOn,
	})
}

// HandleATXTrigger presses a front-panel button of the remote computer. POST
// with JSON body {"action":"power_click"|"power_hold"|"reset_click"}. The
// request takes as long as the button is held.
func (d *DezkVM) HandleATXTrigger(w http.ResponseWriter, r *http.Request, instanceUuid string) {
	targetInstance, ok := d.portOrError(w, instanceUuid)
	if !ok {
		return
	}
	var req struct {
		Action Button `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, known := buttonTimes[req.Action]; !known {
		http.Error(w, "Invalid action: must be power_click, power_hold or reset_click", http.StatusBadRequest)
		return
	}
	if err := targetInstance.needs(settings.Power); err != nil {
		unavailable(w, err)
		return
	}
	if _, err := targetInstance.auxController(); err != nil {
		unavailable(w, err)
		return
	}
	if err := targetInstance.PressButton(req.Action); err != nil {
		http.Error(w, "Failed to press button: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"status": "ok", "action": string(req.Action)})
}

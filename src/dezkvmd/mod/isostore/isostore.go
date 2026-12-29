package isostore

/*
	isostore.go - the image library

	Images are stored in one folder of the KVM host and can be written to the
	USB drive of any port unit. Only .iso and .img files are accepted. How they
	get here is in uploads.go.

	Files that start with a dot are not images: .info.json keeps what is known
	about the images, .uploads has what did not arrive completely yet.
*/

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/upload"
	"imuslab.com/dezkvm/dezkvmd/mod/winusb"
)

const (
	infoFile = ".info.json"

	// oldTempSuffix marked unfinished uploads of earlier versions
	oldTempSuffix = ".part"
)

// ErrNotFound is returned for an image or upload that is not here.
var ErrNotFound = errors.New("not found")

// Entry describes one stored image file.
type Entry struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	SHA256  string    `json:"sha256,omitempty"` // not for files that somebody put into the folder
	User    string    `json:"user,omitempty"`   // who added it
	// Kind tells how it gets onto a USB drive, see mod/winusb
	Kind winusb.Kind `json:"kind,omitempty"`
}

// Manager provides access to the ISO storage directory.
type Manager struct {
	dir     string
	changed func()

	store *upload.Store // of the uploads

	mu   sync.Mutex
	info map[string]Entry // by name, only right if size and time still fit
}

// NewManager creates the storage directory when missing. changed is called
// whenever images or uploads come, go or change.
func NewManager(dir string, changed func()) (*Manager, error) {
	if dir == "" {
		return nil, errors.New("iso store directory not specified")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create iso store directory %s: %w", dir, err)
	}
	m := &Manager{dir: dir, changed: changed, info: map[string]Entry{}}
	if raw, err := os.ReadFile(filepath.Join(dir, infoFile)); err == nil {
		_ = json.Unmarshal(raw, &m.info) // without it only the hashes are missing
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), oldTempSuffix) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	if err := m.openStore(); err != nil {
		return nil, fmt.Errorf("failed to open iso store directory %s: %w", dir, err)
	}
	return m, nil
}

// SanitizeName validates a user-supplied image file name.  The name must be a
// bare file name (no path separators) with a .iso or .img extension.
func SanitizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("empty file name")
	}
	if strings.ContainsAny(name, "/\\\x00") || name != filepath.Base(name) || strings.HasPrefix(name, ".") || len(name) > 240 {
		return "", errors.New("invalid file name")
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext != ".iso" && ext != ".img" {
		return "", errors.New("only .iso and .img files are allowed")
	}
	return name, nil
}

// GetPath returns the path of a stored image, verifying that the file exists.
func (m *Manager) GetPath(name string) (string, error) {
	clean, err := SanitizeName(name)
	if err != nil {
		return "", err
	}
	fullPath := filepath.Join(m.dir, clean)
	if info, err := os.Stat(fullPath); err != nil || info.IsDir() {
		return "", fmt.Errorf("image %s %w", clean, ErrNotFound)
	}
	return fullPath, nil
}

func (m *Manager) exists(name string) bool {
	_, err := m.GetPath(name)
	return err == nil
}

// List returns all stored images sorted by name.
func (m *Manager) List() ([]Entry, error) {
	files, err := os.ReadDir(m.dir)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	result, looked := []Entry{}, false
	for _, file := range files {
		if _, err := SanitizeName(file.Name()); err != nil || file.IsDir() {
			continue // not an image
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		e := Entry{Name: file.Name(), Size: info.Size(), ModTime: info.ModTime()}
		if known := m.info[e.Name]; known.Size == e.Size && known.ModTime.Equal(e.ModTime) {
			e.SHA256, e.User, e.Kind = known.SHA256, known.User, known.Kind
		}
		if e.Kind == "" {
			if e.Kind = kindOf(filepath.Join(m.dir, e.Name)); e.Kind != "" {
				m.info[e.Name] = Entry{Size: e.Size, ModTime: e.ModTime, SHA256: e.SHA256, User: e.User, Kind: e.Kind}
				looked = true
			}
		}
		result = append(result, e)
	}
	if looked {
		// Forget what somebody took out of the folder
		maps.DeleteFunc(m.info, func(name string, _ Entry) bool {
			return !slices.ContainsFunc(result, func(e Entry) bool { return e.Name == name })
		})
		m.saveInfoLocked()
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name) })
	return result, nil
}

// Reset forgets who used the library: names of users and uploads that are not
// complete. With images it deletes all images too. No Manager may be open.
func Reset(dir string, images bool) error {
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	problems := []error{os.RemoveAll(filepath.Join(dir, uploadsFolder))}
	for _, file := range files {
		_, err := SanitizeName(file.Name())
		if images && err == nil && !file.IsDir() {
			problems = append(problems, os.Remove(filepath.Join(dir, file.Name())))
		}
	}
	name := filepath.Join(dir, infoFile)
	m := &Manager{dir: dir, info: map[string]Entry{}}
	raw, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.Join(problems...)
	}
	if images || err != nil || json.Unmarshal(raw, &m.info) != nil {
		return errors.Join(append(problems, os.Remove(name))...)
	}
	for image, e := range m.info {
		e.User = ""
		m.info[image] = e
	}
	m.saveInfoLocked()
	return errors.Join(problems...)
}

func kindOf(path string) winusb.Kind {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	return winusb.Look(f)
}

// saveInfoLocked keeps what is known about the images. The library works
// without it, so problems are not reported.
func (m *Manager) saveInfoLocked() {
	raw, err := json.MarshalIndent(m.info, "", "  ")
	if err != nil {
		return
	}
	name := filepath.Join(m.dir, infoFile)
	if os.WriteFile(name+".new", raw, 0644) == nil {
		_ = os.Rename(name+".new", name)
	}
}

// Delete removes a stored image.
func (m *Manager) Delete(name string) error {
	defer m.changed()
	m.mu.Lock()
	defer m.mu.Unlock()
	fullPath, err := m.GetPath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(fullPath); err != nil {
		return err
	}
	delete(m.info, filepath.Base(fullPath))
	m.saveInfoLocked()
	return nil
}

// Rename renames a stored image; the new name must keep a valid extension.
func (m *Manager) Rename(oldName, newName string) error {
	defer m.changed()
	m.mu.Lock()
	defer m.mu.Unlock()
	oldPath, err := m.GetPath(oldName)
	if err != nil {
		return err
	}
	newName, err = SanitizeName(newName)
	if err != nil {
		return err
	}
	if m.exists(newName) {
		return fmt.Errorf("an image named %s already exists", newName)
	}
	if err := os.Rename(oldPath, filepath.Join(m.dir, newName)); err != nil {
		return err
	}
	oldName = filepath.Base(oldPath)
	if e, ok := m.info[oldName]; ok {
		delete(m.info, oldName)
		m.info[newName] = e
		m.saveInfoLocked()
	}
	return nil
}

/* ---- HTTP handlers ---- */

func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, what string, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, ErrNotFound) {
		status = http.StatusNotFound
	}
	http.Error(w, what+err.Error(), status)
}

// HandleList responds with the stored images, the unfinished uploads and the
// disk space. GET only.
func (m *Manager) HandleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	entries, err := m.List()
	if err != nil {
		http.Error(w, "Failed to list images: "+err.Error(), http.StatusInternalServerError)
		return
	}
	free, total, _ := diskSpace(m.dir)
	respond(w, map[string]any{"isos": entries, "uploads": m.Uploads(), "free_b": free, "total_b": total})
}

// HandleDelete removes the image given by the "name" query parameter.
// DELETE only.
func (m *Manager) HandleDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := m.Delete(r.URL.Query().Get("name")); err != nil {
		fail(w, "Failed to delete: ", err)
		return
	}
	respond(w, map[string]string{"status": "ok"})
}

// HandleDeleteUpload forgets an unfinished upload, also one that is running.
func (m *Manager) HandleDeleteUpload(w http.ResponseWriter, r *http.Request) {
	if err := m.DeleteUpload(r.PathValue("id")); err != nil {
		fail(w, "", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleRename renames an image.  POST with JSON body {"name":"...","new_name":"..."}.
func (m *Manager) HandleRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Name    string `json:"name"`
		NewName string `json:"new_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := m.Rename(req.Name, req.NewName); err != nil {
		fail(w, "Failed to rename: ", err)
		return
	}
	respond(w, map[string]string{"status": "ok"})
}

// HandleDownload serves the image given by the "name" query parameter as an
// HTTP download.  GET only.
func (m *Manager) HandleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	fullPath, err := m.GetPath(r.URL.Query().Get("name"))
	if err != nil {
		fail(w, "", err)
		return
	}
	f, err := os.Open(fullPath)
	if err != nil {
		http.Error(w, "Failed to open image: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "Failed to stat image: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(fullPath)))
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

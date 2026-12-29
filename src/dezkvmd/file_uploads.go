package main

/*
	file_uploads.go - files that go from a page to the USB drive of a port

	They come over a websocket (see mod/upload) and what is not complete waits
	on the drive (see mod/driveupload).
*/

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

func handleFileUpload(w http.ResponseWriter, r *http.Request) {
	u, port := authManager.UserOf(r), r.PathValue("uuid")
	conn, err := uploadUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	upload.Serve(r.Context(), conn, func(ctx context.Context, s upload.Start) (upload.Target, context.Context, func(bool), error) {
		uploads, err := uploadsOf(port)
		if err != nil {
			return nil, nil, nil, err
		}
		t, ctx, release, err := uploads.Open(u.NameOrNone())(ctx, s)
		return notedUpload{t, func(result upload.Result) { fileNotes.add(u, port, result.Name) }}, ctx, release, err
	})
}

func uploadsOf(port string) (*upload.Store, error) {
	unit, err := dezkvmManager.GetInstanceByUUID(port)
	if err != nil {
		return nil, err
	}
	return unit.Uploads()
}

// handleFileUploads lists what is not complete yet. While the drive is away
// there is nothing.
func handleFileUploads(w http.ResponseWriter, r *http.Request) {
	list := []upload.Unfinished{}
	uploads, err := uploadsOf(r.PathValue("uuid"))
	switch {
	case err == nil:
		list = uploads.List()
	case !errors.Is(err, upload.ErrAway):
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	sendJSON(w, map[string]any{"uploads": list})
}

func handleDeleteFileUpload(w http.ResponseWriter, r *http.Request) {
	uploads, err := uploadsOf(r.PathValue("uuid"))
	if err == nil {
		err = uploads.Delete(r.PathValue("id"))
	}
	switch {
	case errors.Is(err, upload.ErrUnknown):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, upload.ErrAway):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

/* ---- Activity ---- */

// noteAfter is how long a user has to be quiet until the uploads are noted.
var noteAfter = 10 * time.Second

// uploadNotes writes one note for files that come together. A folder full of
// photos would push everything else out of the list.
type uploadNotes struct {
	mu   sync.Mutex
	open map[string]*uploadNote
}

type uploadNote struct {
	user  *auth.User
	port  string
	first string
	count int
	timer *time.Timer
}

var fileNotes = uploadNotes{open: map[string]*uploadNote{}}

func (n *uploadNotes) add(u *auth.User, port, name string) {
	key := port + "/" + u.NameOrNone()
	n.mu.Lock()
	defer n.mu.Unlock()
	if o := n.open[key]; o != nil {
		o.count++
		o.timer.Reset(noteAfter)
		return
	}
	n.open[key] = &uploadNote{user: u, port: port, first: name, count: 1, timer: time.AfterFunc(noteAfter, func() { n.write(key) })}
}

func (n *uploadNotes) write(key string) {
	n.mu.Lock()
	o := n.open[key]
	delete(n.open, key)
	n.mu.Unlock()
	if o == nil {
		return
	}
	what := cutText(o.first)
	if o.count > 1 {
		what = fmt.Sprintf("%s and %d more", what, o.count-1)
	}
	note(o.user, o.port, "Uploaded "+what+" to the USB drive", "")
}

// writeAll is for the end of the program.
func (n *uploadNotes) writeAll() {
	n.mu.Lock()
	keys := make([]string, 0, len(n.open))
	for key := range n.open {
		keys = append(keys, key)
	}
	n.mu.Unlock()
	for _, key := range keys {
		n.write(key)
	}
}

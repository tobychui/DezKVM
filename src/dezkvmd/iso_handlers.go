package main

/*
	iso_handlers.go - the image library, and images that go from a page
	straight to a USB drive

	Both kinds of uploads use a websocket (see mod/upload), so they get
	through proxies that limit the size of a request.
*/

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

// keepDriveUpload is how long the end of an upload is remembered, for a page
// that lost its connection at the last moment.
const keepDriveUpload = 10 * time.Minute

// libraryChanged makes the open pages load the list again. It says nothing
// about the images, because not everybody may see them.
func libraryChanged() { eventHub.Publish(events.Event{Type: "library"}) }

// Requests from other web sites never get here, see security.go
var uploadUpgrader = websocket.Upgrader{
	ReadBufferSize:  64 << 10,
	WriteBufferSize: 4096,
	CheckOrigin:     func(*http.Request) bool { return true },
}

func handleISOList(w http.ResponseWriter, r *http.Request)   { isoManager.HandleList(w, r) }
func handleISODelete(w http.ResponseWriter, r *http.Request) { isoManager.HandleDelete(w, r) }
func handleISODeleteUpload(w http.ResponseWriter, r *http.Request) {
	isoManager.HandleDeleteUpload(w, r)
}
func handleISORename(w http.ResponseWriter, r *http.Request)   { isoManager.HandleRename(w, r) }
func handleISODownload(w http.ResponseWriter, r *http.Request) { isoManager.HandleDownload(w, r) }

// notedUpload writes down when an upload is complete.
type notedUpload struct {
	upload.Target
	done func(upload.Result)
}

func (n notedUpload) Finish(ctx context.Context, hash string, checked func(int64)) (upload.Result, error) {
	result, err := n.Target.Finish(ctx, hash, checked)
	if err == nil {
		n.done(result)
	}
	return result, err
}

// handleISOUpload takes an image for the library.
func handleISOUpload(w http.ResponseWriter, r *http.Request) {
	u := authManager.UserOf(r)
	conn, err := uploadUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	open := isoManager.OpenUpload(u.NameOrNone())
	upload.Serve(r.Context(), conn, func(ctx context.Context, s upload.Start) (upload.Target, context.Context, func(bool), error) {
		t, ctx, release, err := open(ctx, s)
		return notedUpload{t, func(result upload.Result) {
			note(u, "", "Added the image "+cutText(result.Name)+" to the library", "")
		}}, ctx, release, err
	})
}

// handleISOWriteUpload writes an image to the USB drive while it arrives.
func handleISOWriteUpload(w http.ResponseWriter, r *http.Request) {
	u := authManager.UserOf(r)
	conn, err := uploadUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	upload.Serve(r.Context(), conn, driveUploads.open(r.PathValue("uuid"), u))
}

// streams are the images on their way to USB drives.
type streams struct {
	mu  sync.Mutex
	all map[string]*upload.Stream
}

var driveUploads = streams{all: map[string]*upload.Stream{}}

func (d *streams) open(port string, u *auth.User) upload.Open {
	return func(ctx context.Context, s upload.Start) (upload.Target, context.Context, func(bool), error) {
		stream, err := d.find(port, u, s)
		if err != nil {
			return nil, nil, nil, err
		}
		ctx, release := stream.Connect(ctx)
		return stream, ctx, release, nil
	}
}

// find starts to write if the page did not do that before.
func (d *streams) find(port string, u *auth.User, s upload.Start) (*upload.Stream, error) {
	key := port + "/" + u.NameOrNone() + "/" + s.ID
	d.mu.Lock()
	defer d.mu.Unlock()
	if stream := d.all[key]; stream != nil {
		_, err := stream.Over()
		return stream, err
	}
	switch {
	case s.Again:
		return nil, errors.New("the connection was lost for too long, start again")
	case s.ID == "" || s.Size <= 0:
		return nil, errors.New("the file is empty")
	}
	unit, err := dezkvmManager.GetInstanceByUUID(port)
	if err != nil {
		return nil, err
	}
	stream := upload.NewStream(s.Name, s.Size)
	job, err := unit.WriteImage(cutText(s.Name), s.Size, stream, u.NameOrNone(), stream.Close)
	if err != nil {
		return nil, err
	}
	note(u, port, "Started to write "+cutText(s.Name)+" to the USB drive", "")
	// A job that was stopped must not wait for data that never comes
	context.AfterFunc(job.Context(), stream.Close)
	stream.Follow(func() error {
		err := job.Wait()
		time.AfterFunc(keepDriveUpload, func() {
			d.mu.Lock()
			delete(d.all, key)
			d.mu.Unlock()
		})
		return err
	})
	d.all[key] = stream
	return stream, nil
}

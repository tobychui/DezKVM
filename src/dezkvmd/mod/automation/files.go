package automation

/*
	files.go - the USB drive of a port, the image library, and uploads

	A file comes in one request, or as an upload in several parts for proxies
	that limit the size or the time of a request.
*/

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"os"
	"strings"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

const (
	maxEntries = 10000 // of a folder
	// checkTime is how long the check at the end of an upload may take before
	// the script has to ask again.
	checkTime = 45 * time.Second
	library   = "images" // instead of a port in the ID of an upload
)

var fileRoutes = []route{
	{"POST /ports/{port}/drive", auth.Files, "Switch the USB drive", switchDrive},
	{"GET /ports/{port}/files", auth.Files, "List a folder", listFiles},
	{"DELETE /ports/{port}/files", auth.Files, "Delete a file", deleteFile},
	{"GET /ports/{port}/files/content", auth.Files, "Read a file", readFile},
	{"PUT /ports/{port}/files/content", auth.Files, "Upload a file to the USB drive", writeFile},
	{"POST /ports/{port}/files/folder", auth.Files, "Make a folder", makeFolder},
	{"POST /ports/{port}/files/move", auth.Files, "Move a file", moveFile},
	{"POST /ports/{port}/image", auth.Power, "Write an image to the USB drive", writeImage},
	{"GET /images", auth.See, "", listImages},
	{"PUT /images/{name}", auth.Power, "Add an image to the library", addImage},
	{"DELETE /images/{name}", auth.Power, "Delete an image of the library", deleteImage},
	{"POST /uploads", auth.See, "", startUpload}, // the permission depends on where it goes
	{"GET /uploads/{id}", auth.See, "", showUpload},
	{"PUT /uploads/{id}", auth.See, "", takePart},
	{"POST /uploads/{id}/finish", auth.See, "", finishUpload},
	{"DELETE /uploads/{id}", auth.See, "", deleteUpload},
}

// longAgo is a time in the past, which ends reading and writing at once.
var longAgo = time.Unix(1, 0)

// output ends a connection on which nothing moves, but not one that is slow.
// It ends as well when the script may not go on.
type output struct {
	http.ResponseWriter
	ctx   context.Context
	close func() bool
}

func (rq *request) output() output {
	return output{rq.w, rq.ctx, context.AfterFunc(rq.ctx, func() {
		_ = http.NewResponseController(rq.w).SetWriteDeadline(longAgo)
	})}
}

func (o output) Unwrap() http.ResponseWriter { return o.ResponseWriter }

func (o output) Write(b []byte) (int, error) {
	_ = http.NewResponseController(o.ResponseWriter).SetWriteDeadline(time.Now().Add(quietTime))
	if o.ctx.Err() != nil { // looks after setting the time, see output()
		return 0, o.ctx.Err()
	}
	return o.ResponseWriter.Write(b)
}

// body is the same for what the script sends.
type body struct{ rq *request }

func (b body) Read(p []byte) (int, error) {
	_ = http.NewResponseController(b.rq.w).SetReadDeadline(time.Now().Add(quietTime))
	if b.rq.ctx.Err() != nil || b.rq.stopped.Load() {
		return 0, os.ErrDeadlineExceeded
	}
	return b.rq.r.Body.Read(p)
}

// stop ends reading, for example when the drive is pulled out.
func (rq *request) stop() {
	rq.stopped.Store(true)
	_ = http.NewResponseController(rq.w).SetReadDeadline(longAgo)
}

/* ---- USB drive ---- */

func switchDrive(rq *request) error {
	var in struct {
		To string `json:"to"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	return rq.done(rq.SwitchDrive(in.To))
}

func listFiles(rq *request) error {
	folder := rq.text("path", "/")
	if err := rq.parameters(); err != nil {
		return err
	}
	name, list, more, err := rq.ListFiles(folder, maxEntries)
	if err != nil {
		return err
	}
	return rq.reply(http.StatusOK, map[string]any{"path": name, "entries": list, "more": more})
}

func readFile(rq *request) error {
	name := rq.text("path", "")
	if err := rq.parameters(); err != nil {
		return err
	}
	file, info, err := rq.OpenFile(name)
	if err != nil {
		return err
	}
	defer file.Close()
	h := rq.w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()}))
	out := rq.output()
	defer out.close()
	http.ServeContent(out, rq.r, "", info.ModTime(), file)
	return nil // the answer has begun, a problem ends the connection
}

func deleteFile(rq *request) error {
	name := rq.text("path", "")
	if err := rq.parameters(); err != nil {
		return err
	}
	return rq.done(rq.DeleteFile(name))
}

func makeFolder(rq *request) error {
	var in struct {
		Path string `json:"path"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	return rq.done(rq.MakeFolder(in.Path))
}

func moveFile(rq *request) error {
	var in struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	return rq.done(rq.MoveFile(in.From, in.To))
}

// size is how large the file in the request is.
func (rq *request) size() (int64, error) {
	if rq.r.ContentLength < 0 {
		return 0, bad("the request needs a Content-Length, or use an upload in parts")
	}
	return rq.r.ContentLength, nil
}

func writeFile(rq *request) error {
	path, replace := rq.text("path", ""), rq.flag("replace")
	size, err := rq.size()
	if err = errors.Join(rq.parameters(), err); err != nil {
		return err
	}
	folder, name, err := rq.CheckTarget(path, replace)
	if err != nil {
		return err
	}
	rq.Action = "Uploaded " + name + " to the USB drive"
	uploads, err := rq.DriveUploads()
	if err != nil {
		return err
	}
	done, err := uploads.Whole(rq.ctx, folder, name, size, replace, body{rq}, rq.stop)
	if err != nil {
		return err
	}
	return rq.reply(http.StatusCreated, done)
}

/* ---- Images ---- */

func listImages(rq *request) error {
	if err := rq.parameters(); err != nil {
		return err
	}
	images, err := rq.Host.Images()
	if err != nil {
		return err
	}
	if images == nil {
		images = []operate.Image{}
	}
	return rq.reply(http.StatusOK, map[string]any{"images": images})
}

func addImage(rq *request) error {
	name, replace := rq.r.PathValue("name"), rq.flag("replace")
	rq.Action = "Added the image " + name + " to the library"
	size, err := rq.size()
	if err = errors.Join(rq.parameters(), err); err != nil {
		return err
	}
	if err := rq.CheckImage(name, replace); err != nil {
		return err
	}
	uploads, err := rq.LibraryUploads()
	if err != nil {
		return err
	}
	done, err := uploads.Whole(rq.ctx, "", name, size, replace, body{rq}, rq.stop)
	if err != nil {
		return err
	}
	return rq.reply(http.StatusCreated, done)
}

func deleteImage(rq *request) error {
	if err := rq.parameters(); err != nil {
		return err
	}
	return rq.done(rq.DeleteImage(rq.r.PathValue("name")))
}

func writeImage(rq *request) error {
	var in struct {
		Image string `json:"image"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	return rq.started(rq.WriteImage(rq.ctx, in.Image))
}

/* ---- Uploads in parts ---- */

// uploads returns those of a port, or of the image library.
func (rq *request) uploads(port string) (*operate.Uploads, error) {
	if port == library {
		rq.Need = auth.Power
		return rq.LibraryUploads()
	}
	rq.Need = auth.Files
	if err := rq.Use(port); err != nil {
		return nil, err
	}
	return rq.DriveUploads()
}

// ofUpload finds the uploads that the {id} of the request belongs to.
func (rq *request) ofUpload() (uploads *operate.Uploads, place, id string, err error) {
	if err := rq.parameters(); err != nil {
		return nil, "", "", err
	}
	place, id, _ = strings.Cut(rq.r.PathValue("id"), ".")
	if place == "" || id == "" {
		return nil, "", "", upload.ErrUnknown
	}
	uploads, err = rq.uploads(place)
	return uploads, place, id, err
}

func startUpload(rq *request) error {
	var in struct {
		Port    string `json:"port"`
		Path    string `json:"path"`
		Image   string `json:"image"`
		Size    *int64 `json:"size_bytes"`
		Replace bool   `json:"replace"`
	}
	if err := rq.read(&in); err != nil {
		return err
	}
	if in.Size == nil || (in.Image == "") == (in.Path == "") {
		return bad("an upload needs size_bytes, and either port and path, or image")
	}
	place, folder, name := library, "", in.Image
	if in.Image == "" {
		rq.Need = auth.Files
		p, err := rq.FindPort(in.Port)
		if err != nil {
			return err
		}
		place = p.ID
	}
	uploads, err := rq.uploads(place)
	if err != nil {
		return err
	}
	if in.Image != "" {
		err = rq.CheckImage(name, in.Replace)
	} else {
		folder, name, err = rq.CheckTarget(in.Path, in.Replace)
	}
	if err != nil {
		return err
	}
	started, err := uploads.Start(rq.ctx, folder, name, *in.Size, in.Replace)
	if err != nil {
		return err
	}
	started.ID = place + "." + started.ID
	return rq.reply(http.StatusCreated, started)
}

func showUpload(rq *request) error {
	uploads, place, id, err := rq.ofUpload()
	if err != nil {
		return err
	}
	found, err := uploads.Find(id)
	if err != nil {
		return err
	}
	found.ID = place + "." + found.ID
	return rq.reply(http.StatusOK, found)
}

func takePart(rq *request) error {
	from := rq.whole("from", -1)
	uploads, place, id, err := rq.ofUpload()
	if err != nil {
		return err
	}
	if from < 0 {
		return bad("say with from at which byte of the file this part starts")
	}
	found, err := uploads.Receive(rq.ctx, id, from, body{rq}, rq.stop)
	if err != nil {
		if rq.CodeOf(err) == operate.WrongPart {
			rq.received = &found.Received
		}
		return err
	}
	found.ID = place + "." + found.ID
	return rq.reply(http.StatusOK, found)
}

func finishUpload(rq *request) error {
	uploads, place, id, err := rq.ofUpload()
	if err != nil {
		return err
	}
	found, err := uploads.Finish(rq.ctx, id, checkTime)
	if err != nil {
		return err
	}
	found.ID = place + "." + found.ID
	status := http.StatusOK
	if !found.Done {
		status = http.StatusAccepted // ask again
	}
	return rq.reply(status, found)
}

func deleteUpload(rq *request) error {
	uploads, _, id, err := rq.ofUpload()
	if err != nil {
		return err
	}
	if err := uploads.Delete(id); err != nil {
		return err
	}
	return rq.reply(http.StatusOK, map[string]string{"done": "Deleted the upload"})
}

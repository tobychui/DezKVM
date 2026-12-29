package storage

/*
	view.go

	Sends files to the file viewer of the page, which shows pictures, films,
	sound, PDF files and texts.
*/

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"

	"imuslab.com/dezkvm/dezkvmd/mod/filecopy"
)

const svgType = "image/svg+xml"

// viewTypes are the files that browsers show or play by themselves. The list
// is part of the program because every system has its own idea of these types.
var viewTypes = map[string]string{
	".png": "image/png", ".apng": "image/apng", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".jpe": "image/jpeg", ".jfif": "image/jpeg",
	".bmp": "image/bmp", ".ico": "image/x-icon", ".svg": svgType, ".jxl": "image/jxl",
	".tif": "image/tiff", ".tiff": "image/tiff", ".heic": "image/heic", ".heif": "image/heif",
	// A QuickTime film is an MP4 in all but name, and most browsers only play it as one
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/mp4", ".3gp": "video/3gpp",
	".webm": "video/webm", ".mkv": "video/x-matroska", ".ogv": "video/ogg",
	".mp3": "audio/mpeg", ".mp2": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".flac": "audio/flac",
	".wav": "audio/wav", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg", ".weba": "audio/webm",
	".aif": "audio/aiff", ".aiff": "audio/aiff",
	".pdf": "application/pdf",
}

// ViewFile sends the file at relPath for the file viewer.
//
// A web page from the drive would run as part of the DezKVM page and could do
// everything that the user may do. So only the types above are sent as what
// they are, texts and all other files as plain data. SVG pictures can contain
// scripts too: they work as a picture in a page, and opening one on its own
// saves it.
func ViewFile(rootDir, relPath string, w http.ResponseWriter, r *http.Request) error {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	name := filecopy.Clean(relPath)
	info, err := statFile(root, name)
	root.Close()
	if err != nil {
		return err
	}

	kind, disposition := viewTypes[strings.ToLower(path.Ext(name))], "inline"
	if kind == "" || kind == svgType {
		disposition = "attachment"
	}
	if kind == "" {
		kind = "application/octet-stream"
	}
	policy := "sandbox; default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'"
	if kind == "application/pdf" {
		policy = "frame-ancestors 'self'" // the PDF viewers of the browsers do not work with the rest
	}
	header := w.Header()
	header.Set("Content-Type", kind)
	header.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": path.Base(name)}))
	header.Set("Content-Security-Policy", policy)
	// The browser may keep the file, but has to ask whether it is still the same
	header.Set("Cache-Control", "private, no-cache")
	header.Set("ETag", fmt.Sprintf(`"%x-%x"`, info.Size(), info.ModTime().UnixNano()))
	http.ServeContent(w, r, "", info.ModTime(), &lentFile{dir: rootDir, name: name, info: info})
	return nil
}

var errFileChanged = errors.New("the file has changed")

// readAhead is how much of a file is read at once.
const readAhead = 512 << 10

// lentFile reads a file but only has it open while it reads. The browser
// takes a film as slowly as it plays, and not at all while it is paused. An
// open file would keep the drive from being unmounted all that time.
type lentFile struct {
	dir, name string
	info      fs.FileInfo
	at        int64
	part      []byte // what was read last
	partAt    int64
}

func (f *lentFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += f.at
	case io.SeekEnd:
		offset += f.info.Size()
	}
	if offset < 0 {
		return 0, fs.ErrInvalid
	}
	f.at = offset
	return offset, nil
}

func (f *lentFile) Read(p []byte) (int, error) {
	if f.at >= f.info.Size() {
		return 0, io.EOF
	}
	if f.at < f.partAt || f.at >= f.partAt+int64(len(f.part)) {
		if err := f.readPart(); err != nil {
			return 0, err
		}
	}
	n := copy(p, f.part[f.at-f.partAt:])
	f.at += int64(n)
	return n, nil
}

func (f *lentFile) readPart() error {
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.Open(f.name)
	if err != nil {
		return err
	}
	defer file.Close()
	// Another drive may be here by now
	if info, err := file.Stat(); err != nil {
		return err
	} else if info.Size() != f.info.Size() || !info.ModTime().Equal(f.info.ModTime()) {
		return errFileChanged
	}
	if size := min(readAhead, f.info.Size()-f.at); int64(cap(f.part)) < size {
		f.part = make([]byte, size)
	}
	n, err := file.ReadAt(f.part[:cap(f.part)], f.at)
	f.part, f.partAt = f.part[:n], f.at
	if n == 0 {
		return err
	}
	return nil
}

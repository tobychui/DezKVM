package upload

/*
	upload - takes large files in small, checked pieces over a websocket

	A request with a whole image does not get through a proxy like Cloudflare,
	which allows 100 MB, and has to start again from zero when the connection
	breaks. Here a file comes in chunks. The page may go away and come back:
	it learns how much is here and goes on from there.

	  page  {"type": "start", "id", "name", "folder", "size", "replace", "again"}
	  host  {"type": "state", "id", "chunk", "have", "hashes"}
	  page  {"type": "begin", "from": n}   the first n chunks are the same
	  page  chunks: number (4 bytes, big endian), SHA-256 (32 bytes), data
	  host  {"type": "writing", "done": bytes}
	  host  {"type": "written", "have": n} they are on the disk
	  page  {"type": "finish", "hash"}     SHA-256 over the hashes of all chunks
	  host  {"type": "checking", "done": bytes}
	  host  {"type": "done", "name", "sha256"}, or "state" again if a chunk
	        turned out to be damaged

	{"type": "error", "message", "code"} ends it. The code "again" means that
	the page should connect again, "moved" that another page goes on with it,
	"gone" that it has to start from the beginning, "away" that it can go on
	when the USB drive is back.

	A page that pauses or is closed ends the websocket normally. Without that,
	or with the code 4000, it lost the connection and will be back soon.
*/

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// ChunkSize is how much one message carries.
	ChunkSize  = 1 << 20
	headerSize = 4 + sha256.Size

	// flushBytes and flushAfter bound what is not on the disk yet. Writing
	// gigabytes to the memory first would block the host for minutes later.
	flushBytes = 8 << 20
	flushAfter = time.Second
	// readAhead is how many chunks wait while the disk is busy
	readAhead = 8

	startTimeout  = 15 * time.Second
	readTimeout   = 60 * time.Second
	writeTimeout  = 15 * time.Second
	pingInterval  = 20 * time.Second
	checkInterval = 500 * time.Millisecond

	closeLoggedOut = 4003 // makes the page go to the login page
)

var (
	// ErrMoved ends a connection because a newer one goes on with the upload.
	ErrMoved = errors.New("the upload goes on in another window")
	// ErrDeleted ends the connection of an upload that is gone.
	ErrDeleted = errors.New("the upload was deleted on the KVM host")
	// ErrAway ends the uploads to a USB drive that leaves.
	ErrAway = errors.New("the KVM does not have the USB drive")
	// ErrAgain wraps problems that are gone after connecting again.
	ErrAgain = errors.New("the upload was interrupted")
	// ErrDamaged is returned by Finish when chunks have to be sent again.
	// State tells which.
	ErrDamaged = errors.New("the stored data is damaged")

	errGone = errors.New("the page is gone")
)

// Start is the first message of the page.
type Start struct {
	ID      string `json:"id"` // made up by the page, the same when it comes back
	Name    string `json:"name"`
	Folder  string `json:"folder"` // on a USB drive
	Size    int64  `json:"size"`
	Replace bool   `json:"replace"` // an existing file with this name
	Again   bool   `json:"again"`   // the page had a connection before
}

// State is what the host has already.
type State struct {
	ID     string  `json:"id"`
	Have   int     `json:"have"`             // chunks
	Hashes []byte  `json:"hashes,omitempty"` // SHA-256 of each of them, if it is known
	Done   *Result `json:"-"`                // everything is over
}

// Result is a finished upload.
type Result struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256,omitempty"`
	Size   int64  `json:"-"`
}

// Target takes the chunks of one file. Only one connection uses it at a time.
type Target interface {
	State() State
	// Begin forgets everything behind the first n chunks.
	Begin(n int) error
	// Write gets the chunks in their order. It must not keep data.
	Write(n int, data []byte, hash [sha256.Size]byte) error
	// Flush returns when everything that was written is safe. It calls written
	// now and then with the bytes of the file that are on the disk.
	Flush(written func(done int64)) error
	// Finish checks the whole file and puts it into its place. hash is the
	// SHA-256 over the hashes of all chunks. It calls checked now and then.
	Finish(ctx context.Context, hash string, checked func(done int64)) (Result, error)
}

// Open finds or creates the target. The context ends when somebody else needs
// it. release is called when the connection is over. back tells that the page
// lost it and will probably connect again.
type Open func(ctx context.Context, s Start) (t Target, tctx context.Context, release func(back bool), err error)

// Chunks returns how many chunks a file has.
func Chunks(size int64) int { return int((size + ChunkSize - 1) / ChunkSize) }

// ChunkLen returns the length of chunk n.
func ChunkLen(size int64, n int) int {
	return int(min(ChunkSize, size-int64(n)*ChunkSize))
}

/* ---- Connection ---- */

type message struct {
	Type string `json:"type"`
	Start
	From int    `json:"from"`
	Hash string `json:"hash"`

	chunk []byte // header and data
}

type connection struct {
	conn *websocket.Conn
	free chan []byte // buffers that can be used again
	left atomic.Bool // the page ended the connection on purpose
}

// Serve takes one file over the connection and closes it.
func Serve(ctx context.Context, conn *websocket.Conn, open Open) {
	defer conn.Close()
	c := &connection{conn: conn, free: make(chan []byte, readAhead+2)}
	conn.SetCloseHandler(func(code int, _ string) error {
		switch code {
		case websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived:
			c.left.Store(true)
		}
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
		return nil
	})
	err := c.serve(ctx, open)
	code := ""
	switch {
	case err == nil || errors.Is(err, errGone):
		return
	case ctx.Err() != nil: // the login has ended or the host stops
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(closeLoggedOut, "logged out"), time.Now().Add(time.Second))
		return
	case errors.Is(err, ErrMoved):
		code = "moved"
	case errors.Is(err, ErrDeleted):
		code = "gone"
	case errors.Is(err, ErrAway):
		code = "away"
	case errors.Is(err, ErrAgain):
		code = "again"
	}
	_ = c.send(map[string]any{"type": "error", "message": err.Error(), "code": code})
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
}

func (c *connection) send(v any) error {
	_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if c.conn.WriteJSON(v) != nil {
		return errGone
	}
	return nil
}

func (c *connection) sendState(s State) error {
	return c.send(struct {
		Type  string `json:"type"`
		Chunk int    `json:"chunk"`
		State
	}{"state", ChunkSize, s})
}

func (c *connection) sendDone(r Result) error {
	return c.send(struct {
		Type string `json:"type"`
		Result
	}{"done", r})
}

func (c *connection) serve(ctx context.Context, open Open) (err error) {
	c.conn.SetReadLimit(headerSize + ChunkSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(startTimeout))
	first, err := c.read()
	if err != nil || first.Type != "start" {
		return errGone
	}
	t, ctx, release, err := open(ctx, first.Start)
	if err != nil {
		return err
	}
	defer func() {
		release(errors.Is(err, ErrAgain) || errors.Is(err, errGone) && !c.left.Load())
	}()
	state := t.State()
	if state.Done != nil {
		return c.sendDone(*state.Done)
	}
	if err := c.sendState(state); err != nil {
		return err
	}

	messages, over := make(chan message, readAhead), make(chan struct{})
	defer close(over)
	go c.readAll(messages, over)
	go c.pingAll(over)

	next, pending := state.Have, 0 // the next chunk, and bytes that are not flushed
	flush := func() error {
		if pending == 0 {
			return nil
		}
		pending = 0
		if err := t.Flush(c.report("writing")); err != nil {
			return err
		}
		return c.send(map[string]any{"type": "written", "have": next})
	}
	defer flush() // whatever ends this, keep what has arrived

	timer := time.NewTimer(flushAfter)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-timer.C:
			if err := flush(); err != nil {
				return err
			}
		case m, ok := <-messages:
			switch {
			case !ok:
				return errGone
			case m.chunk != nil:
				if err := takeChunk(t, next, m.chunk); err != nil {
					return err
				}
				if pending == 0 {
					timer.Reset(flushAfter)
				}
				next++
				pending += len(m.chunk) - headerSize
				select {
				case c.free <- m.chunk[:cap(m.chunk)]:
				default:
				}
				if pending >= flushBytes {
					if err := flush(); err != nil {
						return err
					}
				}
			case m.Type == "begin":
				if m.From < 0 || m.From > next {
					return fmt.Errorf("%w: there are only %d chunks", ErrAgain, next)
				}
				if err := t.Begin(m.From); err != nil {
					return err
				}
				next = m.From
			case m.Type == "finish":
				if err := flush(); err != nil {
					return err
				}
				result, err := t.Finish(ctx, m.Hash, c.report("checking"))
				if errors.Is(err, ErrDamaged) {
					state = t.State()
					next = state.Have
					if err := c.sendState(state); err != nil {
						return err
					}
					continue
				}
				if err != nil {
					return err
				}
				return c.sendDone(result)
			}
		}
	}
}

// takeChunk checks a message with a chunk and hands it on.
func takeChunk(t Target, want int, raw []byte) error {
	n, data := int(binary.BigEndian.Uint32(raw)), raw[headerSize:]
	if n != want {
		return fmt.Errorf("%w: chunk %d came instead of %d", ErrAgain, n, want)
	}
	hash := [sha256.Size]byte(raw[4:headerSize])
	if sha256.Sum256(data) != hash {
		return fmt.Errorf("%w: chunk %d was damaged on the way", ErrAgain, n)
	}
	return t.Write(n, data, hash)
}

// report returns a function that sends the progress, but not too often.
func (c *connection) report(kind string) func(int64) {
	var last time.Time
	return func(done int64) {
		if time.Since(last) < checkInterval {
			return
		}
		last = time.Now()
		_ = c.send(map[string]any{"type": kind, "done": done})
	}
}

// pingAll keeps the connection open while the disk is busy. Proxies end one
// that is quiet for too long.
func (c *connection) pingAll(over <-chan struct{}) {
	tick := time.NewTicker(pingInterval)
	defer tick.Stop()
	for {
		select {
		case <-over:
			return
		case <-tick.C:
			if c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)) != nil {
				return
			}
		}
	}
}

func (c *connection) readAll(messages chan<- message, over <-chan struct{}) {
	defer close(messages)
	extend := func() { _ = c.conn.SetReadDeadline(time.Now().Add(readTimeout)) }
	c.conn.SetPongHandler(func(string) error { extend(); return nil })
	for {
		extend() // it may have waited for the disk
		m, err := c.read()
		if err != nil {
			return
		}
		select {
		case messages <- m:
		case <-over:
			return
		}
	}
}

func (c *connection) read() (m message, err error) {
	kind, r, err := c.conn.NextReader()
	if err != nil {
		return m, err
	}
	if kind == websocket.TextMessage {
		err = json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&m)
		return m, err
	}
	var buffer []byte
	select {
	case buffer = <-c.free:
	default:
		buffer = make([]byte, headerSize+ChunkSize)
	}
	n, err := io.ReadFull(r, buffer)
	if err != nil && err != io.ErrUnexpectedEOF {
		return m, err
	}
	if n <= headerSize {
		return m, errors.New("a chunk without data")
	}
	m.chunk = buffer[:n]
	return m, nil
}

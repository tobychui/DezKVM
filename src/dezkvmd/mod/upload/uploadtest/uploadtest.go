package uploadtest

/*
	uploadtest - does what www/js/uploads.js does, for tests
*/

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

// ID is that of an upload whose start message names none.
const ID = "0123456789-abcdef"

// Serve takes uploads on a server of its own.
func Serve(t *testing.T, open upload.Open) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if conn, err := new(websocket.Upgrader).Upgrade(w, r, nil); err == nil {
			upload.Serve(context.Background(), conn, open)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Answer is any message of the host.
type Answer struct {
	Type    string
	ID      string
	Have    int
	Chunk   int
	Hashes  []byte
	Done    int64
	Name    string
	SHA256  string
	Message string
	Code    string
}

// Page has one connection.
type Page struct {
	t    *testing.T
	Conn *websocket.Conn
	Data []byte
}

// Open connects and sends the start message. start adds to it.
func Open(t *testing.T, srv *httptest.Server, data []byte, start map[string]any) *Page {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	p := &Page{t, conn, data}
	first := map[string]any{"type": "start", "id": ID, "name": "debian.iso", "size": len(data)}
	for k, v := range start {
		first[k] = v
	}
	p.Send(first)
	return p
}

func (p *Page) Send(v any) { _ = p.Conn.WriteJSON(v) }

// Want skips progress until a message of this type comes.
func (p *Page) Want(kind string) (a Answer) {
	p.t.Helper()
	for {
		a = Answer{}
		_ = p.Conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		if err := p.Conn.ReadJSON(&a); err != nil {
			p.t.Fatal(err)
		}
		if a.Type == kind {
			return a
		}
		if a.Type != "writing" && a.Type != "written" && a.Type != "checking" {
			p.t.Fatalf("got %+v, want %s", a, kind)
		}
	}
}

// Chunk returns the data of a chunk.
func (p *Page) Chunk(n int) []byte {
	return p.Data[n*upload.ChunkSize : n*upload.ChunkSize+upload.ChunkLen(int64(len(p.Data)), n)]
}

// SendChunks sends those from one number up to another.
func (p *Page) SendChunks(from, to int) {
	for n := from; n < to; n++ {
		sum := sha256.Sum256(p.Chunk(n))
		raw := append(binary.BigEndian.AppendUint32(nil, uint32(n)), sum[:]...)
		_ = p.Conn.WriteMessage(websocket.BinaryMessage, append(raw, p.Chunk(n)...))
	}
}

// WaitWritten waits until n chunks are on the disk.
func (p *Page) WaitWritten(n int) {
	p.t.Helper()
	for p.Want("written").Have < n {
	}
}

// Hashes returns those of the first n chunks.
func (p *Page) Hashes(n int) (all []byte) {
	for i := range n {
		sum := sha256.Sum256(p.Chunk(i))
		all = append(all, sum[:]...)
	}
	return all
}

// Chunks returns how many the file has.
func (p *Page) Chunks() int { return upload.Chunks(int64(len(p.Data))) }

// Finish asks for the check at the end.
func (p *Page) Finish() { p.Send(map[string]any{"type": "finish", "hash": Sum(p.Hashes(p.Chunks()))}) }

// File makes up a file of this size.
func File(size int) []byte {
	data := make([]byte, size)
	rand.New(rand.NewSource(int64(size))).Read(data)
	return data
}

// Sum returns the SHA-256 as text.
func Sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

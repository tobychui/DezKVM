package automation

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
	"imuslab.com/dezkvm/dezkvmd/mod/operate/operatetest"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

func init() {
	lightTime, retryAfter = 400*time.Millisecond, []time.Duration{50 * time.Millisecond, 50 * time.Millisecond}
}

type bench struct {
	*operatetest.Bench
	server *Server
	url    string
	key    string // that is used
}

func newBench(t *testing.T) *bench {
	t.Parallel()
	b := &bench{Bench: operatetest.New(t)}
	var err error
	b.server, err = New(Options{Operator: b.Operator, Hub: b.Hub, DB: b.DB, HostName: func() string { return "test host" }, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(b.server)
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		b.server.Close()
	})
	b.url = srv.URL
	b.key = b.newKey("everything", operatetest.AllPorts)
	return b
}

func (b *bench) newKey(name string, ports map[string][]auth.Permission) string {
	b.Helper()
	secret, _ := b.Token(auth.Token{Kind: auth.ScriptToken, Name: name, Ports: ports})
	return secret
}

// reply is what came back.
type reply struct {
	*http.Response
	body []byte
	json map[string]any
}

// ask sends a request. body can be bytes, a string, a reader, or a value that
// becomes JSON.
func (b *bench) ask(method, path string, body any) reply {
	b.Helper()
	var r io.Reader
	switch v := body.(type) {
	case nil:
	case []byte:
		r = bytes.NewReader(v)
	case string:
		r = strings.NewReader(v)
	case io.Reader:
		r = v
	default:
		raw, _ := json.Marshal(v)
		r = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(b.Context(), method, b.url+Prefix+path, r)
	if err != nil {
		b.Fatal(err)
	}
	if b.key != "" {
		request.Header.Set("Authorization", "Bearer "+b.key)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		b.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	a := reply{Response: response}
	a.body, _ = io.ReadAll(response.Body)
	_ = json.Unmarshal(a.body, &a.json)
	return a
}

// want checks the status and that parts are in the answer.
func (b *bench) want(a reply, status int, parts ...string) reply {
	b.Helper()
	if a.StatusCode != status {
		b.Fatalf("got %d instead of %d: %.300s", a.StatusCode, status, a.body)
	}
	b.Contains(string(a.body), parts...)
	return a
}

type m map[string]any

func TestKeys(t *testing.T) {
	b := newBench(t)
	b.want(b.ask("GET", "/key", nil), 200, `"name":"everything"`, `"user":"anna"`, `"host":"test host"`)
	good := b.key
	b.key = ""
	if a := b.want(b.ask("GET", "/ports", nil), 401, `"code":"unauthorized"`, "Bearer <key>"); a.Header.Get("WWW-Authenticate") == "" {
		t.Error("the answer does not say what is missing")
	}
	b.want(b.ask("GET", "/openapi.json", nil), 200)
	b.want(b.ask("GET", "/dezkvm.py", nil), 200, "class DezKVM")
	b.key, _ = b.Token(auth.Token{Name: "agent", Ports: operatetest.AllPorts})
	b.want(b.ask("GET", "/ports", nil), 403, "AI agent")
	b.key = good
	b.want(b.ask("GET", "/nothing", nil), 404, `"code":"not_found"`, "openapi.json")
	b.want(b.ask("DELETE", "/ports", nil), 405, "GET")
	b.want(b.ask("GET", "/ports?color=red", nil), 400, "color")

	b.key = b.newKey("eyes", map[string][]auth.Permission{"p1": {auth.See}})
	if a := b.want(b.ask("GET", "/ports", nil), 200, "KVM Port 1", `"may":["see"]`, `"power_light":"on"`); strings.Contains(string(a.body), "KVM Port 2") {
		t.Error("the key sees another port")
	}
	b.want(b.ask("GET", "/ports/kvm%20port%201", nil), 200, `"id":"p1"`)
	b.want(b.ask("GET", "/ports/p2", nil), 404, "no port")
	b.want(b.ask("POST", "/ports/p1/type", m{"text": "a"}), 403, `"code":"forbidden"`, "input")
	b.want(b.ask("POST", "/ports/p1/power", m{"action": "press"}), 403)
	b.want(b.ask("GET", "/ports/p1/files", nil), 403)
	b.want(b.ask("PUT", "/images/a.iso", "x"), 403)
	b.want(b.ask("DELETE", "/images/a.iso", nil), 403)
	b.want(b.ask("POST", "/uploads", m{"image": "a.iso", "size_bytes": 1}), 403)
	b.want(b.ask("POST", "/uploads", m{"port": "p1", "path": "a", "size_bytes": 1}), 403)
	b.want(b.ask("GET", "/uploads/p1.abc", nil), 403)
	b.want(b.ask("POST", "/copies", m{"from": "p1", "to": "p2", "paths": []string{"/a"}}), 403)
	b.Contains(b.Actions(), `anna/eyes p1: Type a text [this API key does not have the permission "input" on KVM Port 1]`)
}

func TestInput(t *testing.T) {
	b := newBench(t)
	u := b.Units[0]
	b.want(b.ask("POST", "/ports/p1/type", m{"text": "hi\n"}), 200, `"done":"Typed 3 characters"`)
	b.want(b.ask("POST", "/ports/p1/keys", m{"keys": "Ctrl+Alt+Delete"}), 200)
	b.want(b.ask("POST", "/ports/p1/mouse", m{"action": "click", "x": 1919, "y": 1079}), 200, "1919")
	b.want(b.ask("POST", "/ports/p1/mouse", m{"action": "click", "x": 1920, "y": 0}), 400, `"code":"bad_request"`)
	b.want(b.ask("POST", "/ports/p1/mouse", m{"action": "jump"}), 400, "double_click")
	b.want(b.ask("POST", "/ports/p1/mouse", m{"action": "click", "x": 1, "z": 1}), 400, "z")
	b.want(b.ask("POST", "/ports/p1/type", `{"text": "a"} {}`), 400)
	b.want(b.ask("POST", "/ports/p1/type", m{"text": strings.Repeat("a", maxText+1)}), 400, "3000")

	b.want(b.ask("POST", "/ports/p1/power", m{"action": "hold"}), 200, "Held")
	if len(b.Pressed) != 1 || b.Pressed[0] != "p1 power_hold" {
		t.Error("pressed:", b.Pressed)
	}

	// A person comes first
	page := u.Place.Enter("page", control.Person{ID: "x", Name: "ben"})
	if _, err := page.Take(); err != nil {
		t.Fatal(err)
	}
	a := b.want(b.ask("POST", "/ports/p1/type", m{"text": "a"}), 409, `"code":"paused"`, "ben took over")
	if strings.Contains(string(a.body), "your user") {
		t.Errorf("this is for agents: %s", a.body)
	}
	b.want(b.ask("GET", "/ports/p1", nil), 200, `"paused_by":"ben"`)
	u.Place.PauseAgents(false, "ben")
	page.Leave(true)

	// Another program at the same time
	_, done, err := u.Place.Turn(control.Agent{ID: "other", Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	a = b.want(b.ask("POST", "/ports/p1/type", m{"text": "a"}), 409, `"code":"busy"`)
	if a.Header.Get("Retry-After") == "" {
		t.Error("the answer does not say when to try again")
	}
	done()
	b.Contains(b.Actions(), "anna/everything p1: Typed 3 characters []", "anna/everything p1: Held the power button for 6 seconds []")
}

// TestNotConnected checks what scripts get for parts that are switched off in
// the settings of the port.
func TestNotConnected(t *testing.T) {
	b := newBench(t)
	b.AddImage("debian.iso")
	b.want(b.ask("GET", "/ports/p1", nil), 200, `"name":"KVM Port 1"`)
	if a := b.ask("GET", "/ports/p1", nil); strings.Contains(string(a.body), "not_connected") {
		t.Errorf("everything is connected: %s", a.body)
	}
	off := func(parts ...string) { b.SetPort(0, func(p *operate.Port) { p.NotConnected = parts }) }
	refused := func(method, path string, body any, what string) {
		t.Helper()
		a := b.want(b.ask(method, path, body), 409, `"code":"not_connected"`, "KVM Port 1: "+what)
		if a.Header.Get("Retry-After") != "" {
			t.Error("trying again does not help")
		}
	}

	off(settings.Power)
	b.want(b.ask("GET", "/ports/p1", nil), 200, `"not_connected":["power"]`)
	refused("POST", "/ports/p1/power", m{"action": "press"}, "power buttons")
	b.want(b.ask("POST", "/ports/p1/type", m{"text": "a"}), 200)
	b.want(b.ask("GET", "/ports/p1/files", nil), 200)
	b.want(b.ask("POST", "/ports/p2/power", m{"action": "press"}), 200)

	off(settings.Keyboard, settings.Drive)
	refused("POST", "/ports/p1/type", m{"text": "a"}, "keyboard and mouse")
	refused("POST", "/ports/p1/keys", m{"keys": "Enter"}, "keyboard and mouse")
	refused("POST", "/ports/p1/mouse", m{"action": "move", "x": 1, "y": 1}, "keyboard and mouse")
	refused("GET", "/ports/p1/files", nil, "USB drive")
	refused("POST", "/ports/p1/drive", m{"to": "kvm"}, "USB drive")
	refused("PUT", "/ports/p1/files/content?path=/x", "x", "USB drive")
	refused("POST", "/uploads", m{"port": "p1", "path": "/x", "size_bytes": 5}, "USB drive")
	refused("POST", "/copies", m{"from": "p2", "to": "p1", "paths": []string{"/a"}}, "USB drive")
	refused("POST", "/ports/p1/image", m{"image": "debian.iso"}, "USB drive")
	b.want(b.ask("GET", "/ports/p1/screen", nil), 200)

	off(settings.Video)
	refused("GET", "/ports/p1/screen", nil, "screen")
	refused("GET", "/ports/p1/screen/wait?seconds=1", nil, "screen")
	if len(b.Pressed) != 1 || b.Pressed[0] != "p2 power_click" || len(b.Written) != 0 {
		t.Errorf("pressed %q, written %q", b.Pressed, b.Written)
	}
	b.Contains(b.Actions(), "anna/everything p1: Used the power buttons [not connected on KVM Port 1: power buttons]")
}

func (b *bench) painted(raw []byte) image.Image {
	b.Helper()
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		b.Fatal(err)
	}
	return img
}

func TestScreen(t *testing.T) {
	b := newBench(t)
	u := b.Units[0]
	button := image.Rect(700, 500, 820, 540)
	paint := func(at image.Rectangle, c color.Color) {
		u.Paint(at, c)
		u.Paint(at.Inset(8), color.White)
		u.Paint(at.Inset(14), c)
	}
	paint(button, color.RGBA{200, 40, 40, 255})
	u.Shown(t)
	a := b.want(b.ask("GET", "/ports/p1/screen", nil), 200)
	if size := b.painted(a.body).Bounds().Size(); size != image.Pt(1920, 1080) || a.Header.Get("Content-Type") != "image/jpeg" {
		t.Errorf("%v %s", size, a.Header.Get("Content-Type"))
	}
	a = b.want(b.ask("GET", "/ports/p1/screen?format=png&x=700&y=500&width=120&height=40", nil), 200)
	picture, err := png.Decode(bytes.NewReader(a.body))
	if err != nil || picture.Bounds().Size() != button.Size() {
		t.Fatal(err, picture)
	}
	b.want(b.ask("GET", "/ports/p1/screen?x=1900&y=500&width=120&height=40", nil), 400, "1920 x 1080")
	b.want(b.ask("GET", "/ports/p1/screen?x=1900", nil), 400, "width")
	b.want(b.ask("GET", "/ports/p1/screen?format=bmp", nil), 400, "png")

	found := b.want(b.ask("POST", "/ports/p1/screen/find", a.body), 200, `"found":true`, `"center":{"x":760,"y":520}`)
	t.Logf("%s", found.body)
	b.want(b.ask("POST", "/ports/p1/screen/find?x=0&y=0&width=600&height=600", a.body), 200, `"found":false`)
	b.want(b.ask("POST", "/ports/p1/screen/find", "no picture"), 400)
	b.want(b.ask("POST", "/ports/p1/screen/find?match=2", a.body), 400, "0.5 to 1")
	b.want(b.ask("POST", "/ports/p1/screen/find?seconds=100", a.body), 400, "seconds")

	// Wait until it is gone, and until it is back at another place
	background := color.RGBA{20, 60, 120, 255}
	time.AfterFunc(300*time.Millisecond, func() { u.Paint(button, background) })
	b.want(b.ask("POST", "/ports/p1/screen/find?gone=true&seconds=10", a.body), 200, `"found":false`)
	time.AfterFunc(300*time.Millisecond, func() { paint(button.Add(image.Pt(33, -101)), color.RGBA{200, 40, 40, 255}) })
	b.want(b.ask("POST", "/ports/p1/screen/find?seconds=10", a.body), 200, `"center":{"x":793,"y":419}`)

	b.want(b.ask("GET", "/ports/p1/screen", nil), 200)
	b.want(b.ask("GET", "/ports/p1/screen/wait?seconds=0.5", nil), 200, `"change":false`)
	time.AfterFunc(300*time.Millisecond, func() { u.Paint(image.Rect(0, 0, 400, 400), color.White) })
	b.want(b.ask("GET", "/ports/p1/screen/wait?seconds=10", nil), 200, `"change":true`)
	b.want(b.ask("GET", "/ports/p1/screen/wait?until=still&seconds=10", nil), 200, `"still":true`)
}

func random(n int) []byte {
	raw := make([]byte, n)
	source := rand.NewChaCha8([32]byte{1})
	_, _ = source.Read(raw)
	return raw
}

func sumOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestFiles(t *testing.T) {
	b := newBench(t)
	folder := b.Units[0].Folder
	file := random(3<<20 + 77)
	b.want(b.ask("PUT", "/ports/p1/files/content?path=/a/b/data.bin", file), 201, `"done":true`, sumOf(file), `"name":"data.bin"`)
	if got, _ := os.ReadFile(filepath.Join(folder, "a", "b", "data.bin")); !bytes.Equal(got, file) {
		t.Fatal("another file arrived")
	}
	b.want(b.ask("PUT", "/ports/p1/files/content?path=/a/b/data.bin", file), 409, `"code":"exists"`)
	b.want(b.ask("PUT", "/ports/p1/files/content?path=/a/b/data.bin&replace=true", "short"), 201)
	b.want(b.ask("PUT", "/ports/p1/files/content?path=/a/empty", ""), 201, `"size_bytes":0`)
	b.want(b.ask("PUT", "/ports/p1/files/content", "x"), 400)
	b.want(b.ask("PUT", "/ports/p1/files/content?path=/x", io.MultiReader(strings.NewReader("no length"))), 400, "Content-Length")
	b.want(b.ask("GET", "/ports/p1/files/content?path=/a/b/data.bin", nil), 200, "short")
	b.want(b.ask("GET", "/ports/p1/files/content?path=/a", nil), 400, "not a file")
	b.want(b.ask("GET", "/ports/p1/files/content?path=/none", nil), 404, "/none")
	b.want(b.ask("GET", "/ports/p1/files/content?path=../../x", nil), 404)

	b.want(b.ask("POST", "/ports/p1/files/folder", m{"path": "/new/one"}), 200)
	b.want(b.ask("POST", "/ports/p1/files/move", m{"from": "/a/b/data.bin", "to": "/new/moved.txt"}), 200)
	b.want(b.ask("POST", "/ports/p1/files/move", m{"from": "/new/moved.txt", "to": "/a/empty"}), 409, `"code":"exists"`)
	b.want(b.ask("GET", "/ports/p1/files?path=/new", nil), 200, `"path":"/new"`, `"name":"moved.txt"`, `"name":"one"`, `"more":false`)
	b.want(b.ask("GET", "/ports/p1/files", nil), 200, `"name":"a"`)
	b.want(b.ask("DELETE", "/ports/p1/files?path=/", nil), 400)
	b.want(b.ask("DELETE", "/ports/p1/files?path=/new", nil), 200)
	if _, err := os.Stat(filepath.Join(folder, "new")); err == nil {
		t.Error("the folder is still there")
	}

	b.want(b.ask("POST", "/ports/p1/drive", m{"to": "computer"}), 200)
	b.want(b.ask("GET", "/ports/p1/files", nil), 409, `"code":"drive_not_here"`)
	b.want(b.ask("PUT", "/ports/p1/files/content?path=/x", "x"), 409, `"code":"drive_not_here"`)
	b.want(b.ask("POST", "/ports/p1/drive", m{"to": "kvm"}), 200)
	t.Log(b.Actions())
}

func TestUploadInParts(t *testing.T) {
	b := newBench(t)
	file := random(5<<20 + 123)
	id := b.want(b.ask("POST", "/uploads", m{"port": "KVM Port 1", "path": "/big.bin", "size_bytes": len(file)}), 201, `"received_bytes":0`, `"id":"p1.`).json["id"].(string)
	at := "/uploads/" + id
	b.want(b.ask("PUT", at+"?from=0", file[:2<<20]), 200, `"received_bytes":2097152`)
	b.want(b.ask("PUT", at+"?from=3145728", file[3<<20:]), 409, `"code":"wrong_part"`, `"received_bytes":2097152`)
	b.want(b.ask("PUT", at, file[2<<20:]), 400, "from")
	// What does not fill a piece comes again
	b.want(b.ask("PUT", at+"?from=2097152", file[2<<20:3<<20+500]), 200, `"received_bytes":3145728`)
	b.want(b.ask("POST", at+"/finish", nil), 400, "not complete")
	b.want(b.ask("GET", at, nil), 200, `"received_bytes":3145728`, `"done":false`, `"until"`)
	// Parts may come again
	b.want(b.ask("PUT", at+"?from=1048576", file[1<<20:]), 200, fmt.Sprintf(`"received_bytes":%d`, len(file)))
	b.want(b.ask("POST", at+"/finish", nil), 200, `"done":true`, sumOf(file))
	b.want(b.ask("POST", at+"/finish", nil), 200, `"done":true`, sumOf(file))
	b.want(b.ask("GET", at, nil), 200, `"done":true`)
	if got, _ := os.ReadFile(filepath.Join(b.Units[0].Folder, "big.bin")); !bytes.Equal(got, file) {
		t.Fatal("another file arrived")
	}
	if n := strings.Count(b.Actions(), "Uploaded big.bin"); n != 1 {
		t.Errorf("%d lines in the log:\n%s", n, b.Actions())
	}

	// More than announced
	id = b.want(b.ask("POST", "/uploads", m{"port": "p1", "path": "/small", "size_bytes": 3}), 201).json["id"].(string)
	b.want(b.ask("PUT", "/uploads/"+id+"?from=0", "12345"), 400, "announced")
	b.want(b.ask("DELETE", "/uploads/"+id, nil), 200)
	b.want(b.ask("GET", "/uploads/"+id, nil), 404)
	b.want(b.ask("GET", "/uploads/p1", nil), 404)
	b.want(b.ask("POST", "/uploads", m{"port": "p1", "path": "/x"}), 400, "size_bytes")
	b.want(b.ask("POST", "/uploads", m{"port": "p1", "path": "/x", "size_bytes": -1}), 400)

	// A connection that is lost
	id = b.want(b.ask("POST", "/uploads", m{"port": "p1", "path": "/lost", "size_bytes": len(file)}), 201).json["id"].(string)
	connection, stop := context.WithCancel(t.Context())
	r, _ := http.NewRequestWithContext(connection, "PUT", b.url+Prefix+"/uploads/"+id+"?from=0", io.MultiReader(bytes.NewReader(file[:2<<20+99]), waiting{connection}))
	r.ContentLength = int64(len(file))
	r.Header.Set("Authorization", "Bearer "+b.key)
	time.AfterFunc(500*time.Millisecond, stop)
	if _, err := http.DefaultClient.Do(r); err == nil {
		t.Fatal("the connection was not lost")
	}
	deadline := time.Now().Add(5 * time.Second)
	for b.ask("GET", "/uploads/"+id, nil).json["received_bytes"] != float64(2<<20) {
		if time.Now().After(deadline) {
			t.Fatalf("%s", b.ask("GET", "/uploads/"+id, nil).body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	b.want(b.ask("PUT", "/uploads/"+id+"?from=2097152", file[2<<20:]), 200)
	b.want(b.ask("POST", "/uploads/"+id+"/finish", nil), 200, sumOf(file))
}

// waiting is the rest of a file that never comes.
type waiting struct{ ctx context.Context }

func (w waiting) Read([]byte) (int, error) { <-w.ctx.Done(); return 0, w.ctx.Err() }

func TestImagesAndJobs(t *testing.T) {
	b := newBench(t)
	image := random(1<<20 + 5)
	b.want(b.ask("GET", "/images", nil), 200, `"images":[]`)
	b.want(b.ask("PUT", "/images/tiny.img", image), 201, sumOf(image), `"name":"tiny.img"`)
	b.want(b.ask("PUT", "/images/tiny.img", image), 409, `"code":"exists"`)
	b.want(b.ask("PUT", "/images/tiny.img?replace=true", image), 201)
	b.want(b.ask("PUT", "/images/tiny.txt", image), 400)
	b.want(b.ask("PUT", "/images/..%2Fx.img", image), 400)
	id := b.want(b.ask("POST", "/uploads", m{"image": "other.iso", "size_bytes": len(image)}), 201, `"id":"images.`).json["id"].(string)
	b.want(b.ask("PUT", "/uploads/"+id+"?from=0", image), 200)
	b.want(b.ask("POST", "/uploads/"+id+"/finish", nil), 200)
	b.want(b.ask("GET", "/images", nil), 200, `"name":"other.iso"`, `"size_bytes":1048581`)
	b.want(b.ask("POST", "/ports/p1/image", m{"image": "none.iso"}), 404)
	b.want(b.ask("POST", "/ports/p1/image", m{"image": "other.iso"}), 202, `"kind":"image"`, `"port_ids":["p1"]`)
	b.want(b.ask("DELETE", "/images/other.iso", nil), 200)
	b.want(b.ask("DELETE", "/images/other.iso", nil), 404)

	b.want(b.ask("POST", "/copies", m{"from": "p1", "to": "KVM Port 2", "paths": []string{"/a"}, "existing": "replace"}), 202, `"ports":["KVM Port 1","KVM Port 2"]`)
	if c := b.Copies[0]; c.From != "p1" || c.To != "p2" || c.Existing != "replace" || c.HandOver {
		t.Errorf("%+v", c)
	}
	b.want(b.ask("POST", "/copies", m{"from": "p1", "paths": []string{"/a"}}), 400)

	b.want(b.ask("GET", "/jobs", nil), 200, `"id":"j1"`, `"id":"j3"`)
	b.want(b.ask("GET", "/jobs/none", nil), 404)
	time.AfterFunc(300*time.Millisecond, func() { b.SetJobs(jobs.View{ID: "j1", Ports: []string{"p1"}, State: jobs.Done}) })
	b.want(b.ask("GET", "/jobs/j1?seconds=10", nil), 200, `"state":"done"`)
	b.want(b.ask("DELETE", "/jobs/j1", nil), 400, "over")
	b.SetJobs(jobs.View{ID: "j1", Kind: jobs.Copy, Title: "x", Ports: []string{"p1", "p2"}, State: jobs.Running})
	b.want(b.ask("DELETE", "/jobs/j1", nil), 200)
	b.key = b.newKey("one port", map[string][]auth.Permission{"p1": operatetest.Everything})
	b.want(b.ask("GET", "/jobs/j1", nil), 404)
	b.want(b.ask("DELETE", "/jobs/j1", nil), 404)
	if len(b.Cancelled) != 1 {
		t.Error(b.Cancelled)
	}
}

// TestRemovedKey takes the key away while the script works with it.
func TestRemovedKey(t *testing.T) {
	b := newBench(t)
	secret, token := b.Token(auth.Token{Kind: auth.ScriptToken, Name: "short", Ports: operatetest.AllPorts})
	b.key = secret
	over := make(chan reply, 1)
	go func() { over <- b.ask("GET", "/ports/p1/screen/wait?seconds=30", nil) }()
	stream := b.stream("")
	stream.next("hello")
	time.Sleep(200 * time.Millisecond)
	if _, err := b.Users.DeleteToken(b.Admin(), token.ID); err != nil {
		t.Fatal(err)
	}
	b.Operator.Stop(token.ID, operate.ErrRemoved)
	select {
	case a := <-over:
		b.want(a, 401, "removed")
	case <-time.After(5 * time.Second):
		t.Fatal("the script goes on without its key")
	}
	if _, more := <-stream.events; more {
		t.Error("the events go on without the key")
	}
	b.want(b.ask("GET", "/ports", nil), 401)
}

/* ---- Events and webhooks ---- */

type stream struct {
	*bench
	events chan m
}

func (b *bench) stream(query string) *stream {
	b.Helper()
	r, _ := http.NewRequestWithContext(b.Context(), "GET", b.url+Prefix+"/events"+query, nil)
	r.Header.Set("Authorization", "Bearer "+b.key)
	response, err := http.DefaultClient.Do(r)
	if err != nil || response.StatusCode != 200 {
		b.Fatal(err, response)
	}
	s := &stream{b, make(chan m, 100)}
	go func() {
		defer close(s.events)
		defer response.Body.Close()
		for lines := bufio.NewScanner(response.Body); lines.Scan(); {
			if raw, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				var e m
				_ = json.Unmarshal([]byte(raw), &e)
				s.events <- e
			}
		}
	}()
	return s
}

func (s *stream) next(kind string) m {
	s.Helper()
	select {
	case e := <-s.events:
		if e["type"] != kind {
			s.Fatalf("got %v instead of %s", e, kind)
		}
		return e
	case <-time.After(5 * time.Second):
		s.Fatalf("no event %s", kind)
	}
	return nil
}

func (s *stream) quiet(d time.Duration) {
	s.Helper()
	select {
	case e := <-s.events:
		s.Fatalf("unexpected: %v", e)
	case <-time.After(d):
	}
}

func TestEvents(t *testing.T) {
	b := newBench(t)
	s := b.stream("")
	hello := s.next("hello")
	if len(hello["ports"].([]any)) != 3 || len(hello["jobs"].([]any)) != 2 {
		t.Error(hello)
	}
	light := func(n int, to string) { b.SetPort(n, func(p *operate.Port) { p.PowerLight = to }) }

	light(0, "off")
	off := s.next("power_off")
	if p := off["port"].(map[string]any); p["id"] != "p1" || p["power_light"] != "off" {
		t.Error(off)
	}
	s.next("port")
	// A computer that sleeps blinks
	for range 8 {
		light(0, "on")
		time.Sleep(150 * time.Millisecond)
		light(0, "off")
		time.Sleep(150 * time.Millisecond)
	}
	s.quiet(600 * time.Millisecond)
	light(0, "on")
	s.next("power_on")
	s.next("port")
	// Without the port unit nobody knows
	b.SetPort(0, func(p *operate.Port) { p.State, p.PowerLight = "disconnected", "unknown" })
	if e := s.next("port"); e["port"].(map[string]any)["power_light"] != "unknown" {
		t.Error(e)
	}
	b.SetPort(0, func(p *operate.Port) { p.State, p.PowerLight = "ready", "on" })
	s.next("port") // the state of the port unit
	s.next("port") // and the light, which was on before
	s.quiet(600 * time.Millisecond)

	eyes := *b
	eyes.key = b.newKey("eyes", map[string][]auth.Permission{"p2": {auth.See}})
	other := eyes.stream("?types=job_ended,power_off")
	other.next("hello")
	job := jobs.View{ID: "j9", Kind: jobs.Copy, Title: "x", Ports: []string{"p1", "p2"}, State: jobs.Waiting}
	b.SendJob(job)
	now := time.Now()
	job.State, job.Started = jobs.Running, &now
	b.SendJob(job)
	b.SendJob(job)
	job.State = jobs.Done
	b.SendJob(job)
	b.SendJob(job)
	s.next("job_started")
	if e := s.next("job_ended"); e["job"].(map[string]any)["state"] != "done" {
		t.Error(e)
	}
	job.ID, job.Ports = "j10", []string{"p2"} // over before anybody saw it
	b.SendJob(job)
	s.next("job_started")
	s.next("job_ended")
	if e := other.next("job_ended"); e["job"].(map[string]any)["id"] != "j10" {
		t.Error("the key sees a job on another port:", e)
	}
	s.quiet(200 * time.Millisecond)
	b.want(b.ask("GET", "/events?types=sunrise", nil), 400, "power_on")
	b.want(b.ask("GET", "/events?port=p9", nil), 404)
}

func TestWebhooks(t *testing.T) {
	b := newBench(t)
	type got struct {
		kind, signature string
		body            []byte
	}
	calls := make(chan got, 20)
	status := make(chan int, 20) // answers other than 200
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls <- got{r.Header.Get("X-DezKVM-Event"), r.Header.Get("X-DezKVM-Signature"), body}
		select {
		case code := <-status:
			w.Header().Set("Location", "/other")
			w.WriteHeader(code)
		default:
		}
	}))
	defer target.Close()
	hooks := b.server.Webhooks
	for _, wrong := range []Webhook{{Name: "x", URL: "ftp://a", Events: []string{PowerOn}}, {Name: "x", URL: target.URL}, {URL: target.URL, Events: []string{PowerOn}}, {Name: "x", URL: target.URL, Events: []string{"sunrise"}}} {
		if _, err := hooks.Add(wrong); err == nil {
			t.Errorf("%+v was taken", wrong)
		}
	}
	h, err := hooks.Add(Webhook{Name: "home", URL: target.URL, Events: []string{PowerOff}, Ports: []string{"p1"}})
	if err != nil {
		t.Fatal(err)
	}
	if v := hooks.List(); len(v) != 1 || v[0].Secret != "" || h.Secret == "" {
		t.Fatalf("%+v", v)
	}
	next := func() got {
		t.Helper()
		select {
		case c := <-calls:
			sign := hmac.New(sha256.New, []byte(h.Secret))
			sign.Write(c.body)
			if c.signature != "sha256="+hex.EncodeToString(sign.Sum(nil)) {
				t.Error("the signature is wrong")
			}
			return c
		case <-time.After(5 * time.Second):
			t.Fatal("nobody called")
		}
		return got{}
	}
	if d, err := hooks.Test(t.Context(), h.ID); err != nil || d.Problem != "" || next().kind != "test" {
		t.Error(d, err)
	}
	status <- 302
	if d, _ := hooks.Test(t.Context(), h.ID); !strings.Contains(d.Problem, "another address") {
		t.Error(d)
	}
	next()

	status <- 500 // it is sent again
	b.SetPort(1, func(p *operate.Port) { p.PowerLight = "off" })
	b.SetPort(0, func(p *operate.Port) { p.PowerLight = "off" })
	first, second := next(), next()
	if first.kind != "power_off" || !bytes.Equal(first.body, second.body) {
		t.Errorf("%s %s", first.body, second.body)
	}
	b.Contains(string(first.body), `"id":"p1"`, `"host":"test host"`, `"type":"power_off"`)

	// It is still there after a restart, and another one does not lead back
	again, err := New(b.server.Options)
	if err != nil {
		t.Fatal(err)
	}
	if v := again.Webhooks.List(); len(v) != 1 || v[0].Name != "home" {
		t.Errorf("%+v", v)
	}
	again.Close()
	target.CloseClientConnections()
	target.Close()
	if d, _ := hooks.Test(t.Context(), h.ID); d.Problem == "" || strings.Contains(d.Problem, "Post") {
		t.Errorf("%+v", d)
	}
	if _, err := hooks.Delete(h.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := hooks.Delete(h.ID); err != ErrNoWebhook {
		t.Error(err)
	}
	if len(hooks.List()) != 0 || hooks.listener != nil {
		t.Error("something is left")
	}
}

/* ---- Python ---- */

// TestPython runs testdata/test_dezkvm.py with the library against a server
// with a certificate of its own.
func TestPython(t *testing.T) {
	python := ""
	for _, name := range []string{"python3", "python"} {
		if out, err := exec.Command(name, "-c", "import sys; print(sys.version_info >= (3, 8))").Output(); err == nil && strings.Contains(string(out), "True") {
			python = name
			break
		}
	}
	if python == "" {
		t.Skip("there is no Python 3.8 or newer")
	}
	b := newBench(t)
	b.SetPort(2, func(p *operate.Port) { p.NotConnected, p.PowerLight = []string{settings.Power}, "unknown" })
	b.Units[0].Paint(image.Rect(700, 500, 820, 540), color.RGBA{200, 40, 40, 255})
	b.Units[0].Paint(image.Rect(710, 510, 740, 530), color.White)
	b.Units[0].Shown(t)
	lost := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// One upload and one download break down on the way
		if r.Method == "PUT" && strings.Contains(r.URL.Path, "/uploads/") && lost == 0 {
			lost++
			r.Body = &breaks{r.Body, 2<<20 + 1000}
		} else if r.Header.Get("X-Break") != "" {
			lost++
		}
		if r.URL.Path == "/test/power-off" {
			b.SetPort(0, func(p *operate.Port) { p.PowerLight = "off" })
			return
		}
		b.server.ServeHTTP(w, r)
	}))
	defer srv.Close()
	pin := PinOf(srv.Certificate())
	c := exec.CommandContext(t.Context(), python, "-I", "-B", filepath.Join("testdata", "test_dezkvm.py"), srv.URL, b.key, pin, t.TempDir())
	out, err := c.CombinedOutput()
	if err != nil || lost == 0 {
		t.Fatalf("%v, lost %d\n%s\n%s", err, lost, out, b.Actions())
	}
}

type breaks struct {
	io.ReadCloser
	left int
}

func (b *breaks) Read(p []byte) (int, error) {
	if b.left <= 0 {
		panic(http.ErrAbortHandler)
	}
	n, err := b.ReadCloser.Read(p[:min(len(p), b.left)])
	b.left -= n
	return n, err
}

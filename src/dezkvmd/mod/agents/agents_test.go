package agents

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
	"imuslab.com/dezkvm/dezkvmd/mod/operate/operatetest"
)

type bench struct {
	*operatetest.Bench
	server *Server
	url    string
}

func newBench(t *testing.T) *bench {
	b := &bench{Bench: operatetest.New(t)}
	b.server = New(b.Operator)
	srv := httptest.NewServer(b.server)
	t.Cleanup(srv.Close)
	b.url = srv.URL
	return b
}

func (b *bench) token(name string, noApproval bool, ports map[string][]auth.Permission) (string, auth.Token) {
	b.Helper()
	return b.Token(auth.Token{Name: name, Ports: ports, NoApproval: noApproval})
}

type bearer string

func (t bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(t))
	return http.DefaultTransport.RoundTrip(r)
}

// client is an agent, made with the client of the SDK.
type client struct {
	b *bench
	*mcp.ClientSession
}

func (b *bench) connect(secret string) client {
	b.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	s, err := c.Connect(b.Context(), &mcp.StreamableClientTransport{Endpoint: b.url, HTTPClient: &http.Client{Transport: bearer(secret)}}, nil)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	return client{b, s}
}

type in map[string]any

// call returns the text and the picture. failed says whether an error is
// expected.
func (c client) call(name string, args in, failed bool) (string, image.Image) {
	c.b.Helper()
	r, err := c.CallTool(c.b.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		c.b.Fatalf("%s %v: %v", name, args, err)
	}
	text, picture := "", image.Image(nil)
	for _, part := range r.Content {
		switch part := part.(type) {
		case *mcp.TextContent:
			text += part.Text
		case *mcp.ImageContent:
			if picture, err = jpeg.Decode(bytes.NewReader(part.Data)); err != nil || part.MIMEType != "image/jpeg" {
				c.b.Fatalf("%s: picture of type %s: %v", name, part.MIMEType, err)
			}
		}
	}
	if r.IsError != failed {
		c.b.Fatalf("%s %v: failed %v, want %v: %s", name, args, r.IsError, failed, text)
	}
	return text, picture
}

var allPorts = operatetest.AllPorts

func TestOnlyWithToken(t *testing.T) {
	b := newBench(t)
	status := func(header string) int {
		r, _ := http.NewRequest("POST", b.url, strings.NewReader("{}"))
		if header != "" {
			r.Header.Set("Authorization", header)
		}
		answer, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		answer.Body.Close()
		return answer.StatusCode
	}
	if got := status(""); got != 404 {
		t.Fatalf("without any agent: %d, want 404", got)
	}
	secret, token := b.token("Claude", false, allPorts)
	if got := status(""); got != 401 {
		t.Fatalf("without a token: %d, want 401", got)
	}
	if got := status("Bearer dezkvm_wrong"); got != 401 {
		t.Fatalf("with a wrong token: %d, want 401", got)
	}
	c := b.connect(secret)
	b.Contains(c.InitializeResult().Instructions, "list_ports")
	c.call("list_ports", nil, false)
	if _, err := b.Users.DeleteToken(b.Admin(), token.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_ports"}); err == nil {
		t.Fatal("a deleted token still works")
	}
}

func TestPermissions(t *testing.T) {
	b := newBench(t)
	secret, _ := b.token("Watcher", false, map[string][]auth.Permission{"p1": {auth.See}, "p2": {auth.See, auth.Files}})
	c := b.connect(secret)
	list, err := c.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if want := []string{"copy_files", "job_status", "list_files", "list_images", "list_ports", "read_file", "screenshot", "switch_drive", "wait_for_change", "write_file"}; !slices.Equal(names, want) {
		t.Fatalf("tools %q, want %q", names, want)
	}
	text, _ := c.call("list_ports", nil, false)
	b.Contains(text, "KVM Port 1", "KVM Port 2")
	if strings.Contains(text, "KVM Port 3") {
		t.Fatal("a hidden port is listed")
	}
	text, _ = c.call("job_status", nil, false)
	b.Contains(text, "j1")
	if strings.Contains(text, "j3") {
		t.Fatal("a job of a hidden port is listed")
	}
	text, _ = c.call("list_files", in{"port": "p1"}, true)
	b.Contains(text, "no permission")
	text, _ = c.call("screenshot", in{"port": "p3"}, true)
	b.Contains(text, "no port", "KVM Port 1, KVM Port 2")
	text, _ = c.call("screenshot", nil, true)
	b.Contains(text, "say which port")
	text, _ = c.call("copy_files", in{"from_port": "p2", "to_port": "p1", "paths": []string{"a"}}, true)
	b.Contains(text, "no permission")
	if len(b.Copies) != 0 {
		t.Fatal("copied without the permission")
	}
	if _, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "power", Arguments: in{"port": "p1", "action": "press"}}); err == nil {
		t.Fatal("power is offered without the permission")
	}
}

func TestScreen(t *testing.T) {
	b := newBench(t)
	secret, _ := b.token("Claude", false, allPorts)
	c := b.connect(secret)
	u := b.Units[0]
	red := color.RGBA{230, 20, 20, 255}
	u.Paint(image.Rect(960, 540, 1110, 690), red) // 640,360 to 740,460 for the agent
	u.Shown(t)

	isRed := func(img image.Image, x, y int) bool { r, g, _, _ := img.At(x, y).RGBA(); return r > 45000 && g < 15000 }
	text, picture := c.call("screenshot", in{"port": "kvm port 1"}, false)
	b.Contains(text, "1280 x 720")
	if s := picture.Bounds().Size(); s != image.Pt(1280, 720) || !isRed(picture, 645, 365) || !isRed(picture, 735, 455) || isRed(picture, 630, 350) || isRed(picture, 750, 470) {
		t.Fatalf("wrong picture of %v", s)
	}
	_, picture = c.call("screenshot", in{"port": "p1", "x": 640, "y": 360, "width": 100, "height": 100}, false)
	if s := picture.Bounds().Size(); s != image.Pt(150, 150) || !isRed(picture, 5, 5) || !isRed(picture, 145, 145) {
		t.Fatalf("wrong part of %v", s)
	}
	text, _ = c.call("screenshot", in{"port": "p1", "x": 1300, "y": 0, "width": 100, "height": 100}, true)
	b.Contains(text, "1280 x 720 pixels")

	// Something the size of a text cursor is no change
	go func() {
		time.Sleep(300 * time.Millisecond)
		u.Paint(image.Rect(100, 100, 103, 124), color.White)
		time.Sleep(700 * time.Millisecond)
		u.Paint(image.Rect(200, 200, 500, 300), color.White)
	}()
	start := time.Now()
	text, _ = c.call("wait_for_change", in{"port": "p1"}, false)
	if took := time.Since(start); took < 900*time.Millisecond || took > 5*time.Second {
		t.Fatalf("noticed after %v: %s", took, text)
	}
	b.Contains(text, "changed")
	// Changes since the last picture count too
	u.Paint(image.Rect(200, 200, 500, 300), color.Black)
	u.Shown(t)
	text, _ = c.call("wait_for_change", in{"port": "p1", "seconds": 5}, false)
	b.Contains(text, "changed (after 0.") // at once, but a slow computer needs a moment
	text, _ = c.call("wait_for_change", in{"port": "p1", "seconds": 0.5}, false)
	b.Contains(text, "Nothing changed")
	text, _ = c.call("wait_for_change", in{"port": "p1", "until": "still"}, false)
	b.Contains(text, "Nothing moved")

	u.Picture = "none"
	text, _ = c.call("screenshot", in{"port": "p1"}, false)
	b.Contains(text, "send no picture")
}

func TestInput(t *testing.T) {
	b := newBench(t)
	secret, token := b.token("Claude", false, allPorts)
	c := b.connect(secret)
	u := b.Units[0]

	text, picture := c.call("mouse", in{"port": "p1", "action": "click", "x": 640, "y": 360, "screenshot": true}, false)
	b.Contains(text, "Clicked at 640, 360", "1280 x 720")
	if picture == nil {
		t.Fatal("no picture")
	}
	if got, want := u.Chip.Log(), []string{"mouse at 2049 2050", "buttons 1 at 2049 2050", "buttons 0 at 2049 2050"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	c.call("mouse", in{"port": "p1", "action": "scroll", "x": 1279, "y": 719, "direction": "up", "amount": 2}, false)
	if got, want := u.Chip.Log(), []string{"mouse at 4094 4093", "wheel 1", "wheel 1"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	c.call("mouse", in{"port": "p1", "action": "drag", "x": 0, "y": 0, "to_x": 100, "to_y": 100}, false)
	c.call("mouse", in{"port": "p1", "action": "drag", "x": 0, "y": 0}, true)
	c.call("mouse", in{"port": "p1", "action": "click", "x": 1280, "y": 0}, true)
	u.Chip.Log()

	c.call("type_text", in{"port": "p1", "text": "Secret, 1!\n"}, false)
	if got := u.Chip.Text(); got != "Secret, 1!\n" {
		t.Fatalf("typed %q", got)
	}
	text, _ = c.call("type_text", in{"port": "p1", "text": "Secr§t"}, true)
	b.Contains(text, "§", "nothing was typed")
	c.call("type_text", in{"port": "p1", "text": strings.Repeat("x", maxText+1)}, true)
	u.Chip.Log()
	c.call("press_keys", in{"port": "p1", "keys": "Ctrl+Alt+Delete"}, false)
	if got, want := u.Chip.Log(), []string{"modifiers 05", "key 4C with 05", "modifiers 00"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	c.call("press_keys", in{"port": "p1", "keys": "Down", "times": 3}, false)
	if got := u.Chip.Log(); len(got) != 3 {
		t.Fatalf("got %q", got)
	}
	c.call("press_keys", in{"port": "p1", "keys": "F2", "repeat_seconds": 1}, false)
	if got := u.Chip.Log(); len(got) < 3 || len(got) > 5 {
		t.Fatalf("got %q", got)
	}
	c.call("press_keys", in{"port": "p1", "keys": "Hyper"}, true)

	// Another agent has to wait, and a person ends the typing
	other, _ := b.token("Hermes", false, allPorts)
	text, _ = b.connect(other).call("press_keys", in{"port": "p1", "keys": "a"}, true)
	b.Contains(text, "Claude")
	page := u.Place.Enter("page", control.Person{ID: "x", Name: "ben"})
	go func() {
		time.Sleep(400 * time.Millisecond)
		page.Take()
	}()
	text, _ = c.call("type_text", in{"port": "p1", "text": strings.Repeat("ab", 500)}, true)
	b.Contains(text, "ben took over", "only the first")
	if u.Chip.Holds() {
		t.Fatal("a key is still down")
	}
	for name, args := range map[string]in{"screenshot": {}, "press_keys": {"keys": "a"}, "list_files": {}, "power": {"action": "press"}} {
		args["port"] = "p1"
		text, _ = c.call(name, args, true)
		b.Contains(text, "ben took over")
	}
	text, _ = c.call("list_ports", nil, false)
	b.Contains(text, `"agents_paused_by": "ben"`)
	u.Place.PauseAgents(false, "ben")
	c.call("screenshot", in{"port": "p1"}, false)
	b.server.Stop(token.ID, operate.ErrRemoved)

	log := b.Actions()
	b.Contains(log, "anna/Claude p1: Clicked at 640, 360 []", "Typed 11 characters []", "Pressed Ctrl+Alt+Delete []", "anna/Hermes p1: Pressed a key [")
	for _, secret := range []string{"Secr", "§"} {
		if strings.Contains(log, secret) {
			t.Fatalf("typed text is in the log: %s", log)
		}
	}
}

func TestFiles(t *testing.T) {
	b := newBench(t)
	secret, _ := b.token("Claude", false, allPorts)
	c := b.connect(secret)
	u := b.Units[1]
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	put := func(name string, raw []byte) {
		if err := os.WriteFile(filepath.Join(u.Folder, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.call("write_file", in{"port": "p2", "path": `a\b/c.txt`, "text": "Grüße"}, false)
	if raw, err := os.ReadFile(filepath.Join(u.Folder, "a", "b", "c.txt")); err != nil || string(raw) != "Grüße" {
		t.Fatalf("wrote %q, %v", raw, err)
	}
	text, _ := c.call("write_file", in{"port": "p2", "path": "/a/b/c.txt", "text": "new"}, true)
	b.Contains(text, "exists already")
	c.call("write_file", in{"port": "p2", "path": "/a/b/c.txt", "text": "new", "replace": true}, false)
	if text, _ = c.call("read_file", in{"port": "p2", "path": "/a/b/../b/c.txt"}, false); text != "new" {
		t.Fatalf("read %q", text)
	}
	put("utf16.txt", []byte{0xFF, 0xFE, 'H', 0, 0xFC, 0})
	if text, _ = c.call("read_file", in{"port": "p2", "path": "utf16.txt"}, false); text != "Hü" {
		t.Fatalf("read %q", text)
	}
	put("binary", []byte{1, 0, 2})
	put("large.txt", bytes.Repeat([]byte("x"), maxFile+1))
	for path, says := range map[string]string{"binary": "not a text file", "large.txt": "bytes", "a": "not a file", "missing": "there is no /missing"} {
		text, _ = c.call("read_file", in{"port": "p2", "path": path}, true)
		b.Contains(text, says)
	}
	for _, path := range []string{"../../outside.txt", outside} {
		text, _ = c.call("read_file", in{"port": "p2", "path": path}, true)
		if strings.Contains(text, "host") {
			t.Fatalf("read a file of the host: %s", text)
		}
	}
	if err := os.Symlink(outside, filepath.Join(u.Folder, "link")); err == nil {
		text, _ = c.call("read_file", in{"port": "p2", "path": "link"}, true)
		c.call("write_file", in{"port": "p2", "path": "link", "text": "x", "replace": true}, true)
	}
	text, _ = c.call("list_files", in{"port": "p2"}, false)
	b.Contains(text, `"path": "/"`, `"name": "a"`, `"folder": true`, "utf16.txt")

	c.call("copy_files", in{"from_port": "p2", "to_port": "KVM Port 3", "paths": []string{"/a"}}, false)
	if len(b.Copies) != 1 || b.Copies[0].Existing != "skip" || b.Copies[0].To != "p3" {
		t.Fatalf("copies: %+v", b.Copies)
	}
	c.call("switch_drive", in{"port": "p2", "to": "computer"}, false)
	text, _ = c.call("list_files", in{"port": "p2"}, true)
	b.Contains(text, "not connected to this host")
	if _, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "switch_drive", Arguments: in{"port": "p2", "to": "moon"}}); err == nil && u.Drive != "computer" {
		t.Fatal("the drive went to the moon")
	}
}

func TestPowerNeedsAPerson(t *testing.T) {
	b := newBench(t)
	b.AddImage("debian.iso")
	secret, _ := b.token("Claude", false, allPorts)
	c := b.connect(secret)
	answer := func(allow bool) {
		for range 200 {
			for _, r := range b.Questions.Open(func(string) bool { return true }) {
				b.Questions.Answer(r.ID, "ben", allow, func(string) bool { return true })
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	go answer(false)
	text, _ := c.call("power", in{"port": "p1", "action": "reset"}, true)
	b.Contains(text, "ben did not allow it")
	if len(b.Pressed) != 0 {
		t.Fatal("pressed though a person refused")
	}
	go answer(true)
	c.call("power", in{"port": "p1", "action": "hold"}, false)
	go answer(true)
	c.call("write_image", in{"port": "p1", "image": "debian.iso"}, false)
	c.call("write_image", in{"port": "p1", "image": "../secret"}, true)

	// Nobody is asked about buttons that have no cable
	b.SetPort(1, func(p *operate.Port) { p.NotConnected = []string{"power"} })
	text, _ = c.call("power", in{"port": "p2", "action": "press"}, true)
	b.Contains(text, "not connected on KVM Port 2: power buttons")
	text, _ = c.call("list_ports", in{}, false)
	b.Contains(text, `"not_connected"`)

	free, _ := b.token("Trusted", true, map[string][]auth.Permission{"p1": operatetest.Everything})
	b.connect(free).call("power", in{"action": "press"}, false)
	if want := []string{"p1 power_hold", "p1 power_click"}; !slices.Equal(b.Pressed, want) || !slices.Equal(b.Written, []string{"p1 debian.iso"}) {
		t.Fatalf("pressed %q, written %q", b.Pressed, b.Written)
	}
	b.Contains(b.Actions(),
		"Pressed the reset button [ben did not allow it", "Held the power button for 6 seconds, allowed by ben []",
		"Started to write debian.iso to the USB drive, allowed by ben []", "anna/Trusted p1: Pressed the power button []")
}

func TestSizes(t *testing.T) {
	for _, s := range [][4]int{{1920, 1080, 1280, 720}, {1280, 720, 1280, 720}, {640, 480, 640, 480}, {1600, 1200, 960, 720}, {1280, 1024, 900, 720}, {3840, 1080, 1280, 360}} {
		if got := fit(image.Pt(s[0], s[1])); got != image.Pt(s[2], s[3]) {
			t.Errorf("%dx%d becomes %v", s[0], s[1], got)
		}
	}
}

func BenchmarkScreenshot(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for n := range img.Pix {
		img.Pix[n] = uint8(n * n / 977)
	}
	var raw bytes.Buffer
	_ = jpeg.Encode(&raw, img, nil)
	for b.Loop() {
		img, _ := jpeg.Decode(bytes.NewReader(raw.Bytes()))
		_, _ = encode(img)
	}
}

// TestRemovedWhileAsking takes the token away while the agent waits for a
// person.
func TestRemovedWhileAsking(t *testing.T) {
	b := newBench(t)
	secret, token := b.token("robot", false, map[string][]auth.Permission{"p1": {auth.See, auth.Power}})
	c := b.connect(secret)
	over := make(chan time.Time, 1)
	go func() {
		_, _ = c.CallTool(context.Background(), &mcp.CallToolParams{Name: "power", Arguments: map[string]any{"port": "p1", "action": "press"}})
		over <- time.Now()
	}()
	for len(b.Questions.Open(func(string) bool { return true })) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := b.Users.DeleteToken(b.Admin(), token.ID); err != nil {
		t.Fatal(err)
	}
	b.server.Stop(token.ID, operate.ErrRemoved)
	select {
	case <-over:
	case <-time.After(3 * time.Second):
		t.Fatal("the agent still waits")
	}
	if n := len(b.Questions.Open(func(string) bool { return true })); n != 0 {
		t.Errorf("%d questions are still open", n)
	}
	b.Contains(b.Actions(), "the access token was removed")
}

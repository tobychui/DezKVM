package kvmhid

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/keymap"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid/fakechip"
)

func newTestController(t *testing.T) (*Controller, *fakechip.Chip) {
	t.Helper()
	chip := fakechip.New()
	c := NewHIDController(&Config{ScrollSensitivity: 1})
	c.Attach(chip)
	t.Cleanup(c.Close)
	return c, chip
}

func combination(t *testing.T, text string) keymap.Combination {
	t.Helper()
	k, err := keymap.US.ParseCombination(text)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestTypeAllCharacters(t *testing.T) {
	c, chip := newTestController(t)
	text := "Hello, World!\n"
	for r := '!'; r <= '~'; r++ {
		text += string(r) + string(r) // twice, a held key would only count once
	}
	strokes, _ := keymap.US.Strokes(text)
	last := 0
	typed, err := c.Type(context.Background(), "me", strokes, func(n int) { last = n })
	if err != nil || typed != len(strokes) || last != typed {
		t.Fatalf("typed %d of %d, progress %d, %v", typed, len(strokes), last, err)
	}
	if got := chip.Text(); got != text {
		t.Fatalf("typed %q\n  got %q", text, got)
	}
	if chip.Holds() {
		t.Fatal("a key is still down")
	}
}

func TestLostReportsAreRepeated(t *testing.T) {
	c, chip := newTestController(t)
	strokes, _ := keymap.US.Strokes("aaBB")
	chip.SetFail(3)
	if _, err := c.Type(context.Background(), "me", strokes, nil); err != nil {
		t.Fatal(err)
	}
	if got := chip.Text(); got != "aaBB" || chip.Holds() {
		t.Fatalf("got %q, still down: %v", got, chip.Holds())
	}
}

func TestCapsLockDoesNotMatter(t *testing.T) {
	c, chip := newTestController(t)
	chip.SetCapsLock(true)
	strokes, _ := keymap.US.Strokes("Hello 1!")
	if _, err := c.Type(context.Background(), "me", strokes, nil); err != nil {
		t.Fatal(err)
	}
	if got := chip.Text(); got != "Hello 1!" || !chip.CapsLock() || chip.Holds() {
		t.Fatalf("got %q, Caps Lock %v, still down %v", got, chip.CapsLock(), chip.Holds())
	}
}

func TestTypingStops(t *testing.T) {
	c, chip := newTestController(t)
	strokes, _ := keymap.US.Strokes(strings.Repeat("ABCDEFGHIJ", 50))
	ctx, stop := context.WithCancelCause(context.Background())
	why := errors.New("a person took over")
	typed, err := c.Type(ctx, "me", strokes, func(n int) {
		if n == 5 {
			stop(why)
		}
	})
	if !errors.Is(err, why) || typed < 5 || typed > 6 || chip.Holds() {
		t.Fatalf("typed %d, %v, still down: %v", typed, err, chip.Holds())
	}
}

func TestPressMouseAndScroll(t *testing.T) {
	c, chip := newTestController(t)
	ctx := context.Background()
	if err := c.Press(ctx, "me", combination(t, "Ctrl+Alt+Delete"), 0); err != nil {
		t.Fatal(err)
	}
	if got, want := chip.Log(), []string{"modifiers 05", "key 4C with 05", "modifiers 00"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if err := c.Move("me", 100, 5000); err != nil {
		t.Fatal(err)
	}
	if err := c.Click(ctx, "me", ButtonRight, 2); err != nil {
		t.Fatal(err)
	}
	want := []string{"mouse at 100 4095"}
	for range 2 {
		want = append(want, "buttons 2 at 100 4095", "buttons 0 at 100 4095")
	}
	if got := chip.Log(); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if err := c.Drag(ctx, "me", ButtonLeft, 0, 0, 160, 320); err != nil {
		t.Fatal(err)
	}
	log := chip.Log()
	if log[1] != "buttons 1 at 0 0" || log[len(log)-1] != "buttons 0 at 160 320" || len(log) != 3+dragSteps {
		t.Fatalf("got %q", log)
	}
	if err := c.Scroll(ctx, "me", -2); err != nil {
		t.Fatal(err)
	}
	if got, want := chip.Log(), []string{"wheel -1", "wheel -1"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestNextOneStartsWithoutHeldKeys(t *testing.T) {
	c, chip := newTestController(t)
	press := &HIDCommand{Event: EventTypeKeyPress, Keycode: 17}
	if err := c.as("page 1", func() error { _, err := c.ConstructAndSendCmd(press); return err }); err != nil {
		t.Fatal(err)
	}
	if err := c.Button("page 1", ButtonLeft, true); err != nil || !chip.Holds() {
		t.Fatalf("nothing is held down, %v", err)
	}
	if err := c.ReleaseAll("page 2"); err != nil || !chip.Holds() {
		t.Fatal("someone else could release the keys")
	}
	if err := c.Move("agent", 1, 1); err != nil {
		t.Fatal(err)
	}
	if chip.Holds() {
		t.Fatal("the keys of the last one are still down")
	}
}

/* ---- The websocket of a page ---- */

type testPage struct {
	*websocket.Conn
	t *testing.T
}

type testMessage struct {
	Type, Rid, Status, Missing, Error string
	Main, Input, Moved                bool
	Typed, Done, All                  int
}

func openPage(t *testing.T, srv *httptest.Server, id, user string) testPage {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/?client="+id+"&user="+user, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return testPage{conn, t}
}

// next returns the next message that fits.
func (p testPage) next(what string, fits func(testMessage) bool) testMessage {
	p.t.Helper()
	_ = p.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var m testMessage
		if err := p.ReadJSON(&m); err != nil {
			p.t.Fatalf("waiting for %s: %v", what, err)
		}
		if fits(m) {
			return m
		}
	}
}

func (p testPage) control(what string, state control.PageState) {
	p.t.Helper()
	p.next(what, func(m testMessage) bool {
		return m.Type == "control" && control.PageState{Main: m.Main, Input: m.Input, Moved: m.Moved} == state
	})
}

func (p testPage) command(cmd HIDCommand) testMessage {
	p.t.Helper()
	cmd.Rid = "r" + time.Now().Format("150405.000000")
	if err := p.WriteJSON(cmd); err != nil {
		p.t.Fatal(err)
	}
	return p.next("an answer", func(m testMessage) bool { return m.Rid == cmd.Rid && m.Type == "" })
}

func newPageServer(t *testing.T) (*control.Desk, *fakechip.Chip, *httptest.Server) {
	c, chip := newTestController(t)
	desk := control.NewDesk(nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.ServePage(w, r, func() *control.Page {
			return desk.Enter(r.FormValue("client"), control.Person{ID: r.FormValue("user"), Name: r.FormValue("user")})
		}, nil)
	}))
	t.Cleanup(srv.Close)
	return desk, chip, srv
}

func TestPagesShareAPort(t *testing.T) {
	_, chip, srv := newPageServer(t)
	a := openPage(t, srv, "a", "ben")
	a.control("the port", control.PageState{Main: true, Input: true})
	if m := a.command(HIDCommand{Event: EventTypeKeyPress, Keycode: 16}); m.Status != statusOK || !chip.Holds() {
		t.Fatalf("pressing Shift: %+v", m)
	}

	b := openPage(t, srv, "b", "carl")
	b.control("watching", control.PageState{})
	if m := b.command(HIDCommand{Event: EventTypeKeyPress, Keycode: 65}); m.Status != statusWatching {
		t.Fatalf("a key of a page that only watches: %+v", m)
	}
	if m := b.command(HIDCommand{Event: EventTypeTake}); m.Status != statusOK {
		t.Fatalf("taking over: %+v", m)
	}
	a.control("watching after somebody took over", control.PageState{})
	for deadline := time.Now().Add(time.Second); chip.Holds(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Shift of the first page is still down")
		}
	}

	b2 := openPage(t, srv, "b2", "carl")
	b2.control("the port in the new window", control.PageState{Main: true, Input: true})
	b.control("moved to the new window", control.PageState{Moved: true})
}

// As many keys as a keyboard reports at once, see www/js/magic-key.js
func TestPageHoldsSixKeys(t *testing.T) {
	desk, chip, srv := newPageServer(t)
	a := openPage(t, srv, "a", "ben")
	a.control("the port", control.PageState{Main: true, Input: true})
	chip.Log()
	keys := []int{17, 16, 18, 65, 66, 67, 68, 49, 32} // Ctrl, Shift, Alt and A B C D 1 Space
	for _, event := range []EventType{EventTypeKeyPress, EventTypeKeyRelease} {
		for _, key := range keys {
			if m := a.command(HIDCommand{Event: event, Keycode: key}); m.Status != statusOK {
				t.Fatalf("event %d of key %d: %s", event, key, m.Status)
			}
		}
	}
	want := []string{"modifiers 01", "modifiers 03", "modifiers 07", "key 04 with 07", "key 05 with 07", "key 06 with 07",
		"key 07 with 07", "key 1E with 07", "key 2C with 07", "modifiers 06", "modifiers 04", "modifiers 00"}
	if got := chip.Log(); !slices.Equal(got, want) || chip.Holds() {
		t.Fatalf("got %q, still down: %v", got, chip.Holds())
	}
	if len(desk.People()) != 1 {
		t.Fatal("the page left")
	}
}

func TestPageTypesText(t *testing.T) {
	desk, chip, srv := newPageServer(t)
	a := openPage(t, srv, "a", "ben")
	if m := a.command(HIDCommand{Event: EventTypeText, Text: "Hi é!"}); m.Status != statusOK || m.Typed != 4 || m.Missing != "é" {
		t.Fatalf("typing: %+v", m)
	}
	if got := chip.Text(); got != "Hi !" {
		t.Fatalf("typed %q", got)
	}

	long := strings.Repeat("ab", 500)
	for _, end := range []struct {
		status string
		stop   func()
	}{
		{statusStopped, func() { _ = a.WriteJSON(HIDCommand{Event: EventTypeTextStop}) }},
		{statusWatching, func() { desk.Enter("b", control.Person{ID: "x", Name: "x"}).Take() }},
	} {
		if err := a.WriteJSON(HIDCommand{Event: EventTypeText, Text: long, Rid: "long"}); err != nil {
			t.Fatal(err)
		}
		m := a.next("progress", func(m testMessage) bool { return m.Type == "typing" })
		if m.Done == 0 || m.All != len(long) {
			t.Fatalf("progress %+v", m)
		}
		if m := a.command(HIDCommand{Event: EventTypeKeyPress, Keycode: 65}); m.Status != statusTyping {
			t.Fatalf("a key while a text is typed: %+v", m)
		}
		end.stop()
		m = a.next("the end", func(m testMessage) bool { return m.Rid == "long" && m.Type == "" })
		if m.Status != end.status || m.Typed == 0 || m.Typed >= len(long) {
			t.Fatalf("%s: %+v", end.status, m)
		}
	}
}

// shorter makes the waiting of the pages short for one test.
func shorter(t *testing.T, ping, alive, away time.Duration) {
	before := []time.Duration{pingEvery, aliveTime, awayTime}
	pingEvery, aliveTime, awayTime = ping, alive, away
	t.Cleanup(func() { pingEvery, aliveTime, awayTime = before[0], before[1], before[2] })
}

func waitForNobody(t *testing.T, desk *control.Desk, within time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(within); len(desk.People()) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the page is still listed")
		}
	}
}

func TestSilentPageLeaves(t *testing.T) {
	shorter(t, 30*time.Millisecond, 200*time.Millisecond, time.Hour)
	desk, chip, srv := newPageServer(t)
	a := openPage(t, srv, "a", "ben")
	a.control("the port", control.PageState{Main: true, Input: true})
	a.command(HIDCommand{Event: EventTypeKeyPress, Keycode: 16})

	// While the browser reads it also answers the pings
	_ = a.SetReadDeadline(time.Now().Add(600 * time.Millisecond))
	if _, _, err := a.ReadMessage(); !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("the page was sent away though it answers: %v", err)
	}
	if len(desk.People()) != 1 {
		t.Fatal("the page is not listed though it answers")
	}
	// Now nobody reads any more, but the connection stays open
	waitForNobody(t, desk, time.Second)
	if !desk.IsMain("somebody else") {
		t.Fatal("its place is kept")
	}
	for deadline := time.Now().Add(time.Second); chip.Holds(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("its Shift is still down")
		}
	}
}

func TestPageInTheBackground(t *testing.T) {
	shorter(t, time.Hour, time.Hour, 150*time.Millisecond)
	desk, _, srv := newPageServer(t)
	a := openPage(t, srv, "a", "ben")
	a.control("the port", control.PageState{Main: true, Input: true})
	for _, event := range []EventType{EventTypeAway, EventTypeBack} {
		if err := a.WriteJSON(HIDCommand{Event: event}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if len(desk.People()) != 1 {
		t.Fatal("the page was sent away though it is in front again")
	}
	_ = a.WriteJSON(HIDCommand{Event: EventTypeAway})
	_ = a.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err := a.ReadMessage(); websocket.IsCloseError(err, closeCodeAway) {
			break
		} else if err != nil {
			t.Fatalf("closed with %v", err)
		}
	}
	waitForNobody(t, desk, time.Second)
	if !desk.IsMain("somebody else") {
		t.Fatal("its place is kept")
	}
}

func TestClosedChipDisconnectsPages(t *testing.T) {
	c, _ := newTestController(t)
	desk := control.NewDesk(nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.ServePage(w, r, func() *control.Page { return desk.Enter("a", control.Person{ID: "1"}) }, nil)
	}))
	defer srv.Close()
	a := openPage(t, srv, "a", "ben")
	a.control("the port", control.PageState{Main: true, Input: true})
	c.Close()
	_ = a.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err := a.ReadMessage(); err != nil {
			if !websocket.IsCloseError(err, websocket.CloseServiceRestart) {
				t.Fatalf("closed with %v", err)
			}
			return
		}
	}
}

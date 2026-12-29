package dezkvm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid/fakechip"
	"imuslab.com/dezkvm/dezkvmd/mod/usbcapture"
)

func newTestInstance(t *testing.T) (*DezkVM, *UsbKvmDeviceInstance, *fakechip.Chip) {
	t.Helper()
	d := newTestManager(t)
	inst := newUnit(d, "dev1")
	chip := fakechip.New()
	inst.usbKVMController = kvmhid.NewHIDController(&kvmhid.Config{ScrollSensitivity: 1})
	inst.usbKVMController.Attach(chip)
	t.Cleanup(inst.usbKVMController.Close)
	d.units["dev1"] = inst
	return d, inst, chip
}

// The desk itself is tested in mod/control, this is about how a unit uses it.
func TestDeskOfAUnit(t *testing.T) {
	d, inst, chip := newTestInstance(t)
	inst.usbCaptureDevice = &usbcapture.Instance{}
	from := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := r.FormValue("user")
		d.HandleHIDEvents(w, r, "dev1", control.Person{ID: user, Name: user}, func(name string) { from <- name })
	}))
	defer srv.Close()
	open := func(client, user string) (*websocket.Conn, func() control.PageState) {
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/?client="+client+"&user="+user, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn, func() (s control.PageState) {
			t.Helper()
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			if err := conn.ReadJSON(&s); err != nil {
				t.Fatal(err)
			}
			return s
		}
	}
	a, stateA := open("a", "ben")
	if s := stateA(); !s.Main || !s.Input {
		t.Fatalf("first page: %+v", s)
	}
	b, stateB := open("b", "carl")
	if s := stateB(); s.Main || s.Input {
		t.Fatalf("second user: %+v", s)
	}
	if v := inst.View().Control; v.Person != "ben" || !inst.statusLED.Load() {
		t.Fatalf("view: %+v, LED %v", v, inst.statusLED.Load())
	}

	// Sound and WebRTC are for the main page
	sound := httptest.NewRecorder()
	d.HandleAudioStreams(sound, httptest.NewRequest("GET", "/?client=b", nil), "dev1")
	if sound.Code != http.StatusConflict {
		t.Fatalf("the watching page got the sound: %d", sound.Code)
	}

	if err := a.WriteJSON(kvmhid.HIDCommand{Event: kvmhid.EventTypeText, Text: "Hi"}); err != nil {
		t.Fatal(err)
	}
	if err := b.WriteJSON(kvmhid.HIDCommand{Event: kvmhid.EventTypeTake}); err != nil {
		t.Fatal(err)
	}
	if s := stateB(); !s.Main || !s.Input || <-from != "ben" {
		t.Fatalf("after taking over: %+v", s)
	}
	a.Close()
	b.Close()
	for deadline := time.Now().Add(10 * time.Second); inst.statusLED.Load() || chip.Holds(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the unit does not notice that everybody has left")
		}
	}
}

// A page must not end the WebRTC session of another one when it switches to
// MJPEG or goes away.
func TestWebRTCStopOnlyByOwner(t *testing.T) {
	d, inst, _ := newTestInstance(t)
	inst.webrtcClientID = "new-owner"

	stop := func(client string) string {
		rec := httptest.NewRecorder()
		d.HandleWebRTCStop(rec, httptest.NewRequest("POST", "/api/v1/webrtc/dev1/stop?client="+client, nil), "dev1")
		var resp map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp["status"]
	}
	if got := stop("old-page"); got != "not_owner" {
		t.Fatalf("stop from old page: status %q, want not_owner", got)
	}
	if inst.webrtcClientID != "new-owner" {
		t.Fatal("old page cleared the owner's session")
	}
	if got := stop("new-owner"); got != "ok" {
		t.Fatalf("stop from owner: status %q, want ok", got)
	}
}

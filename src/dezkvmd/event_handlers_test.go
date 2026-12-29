package main

import (
	"crypto/tls"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// TestEventPing checks the answer that gives the viewer its network delay.
func TestEventPing(t *testing.T) {
	srv := testHost(t)
	_, cookie := loggedIn(t, srv)
	dialer := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	conn, _, err := dialer.Dial("wss"+strings.TrimPrefix(srv.URL, "https")+"/api/v1/events", http.Header{"Cookie": {cookie}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	conn.WriteMessage(websocket.TextMessage, []byte("no json")) // is ignored
	conn.WriteJSON(map[string]any{"type": "ping", "id": 7, "port": "11c30494"})
	for {
		var e struct {
			Type, Port string
			Data       struct {
				ID            int64
				Bytes, Frames *uint64
			}
		}
		if err := conn.ReadJSON(&e); err != nil {
			t.Fatal(err)
		}
		if e.Type != "pong" {
			continue
		}
		if e.Port != "11c30494" || e.Data.ID != 7 || e.Data.Bytes == nil || e.Data.Frames == nil {
			t.Fatalf("answer: %+v", e)
		}
		return
	}
}

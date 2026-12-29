package main

/*
	event_handlers.go - the event channel of the page

	One websocket per open page. It starts with the full state ("hello"), then
	every change follows as its own event, so the page never has to ask again:

	  hello         {"account": ..., "host": ..., "ports": [...], "jobs": [...],
	                "approvals": [...]}, again when an admin changed the account
	  host          host settings
	  port          a port unit, same fields as in /api/v1/instances
	  port_removed  the port unit was forgotten
	  lights        {"power": bool, "hdd": bool} of the remote computer
	  job           a job (see mod/jobs) started, went on or ended
	  job_removed   a job was taken off the list
	  approval      an agent asks for something, only for those who can allow it
	  approval_over {"id", "by", "allowed"}, it was answered or took too long
	  activity      an entry of the activity log is new or happened again
	  library       the image library changed, the page has to load it again

	The page may send {"type": "ping", "id": n, "port": uuid, "client": id}. The
	answer is a "pong" with the same id and what the MJPEG stream of this page
	has sent so far, which gives the page the network delay and the bitrate.
*/

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/activity"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
)

const (
	eventPingInterval = 20 * time.Second
	eventReadTimeout  = 50 * time.Second
	eventWriteTimeout = 10 * time.Second

	// closeCodeLoggedOut tells the page to go to the login page
	closeCodeLoggedOut = 4003

	// eventAccount is not sent, it makes the channel say hello again
	eventAccount = "account"
)

// Requests from other web sites never get here, see security.go
var eventUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,
	CheckOrigin:     func(*http.Request) bool { return true },
}

func visiblePorts(u *auth.User) []dezkvm.PortView {
	visible := []dezkvm.PortView{}
	if u == nil {
		return visible
	}
	for _, v := range dezkvmManager.Views() {
		if u.May(auth.See, v.UUID) {
			visible = append(visible, v)
		}
	}
	return visible
}

type pagePing struct {
	Type   string `json:"type"`
	ID     int64  `json:"id"`
	Port   string `json:"port"`
	Client string `json:"client"`
}

func answerPing(p pagePing) map[string]any {
	bytes, frames := dezkvmManager.SentMJPEG(p.Port, p.Client)
	return map[string]any{"id": p.ID, "bytes": bytes, "frames": frames}
}

// mayHear reports whether an event is for this user.
func mayHear(u *auth.User, e events.Event) bool {
	if e.User != "" && e.User != u.ID {
		return false
	}
	if entry, ok := e.Data.(activity.Entry); ok {
		return maySeeActivity(u, entry)
	}
	need := auth.See
	if e.Need != "" {
		need = auth.Permission(e.Need)
	}
	return (e.Port == "" || u.May(need, e.Port)) && u.MayOnAllPorts(need, e.Ports)
}

func helloTo(u *auth.User) events.Event {
	return events.Event{Type: "hello", Data: map[string]any{
		"account": accountOf(u), "host": currentHostSettings().forUser(u), "ports": visiblePorts(u),
		"jobs": visibleJobs(u), "approvals": approvals.Open(mayApprove(u)),
	}}
}

func handleEvents(w http.ResponseWriter, r *http.Request) {
	conn, err := eventUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	// Reading also notices that the page is gone
	gone, over := make(chan struct{}), make(chan struct{})
	defer close(over)
	pings := make(chan pagePing)
	go func() {
		defer close(gone)
		conn.SetReadLimit(1024)
		_ = conn.SetReadDeadline(time.Now().Add(eventReadTimeout))
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(eventReadTimeout))
		})
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var p pagePing
			if json.Unmarshal(raw, &p) != nil || p.Type != "ping" {
				continue
			}
			select {
			case pings <- p:
			case <-over:
				return
			}
		}
	}()

	send := func(e events.Event) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(eventWriteTimeout))
		return conn.WriteJSON(e) == nil
	}
	end := func(code int, reason string) {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	}

	// Subscribe first, so nothing is lost between the state and the events
	sub := eventHub.Subscribe()
	defer sub.Close()
	if u := authManager.UserOf(r); u == nil || !send(helloTo(u)) {
		return
	}
	ping := time.NewTicker(eventPingInterval)
	defer ping.Stop()
	for {
		var next *events.Event
		select {
		case <-gone:
			return
		case <-r.Context().Done():
			end(closeCodeLoggedOut, "logged out")
			return
		case <-ping.C:
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(eventWriteTimeout)) != nil {
				return
			}
		case p := <-pings:
			next = &events.Event{Type: "pong", Port: p.Port, Data: answerPing(p)}
		case e, ok := <-sub.C:
			if !ok {
				end(websocket.CloseTryAgainLater, "too slow")
				return
			}
			next = &e
		}
		u := authManager.UserOf(r) // the login may have ended meanwhile
		if u == nil {
			end(closeCodeLoggedOut, "logged out")
			return
		}
		if next == nil || !mayHear(u, *next) {
			continue
		}
		if next.Type == eventAccount {
			*next = helloTo(u)
		} else if s, ok := next.Data.(hostSettings); ok {
			next.Data = s.forUser(u)
		}
		if !send(*next) {
			return
		}
	}
}

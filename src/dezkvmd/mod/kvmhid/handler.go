package kvmhid

/*
	handler.go - keyboard and mouse of a page, over a websocket

	The page sends HIDCommand messages. Every one with a rid is answered with
	{"rid", "status"}, see the statuses below. mod/control decides whose input
	counts. The page hears about that with
	{"type": "control", ...} at the start and after every change. The connection
	ends with the context of its request, when the user may not go on.

	Text is typed here and not by the page, so a slow connection does not slow
	it down. Meanwhile the page gets {"type": "typing", "rid", "done", "all"}.

	Not every page says goodbye: its computer may fall asleep or lose the
	network. So every page is asked regularly whether it is still there, which
	its browser answers. A page whose window is in the background for long makes
	room for others as well. It comes back by itself when somebody looks at it.
*/

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
)

const (
	// maxQueuedCommands is how many commands may wait. When the remote
	// computer restarts and the chip is slow to answer, the oldest ones
	// without a rid are dropped.
	maxQueuedCommands = 10
	// MaxText is the longest text that is typed at once, in bytes.
	MaxText = 16 << 10

	typingNoteEvery = 150 * time.Millisecond
	socketWriteTime = 5 * time.Second

	// closeCodeAway tells a page that it was in the background for too long.
	closeCodeAway = 4004
)

// Variables, so that tests do not have to wait
var (
	pingEvery = 10 * time.Second
	// aliveTime is when a page is gone that does not answer.
	aliveTime = 30 * time.Second
	// awayTime is how long a page may be in the background.
	awayTime = 5 * time.Minute
)

const (
	statusOK       = "ok"
	statusError    = "error"
	statusStopped  = "stopped"
	statusWatching = "watching"
	statusTyping   = "typing" // a text is typed meanwhile, everything else has to wait
)

// hidClient is one connected websocket.
type hidClient struct {
	drop func() // disconnects the client, it may connect again
}

// dropClients disconnects all HID websockets because the keyboard chip is
// closed. The pages connect again.
func (c *Controller) dropClients() {
	c.clientsMu.Lock()
	defer c.clientsMu.Unlock()
	for cl := range c.clients {
		cl.drop()
	}
}

func (c *Controller) addClient(cl *hidClient) {
	c.clientsMu.Lock()
	defer c.clientsMu.Unlock()
	if c.clients == nil {
		c.clients = make(map[*hidClient]struct{})
	}
	c.clients[cl] = struct{}{}
}

func (c *Controller) removeClient(cl *hidClient) {
	c.clientsMu.Lock()
	defer c.clientsMu.Unlock()
	delete(c.clients, cl)
}

// Requests from other web sites never get here, see security.go
var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     func(*http.Request) bool { return true },
}

// hidACKReply answers a command.
type hidACKReply struct {
	Rid    string `json:"rid"`
	Status string `json:"status"`

	// For text
	Typed   int    `json:"typed,omitempty"`
	Missing string `json:"missing,omitempty"` // characters without a key
}

type controlNote struct {
	Type string `json:"type"` // "control"
	control.PageState
	Error string `json:"error,omitempty"` // why taking over did not work
}

type typingNote struct {
	Type string `json:"type"` // "typing"
	Rid  string `json:"rid"`
	Done int    `json:"done"`
	All  int    `json:"all"`
}

// pageSocket is one open websocket of a page.
type pageSocket struct {
	c    *Controller
	page *control.Page
	conn *websocket.Conn

	writeMu sync.Mutex

	stopMu     sync.Mutex
	stopTyping context.CancelFunc // nil while nothing is typed

	endMu sync.Mutex
	ended int // the code it was closed with, 0 while it is open
}

// alive gives the page time until its next sign of life.
func (s *pageSocket) alive() {
	s.endMu.Lock()
	defer s.endMu.Unlock()
	if s.ended == 0 {
		_ = s.conn.SetReadDeadline(time.Now().Add(aliveTime))
	}
}

// end closes the connection. The page has a second to answer.
func (s *pageSocket) end(code int, reason string) {
	_ = s.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	s.endMu.Lock()
	defer s.endMu.Unlock()
	s.ended = code
	_ = s.conn.SetReadDeadline(time.Now().Add(time.Second))
}

// leftForGood tells from the error of the last read whether the page is gone,
// or may be back in a moment.
func (s *pageSocket) leftForGood(err error) bool {
	s.endMu.Lock()
	defer s.endMu.Unlock()
	switch s.ended {
	case closeCodeAway:
		return true
	case 0:
		// It says goodbye when it is closed or goes elsewhere, or it was silent
		// for too long
		var network net.Error
		return websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived) ||
			errors.As(err, &network) && network.Timeout()
	}
	return false
}

func (s *pageSocket) send(v any) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(socketWriteTime))
	_ = s.conn.WriteJSON(v) // a broken connection also ends the reading
}

func (s *pageSocket) sendControl(err error) {
	note := controlNote{Type: "control", PageState: s.page.State()}
	if err != nil {
		note.Error = err.Error()
	}
	s.send(note)
}

// ServePage handles the websocket of a page until it ends. enter is called
// once the connection stands, took after the page took over from somebody.
func (c *Controller) ServePage(w http.ResponseWriter, r *http.Request, enter func() *control.Page, took func(from string)) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Println("Failed to upgrade to websocket:", err)
		return
	}
	defer conn.Close()
	conn.SetReadLimit(2*MaxText + 1024)

	s := &pageSocket{c: c, conn: conn}
	client := &hidClient{drop: func() { s.end(websocket.CloseServiceRestart, "keyboard chip disconnected") }}
	c.addClient(client)
	defer c.removeClient(client)
	stop := context.AfterFunc(r.Context(), func() {
		s.endTyping()
		client.drop()
	})
	defer stop()
	select {
	case <-c.closed: // closed while this page was connecting
		client.drop()
		return
	default:
	}

	s.page = enter()
	forGood := false
	defer func() { s.page.Leave(forGood) }()

	var work sync.WaitGroup
	over := make(chan struct{})
	queue := make(chan *HIDCommand, maxQueuedCommands)
	work.Add(2)
	go func() {
		defer work.Done()
		ping := time.NewTicker(pingEvery)
		defer ping.Stop()
		s.sendControl(nil)
		for {
			select {
			case <-ping.C:
				_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(socketWriteTime))
			case <-s.page.Changed():
				if !s.page.State().Input {
					_ = c.ReleaseAll(s.page.Owner())
				}
				s.sendControl(nil)
			case <-over:
				return
			}
		}
	}()
	go func() {
		defer work.Done()
		for cmd := range queue {
			s.answer(cmd, s.run(cmd))
		}
		_ = c.ReleaseAll(s.page.Owner())
	}()

	var away *time.Timer // runs while the page is in the background
	away = time.AfterFunc(awayTime, func() {
		if s.typing() {
			away.Reset(awayTime)
			return
		}
		s.end(closeCodeAway, "in the background for too long")
	})
	away.Stop()
	defer away.Stop()

	conn.SetPongHandler(func(string) error { s.alive(); return nil })
	s.alive()
	for {
		_, message, err := conn.ReadMessage()
		if err != nil {
			forGood = s.leftForGood(err)
			break
		}
		s.alive()
		cmd := &HIDCommand{}
		if err := json.Unmarshal(message, cmd); err != nil {
			log.Println("Error parsing message:", err)
			continue
		}
		switch cmd.Event {
		case EventTypeTextStop:
			s.endTyping()
			continue
		case EventTypeAway:
			away.Reset(awayTime)
			continue
		case EventTypeBack:
			away.Stop()
			continue
		case EventTypeTake:
			from, err := s.page.Take()
			if err != nil {
				s.sendControl(err)
			} else if from != "" && took != nil {
				took(from)
			}
			s.answer(cmd, hidACKReply{Status: statusOK})
			continue
		}
		if s.typing() {
			s.answer(cmd, hidACKReply{Status: statusTyping})
			continue
		}
		if cmd.Rid != "" {
			queue <- cmd // is answered, so it must not be dropped
			continue
		}
		select {
		case queue <- cmd:
		default:
			// Queue full: drop the oldest one, new input should not wait behind it
			select {
			case <-queue:
			default:
			}
			queue <- cmd
		}
	}
	s.endTyping()
	close(queue)
	close(over)
	work.Wait()
}

func (s *pageSocket) answer(cmd *HIDCommand, a hidACKReply) {
	if cmd.Rid != "" {
		a.Rid = cmd.Rid
		s.send(a)
	}
}

func (s *pageSocket) run(cmd *HIDCommand) hidACKReply {
	var ctx context.Context
	if cmd.Event != EventTypeHIDReset {
		ctx = s.page.Input()
	} else if s.page.State().Input {
		ctx = context.Background() // every page sends one when it opens, that is not a person yet
	}
	if ctx == nil {
		return hidACKReply{Status: statusWatching}
	}
	s.c.RecordActivity()
	if cmd.Event == EventTypeText {
		return s.typeText(ctx, cmd)
	}
	err := s.c.as(s.page.Owner(), func() error { _, err := s.c.ConstructAndSendCmd(cmd); return err })
	if err != nil {
		if cmd.Rid == "" {
			log.Println("Error sending HID command:", err)
		}
		return hidACKReply{Status: statusError}
	}
	return hidACKReply{Status: statusOK}
}

func (s *pageSocket) typeText(ctx context.Context, cmd *HIDCommand) hidACKReply {
	strokes, missing := s.c.Layout().Strokes(cmd.Text)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	s.stopMu.Lock()
	s.stopTyping = stop
	s.stopMu.Unlock()
	defer func() {
		s.stopMu.Lock()
		s.stopTyping = nil
		s.stopMu.Unlock()
	}()

	last := time.Now()
	typed, err := s.c.Type(ctx, s.page.Owner(), strokes, func(done int) {
		s.page.Input() // the person is still busy
		if time.Since(last) >= typingNoteEvery {
			last = time.Now()
			s.send(typingNote{Type: "typing", Rid: cmd.Rid, Done: done, All: len(strokes)})
		}
	})
	a := hidACKReply{Status: statusOK, Typed: typed, Missing: missing}
	switch {
	case err == nil:
	case errors.Is(context.Cause(ctx), control.ErrLost):
		a.Status = statusWatching
	case ctx.Err() != nil:
		a.Status = statusStopped
	default:
		log.Println("Typing a text failed:", err)
		a.Status = statusError
	}
	return a
}

func (s *pageSocket) typing() bool {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()
	return s.stopTyping != nil
}

func (s *pageSocket) endTyping() {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()
	if s.stopTyping != nil {
		s.stopTyping()
	}
}

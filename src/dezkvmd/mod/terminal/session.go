package terminal

/*
	session.go - one SSH session and the page that shows it

	The session is independent of its page. The output goes into a buffer with
	the last part of it, and the page is fed from there at its own speed. If
	the page is reloaded, the new one starts with the whole buffer.
*/

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// keepOutput is how much output a page gets after it was reloaded.
	keepOutput = 256 << 10
	// pageWindow is how much output may be on its way to the page. More would
	// make Ctrl+C slow, the page has to draw all of it first.
	pageWindow = 384 << 10
	chunkSize  = 32 << 10
	// maxInput bounds what was typed or pasted and not taken by the server.
	maxInput = 4 << 20

	pingTime  = 20 * time.Second
	readTime  = 50 * time.Second
	writeTime = 15 * time.Second

	// closeTaken tells a page that another one shows the session now.
	closeTaken = 4001
)

var (
	errPageGone  = errors.New("the page is gone")
	errClosed    = errors.New("the terminal was closed")
	errLoggedOut = errors.New("the login has ended")
	errTooMuch   = errors.New("the server did not take the pasted text")
	errShutdown  = errors.New("DezKVM is shutting down")
)

type session struct {
	m          *Manager
	id         string
	login      string // of the user who opened it
	who        string // name of the user
	host, user string
	port       int
	address    string // host:port
	old        bool   // allow outdated algorithms this time

	ctx    context.Context
	cancel context.CancelCauseFunc

	mu         sync.Mutex
	changed    *sync.Cond // on mu, for everything below
	output     []byte     // the last part of the output
	start      int64      // position of output[0] in all of the output
	input      []byte     // typed, but not read yet
	cols, rows int
	resize     func(cols, rows int) // nil until the shell runs
	question   *Message             // waits for an answer from the page
	answer     *bool
	end        *Message // the last message, set when it is over
	page       *page    // nil while there is none
	wait       *time.Timer
}

// page is a websocket that shows the session.
type page struct {
	conn     *websocket.Conn
	sent     int64 // position in the output
	drawn    int64 // the page has shown everything before it
	replay   int64 // everything before it is older than the page
	greeted  bool
	ready    bool // knows that the shell runs
	question *Message
}

func (s *session) run() {
	last := s.connect()
	s.cancel(errClosed) // ends what may still wait
	s.mu.Lock()
	s.end, s.question = &last, nil
	gone := s.page == nil
	s.changed.Broadcast()
	s.mu.Unlock()
	if gone && context.Cause(s.ctx) != errClosed {
		s.m.remove(s)
	}
}

func (s *session) total() int64 { return s.start + int64(len(s.output)) }

// Write takes output. It waits while the page has too much left to show, which
// makes the server wait too.
func (s *session) Write(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.ctx.Err() == nil && s.page != nil && s.total()-s.page.sent > keepOutput/2 {
		s.changed.Wait()
	}
	if s.ctx.Err() != nil {
		return 0, context.Cause(s.ctx)
	}
	s.output = append(s.output, data...)
	if len(s.output) > 2*keepOutput {
		cut := len(s.output) - keepOutput
		s.output = append(make([]byte, 0, 2*keepOutput+chunkSize), s.output[cut:]...)
		s.start += int64(cut)
	}
	s.changed.Broadcast()
	return len(data), nil
}

// readKeys waits for something to be typed.
func (s *session) readKeys() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.input) == 0 && s.ctx.Err() == nil {
		s.changed.Wait()
	}
	if s.ctx.Err() != nil {
		return nil, context.Cause(s.ctx)
	}
	keys := s.input
	s.input = nil
	return keys, nil
}

func (s *session) unreadKeys(keys []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.input = append(bytes.Clone(keys), s.input...)
}

// ask shows a question in the page and waits for the answer.
func (s *session) ask(question Message) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.question, s.answer = &question, nil
	s.changed.Broadcast()
	for s.answer == nil && s.ctx.Err() == nil {
		s.changed.Wait()
	}
	s.question = nil
	if s.ctx.Err() != nil {
		return false, context.Cause(s.ctx)
	}
	return *s.answer, nil
}

func (s *session) size() (cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cols, s.rows
}

// started is called when the shell runs with the given size.
func (s *session) started(cols, rows int, resize func(cols, rows int)) {
	s.mu.Lock()
	s.resize = resize
	nowCols, nowRows := s.cols, s.rows
	s.changed.Broadcast()
	s.mu.Unlock()
	if nowCols != cols || nowRows != rows {
		resize(nowCols, nowRows)
	}
}

func (s *session) setSize(cols, rows int) {
	if cols < 2 || rows < 1 || cols > 1000 || rows > 1000 {
		return
	}
	s.mu.Lock()
	same, resize := s.cols == cols && s.rows == rows, s.resize
	s.cols, s.rows = cols, rows
	s.mu.Unlock()
	if !same && resize != nil {
		resize(cols, rows)
	}
}

/* ---- The page ---- */

// show serves a page until it is gone. An older page loses the session.
func (s *session) show(p *page) {
	s.mu.Lock()
	if s.wait != nil {
		s.wait.Stop()
	}
	s.page = p
	p.sent = s.start
	if s.start > 0 { // the beginning is missing, so start with a whole line
		p.sent += int64(bytes.IndexByte(s.output, '\n') + 1)
	}
	p.drawn, p.replay = p.sent, s.total()
	s.changed.Broadcast()
	s.mu.Unlock()

	over := make(chan struct{})
	go s.feed(p)
	go keepAlive(p.conn, over)
	s.listen(p)
	close(over)
	p.conn.Close()
	s.leave(p)
}

// leave waits for the next page, the session ends if none comes.
func (s *session) leave(p *page) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != p {
		return
	}
	s.page = nil
	s.changed.Broadcast()
	if s.end != nil || s.ctx.Err() != nil {
		s.m.remove(s)
		return
	}
	s.wait = time.AfterFunc(s.m.opt.PageWait, func() {
		s.cancel(errPageGone)
		s.m.remove(s)
	})
}

func keepAlive(conn *websocket.Conn, over <-chan struct{}) {
	ticker := time.NewTicker(pingTime)
	defer ticker.Stop()
	for {
		select {
		case <-over:
			return
		case <-ticker.C:
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTime)) != nil {
				return
			}
		}
	}
}

// listen reads what the page sends.
func (s *session) listen(p *page) {
	alive := func(string) error { return p.conn.SetReadDeadline(time.Now().Add(readTime)) }
	p.conn.SetPongHandler(alive)
	_ = alive("")
	for {
		kind, raw, err := p.conn.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			s.typed(p, raw)
			continue
		}
		var m Message
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		switch m.Type {
		case "drawn":
			s.mu.Lock()
			p.drawn = min(p.drawn+max(m.Bytes, 0), p.sent)
			s.changed.Broadcast()
			s.mu.Unlock()
		case "resize":
			s.setSize(m.Cols, m.Rows)
		case "hostkey":
			s.mu.Lock()
			if s.question != nil {
				s.answer = &m.Accept
				s.changed.Broadcast()
			}
			s.mu.Unlock()
		case "close":
			s.cancel(errClosed)
			return
		}
	}
}

func (s *session) typed(p *page, keys []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != p {
		return
	}
	if len(s.input)+len(keys) > maxInput {
		s.cancel(errTooMuch)
		return
	}
	s.input = append(s.input, keys...)
	s.changed.Broadcast()
}

// next waits for what the page has to get next: a message or a part of the
// output. Both are empty once the page has lost the session.
func (s *session) next(p *page) (*Message, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		switch total := s.total(); {
		case s.page != p:
			return nil, nil
		case !p.greeted:
			p.greeted = true
			return &Message{Type: "open", Session: s.id, Host: s.host, Port: s.port, User: s.user,
				Cols: s.cols, Rows: s.rows, Bytes: p.replay - p.sent}, nil
		case p.sent < total && p.sent-p.drawn < pageWindow:
			end := min(total, p.sent+chunkSize)
			if p.sent < p.replay {
				end = min(end, p.replay)
			}
			data := bytes.Clone(s.output[p.sent-s.start : end-s.start])
			p.sent = end
			s.changed.Broadcast() // makes room in Write
			return nil, data
		case p.sent < total: // the page has to catch up first
		case s.question != nil && p.question != s.question:
			p.question = s.question
			return s.question, nil
		case s.resize != nil && !p.ready:
			p.ready = true
			return &Message{Type: "ready"}, nil
		case s.end != nil:
			return s.end, nil
		}
		s.changed.Wait()
	}
}

// feed is the only one that writes messages to the page.
func (s *session) feed(p *page) {
	defer p.conn.Close() // ends listen
	for {
		message, data := s.next(p)
		_ = p.conn.SetWriteDeadline(time.Now().Add(writeTime))
		var err error
		switch {
		case message != nil:
			err = p.conn.WriteJSON(message)
		case data != nil:
			err = p.conn.WriteMessage(websocket.BinaryMessage, data)
		default:
			sayGoodbye(p.conn, closeTaken, "shown by another page")
			return
		}
		if err != nil {
			return
		}
		if message != nil && (message.Type == "exit" || message.Type == "error") {
			sayGoodbye(p.conn, websocket.CloseNormalClosure, "")
			return
		}
	}
}

func sayGoodbye(conn *websocket.Conn, code int, reason string) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
}

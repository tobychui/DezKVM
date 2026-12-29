package terminal

/*
	terminal - SSH sessions for the page, without any other program

	Each terminal of the page is one websocket. Binary messages carry what the
	terminal shows and what is typed, text messages carry JSON commands.

	From the page:
	  open     host, port, user, cols, rows, old_algorithms: a new session
	  resume   session, cols, rows: back to a session after a reload
	  hostkey  accept: the answer to the question of the same name
	  resize   cols, rows
	  drawn    bytes: this much more output is on the screen
	  close    ends the session

	To the page:
	  open     session, host, port, user, cols, rows, bytes: this much old output
	           follows
	  hostkey  key_type, fingerprint: is this the right server?
	  ready    the shell runs
	  exit     code: the shell has ended, without code if the connection has
	  error    error, reason: there is no session

	A session belongs to the login that opened it and ends with it.
*/

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
	"imuslab.com/dezkvm/dezkvmd/mod/db"
)

const (
	// MaxSessions is how many sessions can be open at the same time.
	MaxSessions = 8
	// PageWait is how long a session waits for its page to come back.
	PageWait = 60 * time.Second

	loginCheckTime = time.Second
	firstTime      = 10 * time.Second // for the first message of the page
	maxMessage     = 256 << 10

	defaultCols, defaultRows = 80, 24
)

// Message is a command in either direction, see above.
type Message struct {
	Type             string `json:"type"`
	Session          string `json:"session,omitempty"`
	Host             string `json:"host,omitempty"`
	Port             int    `json:"port,omitempty"`
	User             string `json:"user,omitempty"`
	OldAlgorithms    bool   `json:"old_algorithms,omitempty"`
	Cols             int    `json:"cols,omitempty"`
	Rows             int    `json:"rows,omitempty"`
	Bytes            int64  `json:"bytes,omitempty"`
	Accept           bool   `json:"accept,omitempty"`
	KeyType          string `json:"key_type,omitempty"`
	Fingerprint      string `json:"fingerprint,omitempty"`
	KnownFingerprint string `json:"known_fingerprint,omitempty"`
	Code             *int   `json:"code,omitempty"`
	Reason           string `json:"reason,omitempty"` // key_changed, old_algorithms or gone
	Error            string `json:"error,omitempty"`
}

// Options holds configuration for the Manager.
type Options struct {
	DB  *db.DB
	Log func(format string, v ...interface{})
	// Note hears of every login on a server, with the name of the user.
	Note func(who, action string)
	// Allowed tells whether a login may still use the terminal.
	Allowed func(login string) bool
	// OwnKeys matches the public keys of the SSH server on this computer.
	OwnKeys string
	// PageWait replaces the constant of the same name in tests.
	PageWait time.Duration
}

// Manager holds the sessions, the known servers and the key pair of dezkvmd.
type Manager struct {
	opt  Options
	key  ssh.Signer
	over chan struct{}
	once sync.Once

	mu       sync.Mutex
	servers  map[string]Server // by address
	sessions map[string]*session
}

// New loads the known servers and starts watching the logins.
func New(opt Options) (*Manager, error) {
	if opt.OwnKeys == "" {
		opt.OwnKeys = "/etc/ssh/ssh_host_*_key.pub"
	}
	if opt.PageWait == 0 {
		opt.PageWait = PageWait
	}
	m := &Manager{opt: opt, over: make(chan struct{}), sessions: map[string]*session{}}
	if err := m.Reload(); err != nil {
		return nil, err
	}
	if err := m.loadKey(); err != nil {
		return nil, err
	}
	go m.watchLogins()
	return m, nil
}

func (m *Manager) logf(format string, v ...interface{}) {
	if m.opt.Log != nil {
		m.opt.Log(format, v...)
	}
}

// Close ends all sessions.
func (m *Manager) Close() {
	m.once.Do(func() { close(m.over) })
	for _, s := range m.all() {
		s.cancel(errShutdown)
	}
}

func (m *Manager) all() []*session {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]*session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	return list
}

func (m *Manager) remove(s *session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[s.id] == s {
		delete(m.sessions, s.id)
		m.logf("Terminal: %s@%s ended", s.user, s.address)
	}
}

// watchLogins ends the sessions of logins that are over.
func (m *Manager) watchLogins() {
	ticker := time.NewTicker(loginCheckTime)
	defer ticker.Stop()
	for {
		select {
		case <-m.over:
			return
		case <-ticker.C:
			for _, s := range m.all() {
				if !m.opt.Allowed(s.login) {
					s.cancel(errLoggedOut)
				}
			}
		}
	}
}

// Serve runs one terminal of the page. login names the login it belongs to,
// who is the name of the user for the log.
func (m *Manager) Serve(conn *websocket.Conn, login, who string) {
	defer conn.Close()
	conn.SetReadLimit(maxMessage)
	_ = conn.SetReadDeadline(time.Now().Add(firstTime))
	kind, raw, err := conn.ReadMessage()
	if err != nil {
		return
	}
	var first Message
	if kind != websocket.TextMessage || json.Unmarshal(raw, &first) != nil {
		return
	}
	s, refusal := m.sessionFor(first, login, who)
	if refusal != nil {
		_ = conn.SetWriteDeadline(time.Now().Add(writeTime))
		if conn.WriteJSON(refusal) == nil {
			sayGoodbye(conn, websocket.CloseNormalClosure, "")
		}
		return
	}
	s.setSize(first.Cols, first.Rows)
	s.show(&page{conn: conn})
}

func (m *Manager) sessionFor(first Message, login, who string) (*session, *Message) {
	switch first.Type {
	case "resume":
		m.mu.Lock()
		defer m.mu.Unlock()
		if s := m.sessions[first.Session]; s != nil && s.login == login {
			return s, nil
		}
		return nil, &Message{Type: "error", Reason: "gone", Error: "This terminal has ended."}
	case "open":
		s, err := m.open(first, login, who)
		if err != nil {
			return nil, &Message{Type: "error", Error: sentence(err)}
		}
		m.logf("Terminal: %s connects to %s@%s", who, s.user, s.address)
		return s, nil
	}
	return nil, &Message{Type: "error", Error: "Unknown command."}
}

func (m *Manager) open(first Message, login, who string) (*session, error) {
	host, err := cleanHost(first.Host)
	if err != nil {
		return nil, err
	}
	if first.Port < 1 || first.Port > 65535 {
		return nil, errors.New("the port must be between 1 and 65535")
	}
	if err := checkUser(first.User); err != nil {
		return nil, err
	}
	s := &session{
		m: m, id: uuid.NewString(), login: login, who: who,
		host: host, port: first.Port, user: first.User, address: addressOf(host, first.Port), old: first.OldAlgorithms,
		cols: defaultCols, rows: defaultRows,
	}
	s.changed = sync.NewCond(&s.mu)
	s.ctx, s.cancel = context.WithCancelCause(context.Background())
	context.AfterFunc(s.ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.changed.Broadcast()
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	open := 0
	for _, other := range m.sessions {
		if other.ctx.Err() == nil {
			open++
		}
	}
	if open >= MaxSessions {
		return nil, fmt.Errorf("%d terminals are open already, close one first", MaxSessions)
	}
	m.sessions[s.id] = s
	go s.run()
	return s, nil
}

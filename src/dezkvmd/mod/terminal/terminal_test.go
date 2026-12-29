package terminal

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
	"imuslab.com/dezkvm/dezkvmd/mod/db"
)

/* ---- An SSH server for the tests ---- */

const testPassword = "right one"

// sshServer has a shell that knows a few words, see shell.
type sshServer struct {
	port   int
	config *ssh.ServerConfig
	open   atomic.Int32 // connections

	mu    sync.Mutex
	sizes []string
	typed bytes.Buffer
}

func newKey(t *testing.T, kind string) ssh.Signer {
	t.Helper()
	var private any
	var err error
	switch kind {
	case "ed25519":
		_, private, err = ed25519.GenerateKey(rand.Reader)
	case "ecdsa":
		private, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "rsa":
		private, err = rsa.GenerateKey(rand.Reader, 2048)
	}
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func passwordLogin() *ssh.ServerConfig {
	return &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if string(password) == testPassword {
			return nil, nil
		}
		return nil, errors.New("wrong")
	}}
}

func startServer(t *testing.T, config *ssh.ServerConfig, port int, keys ...ssh.Signer) *sshServer {
	t.Helper()
	if len(keys) == 0 {
		keys = []ssh.Signer{newKey(t, "ed25519")}
	}
	for _, key := range keys {
		config.AddHostKey(key)
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	s := &sshServer{port: listener.Addr().(*net.TCPAddr).Port, config: config}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s
}

func (s *sshServer) serve(conn net.Conn) {
	s.open.Add(1)
	defer s.open.Add(-1)
	defer conn.Close()
	_, channels, requests, err := ssh.NewServerConn(conn, s.config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for offered := range channels {
		channel, requests, err := offered.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range requests {
				switch r.Type {
				case "pty-req":
					name := binary.BigEndian.Uint32(r.Payload)
					s.sized(r.Payload[4+name:])
				case "window-change":
					s.sized(r.Payload)
				case "shell":
					go s.shell(channel, conn)
				}
				_ = r.Reply(true, nil)
			}
		}()
	}
}

func (s *sshServer) sized(payload []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sizes = append(s.sizes, fmt.Sprintf("%dx%d", binary.BigEndian.Uint32(payload), binary.BigEndian.Uint32(payload[4:])))
}

func (s *sshServer) lastSize() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sizes) == 0 {
		return ""
	}
	return s.sizes[len(s.sizes)-1]
}

func (s *sshServer) shell(channel ssh.Channel, conn net.Conn) {
	defer channel.Close()
	fmt.Fprint(channel, "welcome\r\n$ ")
	var line []byte
	buffer := make([]byte, 32<<10)
	for {
		n, err := channel.Read(buffer)
		if err != nil {
			return
		}
		s.mu.Lock()
		s.typed.Write(buffer[:n])
		s.mu.Unlock()
		for _, key := range buffer[:n] {
			if key != '\r' {
				line = append(line, key)
				continue
			}
			word, number := string(line), 0
			line = nil
			switch {
			case word == "drop":
				conn.Close()
				return
			case strings.HasPrefix(word, "exit "):
				fmt.Sscanf(word, "exit %d", &number)
				_, _ = channel.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, uint32(number)))
				return
			case strings.HasPrefix(word, "lines "):
				fmt.Sscanf(word, "lines %d", &number)
				for i := 1; i <= number; i++ {
					if _, err := fmt.Fprintf(channel, "line %07d\r\n", i); err != nil {
						return
					}
				}
			default:
				fmt.Fprintf(channel, "you said %s\r\n", word)
			}
			fmt.Fprint(channel, "$ ")
		}
	}
}

/* ---- dezkvmd and a page ---- */

type host struct {
	t       *testing.T
	m       *Manager
	web     *httptest.Server
	allowed atomic.Bool
}

func newHost(t *testing.T, opt Options) *host {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h := &host{t: t}
	h.allowed.Store(true)
	opt.DB = d
	opt.Allowed = func(login string) bool { return login != "ended" && h.allowed.Load() }
	if opt.OwnKeys == "" {
		opt.OwnKeys = filepath.Join(t.TempDir(), "none")
	}
	if h.m, err = New(opt); err != nil {
		t.Fatal(err)
	}
	h.web = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		if conn, err := upgrader.Upgrade(w, r, nil); err == nil {
			h.m.Serve(conn, r.URL.Query().Get("login"), "tester")
		}
	}))
	t.Cleanup(func() {
		h.m.Close()
		h.web.Close()
		d.Close()
	})
	return h
}

// tab reads everything into text and messages.
type tab struct {
	t    *testing.T
	conn *websocket.Conn
	mute bool // does not say what it has drawn

	mu       sync.Mutex
	text     strings.Builder
	messages []Message
	closed   int
	received atomic.Int64
}

func (h *host) tab(login string, first Message) *tab { return h.newTab(login, first, false) }

func (h *host) newTab(login string, first Message, mute bool) *tab {
	h.t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(h.web.URL, "http")+"?login="+login, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	p := &tab{t: h.t, conn: conn, mute: mute}
	h.t.Cleanup(func() { conn.Close() })
	p.send(first)
	go p.read()
	return p
}

func (p *tab) read() {
	for {
		kind, raw, err := p.conn.ReadMessage()
		p.mu.Lock()
		if err != nil {
			p.closed = 1
			var end *websocket.CloseError
			if errors.As(err, &end) {
				p.closed = end.Code
			}
			p.mu.Unlock()
			return
		}
		if kind == websocket.BinaryMessage {
			p.text.Write(raw)
			p.received.Add(int64(len(raw)))
			if !p.mute {
				_ = p.conn.WriteJSON(Message{Type: "drawn", Bytes: int64(len(raw))})
			}
		} else {
			var m Message
			if err := json.Unmarshal(raw, &m); err != nil {
				p.t.Error(err)
			}
			p.messages = append(p.messages, m)
		}
		p.mu.Unlock()
	}
}

func (p *tab) send(m Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.conn.WriteJSON(m)
}

func (p *tab) typeKeys(keys string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.conn.WriteMessage(websocket.BinaryMessage, []byte(keys))
}

func (p *tab) screen() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.text.String()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(3 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("did not happen: %s", what)
}

func (p *tab) see(text string) {
	p.t.Helper()
	eventually(p.t, fmt.Sprintf("the text %q", text), func() bool { return strings.Contains(p.screen(), text) })
}

func (p *tab) get(kind string) Message {
	p.t.Helper()
	var found Message
	eventually(p.t, "the message "+kind, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, m := range p.messages {
			if m.Type == kind {
				found = m
				return true
			}
		}
		return false
	})
	return found
}

func (p *tab) waitClosed(code int) {
	p.t.Helper()
	eventually(p.t, fmt.Sprintf("the close code %d", code), func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.closed == code
	})
}

func to(s *sshServer) Message {
	return Message{Type: "open", Host: "127.0.0.1", Port: s.port, User: "toby", Cols: 100, Rows: 30}
}

// login goes through the questions of a new server.
func (h *host) login(s *sshServer) *tab {
	h.t.Helper()
	p := h.tab("a", to(s))
	p.get("hostkey")
	p.send(Message{Type: "hostkey", Accept: true})
	p.see("password: ")
	p.typeKeys(testPassword + "\r")
	p.see("$ ")
	return p
}

/* ---- Tests ---- */

func TestNewServerPasswordAndShell(t *testing.T) {
	t.Parallel()
	key := newKey(t, "ed25519")
	s, h := startServer(t, passwordLogin(), 0, key), newHost(t, Options{})
	p := h.tab("a", to(s))
	opened := p.get("open")
	if opened.Session == "" || opened.Host != "127.0.0.1" || opened.User != "toby" {
		t.Fatalf("open: %+v", opened)
	}
	question := p.get("hostkey")
	if question.KeyType != "ssh-ed25519" || question.Fingerprint != ssh.FingerprintSHA256(key.PublicKey()) {
		t.Fatalf("question: %+v", question)
	}
	if len(h.m.Servers()) != 0 {
		t.Fatal("saved before the user has said yes")
	}
	p.send(Message{Type: "hostkey", Accept: true})
	p.see("toby@127.0.0.1's password: ")
	p.typeKeys("wrong\r")
	p.see("Wrong password, please try again.")
	// Typing errors and arrow keys, in one piece as when pasted
	p.typeKeys("\x1b[Aright xx\x7f\x7f\x1bOBone\rhello\r")
	p.see("you said hello")
	p.get("ready")
	if strings.Contains(p.screen(), "right") || strings.Contains(p.screen(), "wrong\r") {
		t.Fatalf("the password was shown: %q", p.screen())
	}
	if s.lastSize() != "100x30" {
		t.Fatalf("size %s", s.lastSize())
	}
	p.send(Message{Type: "resize", Cols: 132, Rows: 43})
	eventually(t, "the new size", func() bool { return s.lastSize() == "132x43" })

	servers := h.m.Servers()
	if len(servers) != 1 || servers[0].User != "toby" || servers[0].Fingerprint != question.Fingerprint || servers[0].OldAlgorithms {
		t.Fatalf("saved: %+v", servers)
	}
	p.typeKeys("exit 7\r")
	if end := p.get("exit"); end.Code == nil || *end.Code != 7 {
		t.Fatalf("exit: %+v", end)
	}
	p.waitClosed(websocket.CloseNormalClosure)
	eventually(t, "the end of the session", func() bool { return len(h.m.all()) == 0 })

	// The second time there is no question
	again := h.tab("a", to(s))
	again.see("password: ")
	again.mu.Lock()
	defer again.mu.Unlock()
	for _, m := range again.messages {
		if m.Type == "hostkey" {
			t.Fatal("asked again for a known server")
		}
	}
}

func TestRefusedServerIsNotSaved(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	p := h.tab("a", to(s))
	p.get("hostkey")
	p.send(Message{Type: "hostkey"})
	if end := p.get("error"); !strings.Contains(end.Error, "not confirmed") {
		t.Fatalf("%+v", end)
	}
	if strings.Contains(p.screen(), "password") || len(h.m.Servers()) != 0 {
		t.Fatal("went on without a yes")
	}
}

func TestChangedKeyBlocks(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	h.login(s).typeKeys("exit 0\r")

	// The same address with another key
	other := startServer(t, passwordLogin(), 0)
	saved, _ := h.m.server(addressOf("127.0.0.1", s.port))
	saved.Port = other.port
	if err := h.m.saveServer(saved); err != nil {
		t.Fatal(err)
	}
	p := h.tab("a", to(other))
	end := p.get("error")
	if end.Reason != "key_changed" || end.Fingerprint == "" || end.Fingerprint == end.KnownFingerprint {
		t.Fatalf("%+v", end)
	}
	if strings.Contains(p.screen(), "password") {
		t.Fatal("asked for the password")
	}
	// Forgetting it makes it a new server
	if err := h.m.ForgetServer(addressOf("127.0.0.1", other.port)); err != nil {
		t.Fatal(err)
	}
	h.tab("a", to(other)).get("hostkey")
}

// A server with several keys must not look like a changed one, whichever key
// was saved.
func TestKnownKeyIsAskedForFirst(t *testing.T) {
	t.Parallel()
	keys := []ssh.Signer{newKey(t, "ed25519"), newKey(t, "ecdsa"), newKey(t, "rsa")}
	s, h := startServer(t, passwordLogin(), 0, keys...), newHost(t, Options{})
	if question := h.tab("a", to(s)).get("hostkey"); question.KeyType != ssh.KeyAlgoED25519 {
		t.Fatalf("a new server shows its %s key", question.KeyType)
	}
	for _, key := range keys {
		err := h.m.saveServer(Server{Host: "127.0.0.1", Port: s.port, User: "toby", Key: string(ssh.MarshalAuthorizedKey(key.PublicKey()))})
		if err != nil {
			t.Fatal(err)
		}
		h.tab("a", to(s)).see("password: ")
	}
}

func TestOwnServerNeedsNoQuestion(t *testing.T) {
	t.Parallel()
	key, folder := newKey(t, "ed25519"), t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "ssh_host_ed25519_key.pub"), ssh.MarshalAuthorizedKey(key.PublicKey()), 0600); err != nil {
		t.Fatal(err)
	}
	h := newHost(t, Options{OwnKeys: filepath.Join(folder, "ssh_host_*_key.pub")})
	h.tab("a", to(startServer(t, passwordLogin(), 0, key))).see("password: ")
	if len(h.m.Servers()) != 0 {
		t.Fatal("this computer does not have to be saved")
	}
	// Something else on this computer is a server like any other
	h.tab("a", to(startServer(t, passwordLogin(), 0))).get("hostkey")
	if h.m.isOwnKey("192.168.0.9", key.PublicKey()) {
		t.Fatal("own key accepted for another computer")
	}
}

func TestOldAlgorithms(t *testing.T) {
	t.Parallel()
	config := passwordLogin()
	config.KeyExchanges = []string{ssh.InsecureKeyExchangeDH14SHA1}
	config.Ciphers = []string{ssh.InsecureCipherAES128CBC}
	s, h := startServer(t, config, 0, newKey(t, "rsa")), newHost(t, Options{})
	if end := h.tab("a", to(s)).get("error"); end.Reason != "old_algorithms" {
		t.Fatalf("%+v", end)
	}
	first := to(s)
	first.OldAlgorithms = true
	p := h.tab("a", first)
	p.get("hostkey")
	p.send(Message{Type: "hostkey", Accept: true})
	p.see("password: ")

	// It is saved with the server and can be switched off there
	h.tab("a", to(s)).see("password: ")
	address := addressOf("127.0.0.1", s.port)
	if err := h.m.SetOldAlgorithms(address, false); err != nil {
		t.Fatal(err)
	}
	if end := h.tab("a", to(s)).get("error"); end.Reason != "old_algorithms" {
		t.Fatalf("%+v", end)
	}
	if err := h.m.SetOldAlgorithms("nowhere:22", true); !errors.Is(err, ErrUnknownServer) {
		t.Fatal(err)
	}
}

func TestLoginWithKeyOfDezkvmd(t *testing.T) {
	t.Parallel()
	h := newHost(t, Options{})
	own, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(h.m.PublicKey("dezkvm-rack")))
	if err != nil || comment != "dezkvm-rack" {
		t.Fatal(comment, err)
	}
	s := startServer(t, &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if bytes.Equal(key.Marshal(), own.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("unknown key")
	}}, 0)
	p := h.tab("a", to(s))
	p.get("hostkey")
	p.send(Message{Type: "hostkey", Accept: true})
	p.see("welcome")

	// The key pair stays the same after a restart
	again, err := New(Options{DB: h.m.opt.DB, Allowed: h.m.opt.Allowed})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.PublicKey("") != h.m.PublicKey("") {
		t.Fatal("another key after a restart")
	}
	if len(again.Servers()) != 1 {
		t.Fatal("the known server is gone after a restart")
	}
}

func TestOneTimeCode(t *testing.T) {
	t.Parallel()
	s := startServer(t, &ssh.ServerConfig{KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		answers, err := ask("", "Two\x1b[31m steps", []string{"Password: ", "Code: "}, []bool{false, true})
		if err != nil || len(answers) != 2 || answers[0] != testPassword || answers[1] != "123456" {
			return nil, errors.New("wrong")
		}
		return nil, nil
	}}, 0)
	p := newHost(t, Options{}).tab("a", to(s))
	p.get("hostkey")
	p.send(Message{Type: "hostkey", Accept: true})
	p.see("Password: ")
	p.typeKeys(testPassword + "\r")
	p.see("Code: ")
	p.typeKeys("12345\x15123456\r")
	p.see("welcome")
	if !strings.Contains(p.screen(), "123456") || strings.Contains(p.screen(), testPassword) {
		t.Fatalf("%q", p.screen())
	}
	if strings.Contains(p.screen(), "\x1b") {
		t.Fatal("a server can control the terminal before the login")
	}
}

func TestLoginFailsAndIsCancelled(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	h.login(s)
	p := h.tab("a", to(s))
	p.see("password: ")
	p.typeKeys("a\rb\rc\r")
	if end := p.get("error"); !strings.Contains(end.Error, "did not accept the login of toby") {
		t.Fatalf("%+v", end)
	}
	p = h.tab("a", to(s))
	p.see("password: ")
	p.typeKeys("abc\x03")
	if end := p.get("exit"); end.Code != nil {
		t.Fatalf("%+v", end)
	}
}

// A reload shows what was there before, and the shell does not notice it.
func TestReload(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	p := h.login(s)
	id := p.get("open").Session
	p.typeKeys("before\r")
	p.see("you said before")
	p.conn.Close()
	eventually(t, "the page is gone", func() bool {
		list := h.m.all()
		if len(list) != 1 {
			return false
		}
		list[0].mu.Lock()
		defer list[0].mu.Unlock()
		return list[0].page == nil
	})
	p = h.tab("a", Message{Type: "resume", Session: id, Cols: 90, Rows: 20})
	p.see("you said before")
	if again := p.get("open"); again.Session != id || again.Bytes != int64(strings.Index(p.screen(), "before\r\n$ ")+len("before\r\n$ ")) {
		t.Fatalf("%+v for %q", again, p.screen())
	}
	p.get("ready")
	eventually(t, "the size of the new page", func() bool { return s.lastSize() == "90x20" })
	p.typeKeys("after\r")
	p.see("you said after")

	// Another page takes the session over, another login does not get it
	second := h.tab("a", Message{Type: "resume", Session: id})
	second.see("you said after")
	p.waitClosed(closeTaken)
	second.typeKeys("still\r")
	second.see("you said still")
	if end := h.tab("b", Message{Type: "resume", Session: id}).get("error"); end.Reason != "gone" {
		t.Fatalf("%+v", end)
	}
	second.send(Message{Type: "close"})
	eventually(t, "the connection ends", func() bool { return s.open.Load() == 0 && len(h.m.all()) == 0 })
}

// The questions on the way to the shell survive a reload too.
func TestReloadDuringLogin(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	p := h.tab("a", to(s))
	p.get("hostkey")
	id := p.get("open").Session
	p.conn.Close()
	p = h.tab("a", Message{Type: "resume", Session: id})
	p.get("hostkey")
	p.send(Message{Type: "hostkey", Accept: true})
	p.see("password: ")
	p = h.tab("a", Message{Type: "resume", Session: id})
	p.see("password: ")
	p.typeKeys(testPassword + "\r")
	p.see("welcome")
}

func TestPageDoesNotComeBack(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{PageWait: 50 * time.Millisecond})
	p := h.login(s)
	p.conn.Close()
	eventually(t, "the connection ends", func() bool { return s.open.Load() == 0 && len(h.m.all()) == 0 })

	// If the shell ends meanwhile, the session is not kept for ever either
	p = h.tab("a", to(s))
	p.see("password: ")
	p.typeKeys(testPassword + "\rexit 0\r")
	p.conn.Close()
	eventually(t, "the session is gone", func() bool { return len(h.m.all()) == 0 })
}

func TestLogoutEndsAllSessions(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	p := h.login(s)
	waiting := h.tab("a", to(s))
	waiting.see("password: ")
	reloading := h.tab("a", to(s))
	reloading.see("password: ")
	reloading.conn.Close()
	h.allowed.Store(false)
	for _, tab := range []*tab{p, waiting} {
		if end := tab.get("error"); !strings.Contains(end.Error, "login has ended") {
			t.Fatalf("%+v", end)
		}
	}
	eventually(t, "all connections end", func() bool { return s.open.Load() == 0 && len(h.m.all()) == 0 })
}

func TestLimitAndBadAddresses(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	tabs := []*tab{}
	for range MaxSessions {
		p := h.tab("a", to(s))
		p.get("open")
		tabs = append(tabs, p)
	}
	if end := h.tab("a", to(s)).get("error"); !strings.Contains(end.Error, "8 terminals") {
		t.Fatalf("%+v", end)
	}
	tabs[0].send(Message{Type: "close"})
	eventually(t, "room for another one", func() bool { return len(h.m.all()) < MaxSessions })
	h.tab("a", to(s)).get("hostkey")

	for _, bad := range []Message{
		{Type: "open", Host: "", Port: 22, User: "a"},
		{Type: "open", Host: "-oProxyCommand=x", Port: 22, User: "a"},
		{Type: "open", Host: "a b", Port: 22, User: "a"},
		{Type: "open", Host: "a", Port: 0, User: "a"},
		{Type: "open", Host: "a", Port: 22, User: ""},
		{Type: "open", Host: "a", Port: 22, User: "a\nb"},
		{Type: "resume", Session: "x"},
		{Type: "what"},
	} {
		h.tab("a", bad).get("error")
	}
	for in, out := range map[string]string{" NAS.local ": "nas.local", "[FE80::1%eth0]": "fe80::1%eth0", "::1": "::1", "10.0.0.1": "10.0.0.1"} {
		if got, err := cleanHost(in); got != out || err != nil {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

func TestNoSSHServer(t *testing.T) {
	t.Parallel()
	web := httptest.NewServer(http.NotFoundHandler())
	defer web.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	h := newHost(t, Options{})
	open := Message{Type: "open", Host: "127.0.0.1", User: "a", Port: web.Listener.Addr().(*net.TCPAddr).Port}
	if end := h.tab("a", open).get("error"); !strings.Contains(end.Error, "no SSH server on port") {
		t.Fatalf("%+v", end)
	}
	open.Port = free
	if end := h.tab("a", open).get("error"); !strings.Contains(end.Error, "accept connections") && !strings.Contains(end.Error, "reached") {
		t.Fatalf("%+v", end)
	}
}

func TestLostConnection(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	p := h.login(s)
	p.typeKeys("drop\r")
	if end := p.get("exit"); end.Code != nil {
		t.Fatalf("%+v", end)
	}
}

// A lot of output arrives complete, and a page that does not keep up stops
// the server instead of filling the memory.
func TestMuchOutput(t *testing.T) {
	t.Parallel()
	const lines, size = 100000, 100000 * 14
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	p := h.login(s)
	before := p.received.Load()
	p.typeKeys(fmt.Sprintf("lines %d\r", lines))
	p.see(fmt.Sprintf("line %07d\r\n$ ", lines))
	text := p.screen()[before:]
	if len(text) != size+2 {
		t.Fatalf("%d bytes, want %d", len(text), size+2)
	}
	for i, line := range strings.Split(strings.TrimSuffix(text, "$ "), "\r\n")[:lines] {
		if line != fmt.Sprintf("line %07d", i+1) {
			t.Fatalf("line %d is %q", i+1, line)
		}
	}

	slow := h.newTab("a", to(s), true)
	slow.see("password: ")
	slow.typeKeys(testPassword + "\r")
	slow.see("$ ")
	slow.typeKeys(fmt.Sprintf("lines %d\r", 10*lines))
	eventually(t, "the output stops", func() bool {
		seen := slow.received.Load()
		time.Sleep(150 * time.Millisecond)
		return seen > pageWindow/2 && slow.received.Load() == seen
	})
	if got := slow.received.Load(); got > pageWindow+chunkSize {
		t.Fatalf("%d bytes without an answer", got)
	}
	session := h.m.sessions[slow.get("open").Session]
	session.mu.Lock()
	if kept := len(session.output); kept > 2*keepOutput+chunkSize {
		t.Errorf("%d bytes kept", kept)
	}
	session.mu.Unlock()
	// Ctrl+C and closing still work, although the server waits
	slow.send(Message{Type: "drawn", Bytes: slow.received.Load()})
	eventually(t, "more output", func() bool { return slow.received.Load() > pageWindow+chunkSize })
	slow.send(Message{Type: "close"})
	eventually(t, "the session ends", func() bool { return len(h.m.all()) == 1 })
}

// After a reload in the middle of a lot of output, the page starts with a
// whole line.
func TestReloadAfterMuchOutput(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	p := h.login(s)
	p.typeKeys("lines 60000\r")
	p.see("line 0060000\r\n$ ")
	p = h.tab("a", Message{Type: "resume", Session: p.get("open").Session})
	p.see("line 0060000\r\n$ ")
	if !strings.HasPrefix(p.screen(), "line 00") || len(p.screen()) > 2*keepOutput+chunkSize {
		t.Fatalf("starts with %q, %d bytes", p.screen()[:20], len(p.screen()))
	}
}

func TestLargePaste(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	p := h.login(s)
	text := strings.Repeat("0123456789abcdef", 64<<10) // 1 MB
	for part := range strings.SplitSeq(text, "never") {
		for len(part) > 0 {
			n := min(len(part), chunkSize)
			p.typeKeys(part[:n])
			part = part[n:]
		}
	}
	eventually(t, "everything arrives", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return strings.HasSuffix(s.typed.String(), text)
	})
}

func TestBackup(t *testing.T) {
	t.Parallel()
	s, h := startServer(t, passwordLogin(), 0), newHost(t, Options{})
	h.login(s)
	all, err := h.m.opt.DB.Export([]string{ServerBucket})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckBackup(all[ServerBucket]); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"a:22": `{"host":"b","port":22,"key":"x"}`,
		"b:22": `{"host":"b","port":22,"key":"x"}`,
		"c:22": `"text"`,
	} {
		if CheckBackup(map[string]json.RawMessage{name: json.RawMessage(bad)}) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if err := h.m.opt.DB.Import(db.Contents{ServerBucket: {}}); err != nil {
		t.Fatal(err)
	}
	if err := h.m.Reload(); err != nil || len(h.m.Servers()) != 0 {
		t.Fatal(err, h.m.Servers())
	}
}

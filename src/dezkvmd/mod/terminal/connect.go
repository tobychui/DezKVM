package terminal

/*
	connect.go - from the address of a server to a running shell

	  dial, agree on algorithms, compare the key of the server with the saved
	  one, log in, start the shell

	The user answers questions on the way in the terminal itself. Passwords
	and codes go straight to the server, dezkvmd never stores them.
*/

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

const (
	dialTime      = 10 * time.Second
	handshakeTime = 15 * time.Second // until the server has shown its key
	loginTries    = 3
	maxLineLength = 1024

	terminalType  = "xterm-256color"
	clientVersion = "SSH-2.0-DezKVM"
)

var (
	errCancelled   = errors.New("cancelled")
	errRefusedKey  = errors.New("the identity of the server was not confirmed")
	errKeyChanged  = errors.New("the key of the server has changed")
	errNoSSHServer = errors.New("no SSH server")
)

// clientConfig offers only algorithms without known weaknesses, unless old is
// set. A server with several keys has to show the one that is known, a new one
// prefers Ed25519 like other SSH programs do.
func clientConfig(user string, old bool, known ssh.PublicKey) *ssh.ClientConfig {
	algorithms := ssh.SupportedAlgorithms()
	if old {
		weak := ssh.InsecureAlgorithms()
		algorithms.KeyExchanges = append(algorithms.KeyExchanges, weak.KeyExchanges...)
		algorithms.Ciphers = append(algorithms.Ciphers, weak.Ciphers...)
		algorithms.MACs = append(algorithms.MACs, weak.MACs...)
		algorithms.HostKeys = append(algorithms.HostKeys, weak.HostKeys...)
	}
	first := ssh.KeyAlgoED25519
	if known != nil {
		first = known.Type()
	}
	var hostKeys, others []string
	for _, name := range algorithms.HostKeys {
		switch {
		case strings.Contains(name, "-cert-"): // there is no authority to check certificates with
		case keyType(name) == first:
			hostKeys = append(hostKeys, name)
		default:
			others = append(others, name)
		}
	}
	return &ssh.ClientConfig{
		Config:            ssh.Config{KeyExchanges: algorithms.KeyExchanges, Ciphers: algorithms.Ciphers, MACs: algorithms.MACs},
		User:              user,
		ClientVersion:     clientVersion,
		HostKeyAlgorithms: append(hostKeys, others...),
	}
}

// keyType returns the type of key that a signature algorithm uses.
func keyType(algorithm string) string {
	if algorithm == ssh.KeyAlgoRSASHA256 || algorithm == ssh.KeyAlgoRSASHA512 {
		return ssh.KeyAlgoRSA
	}
	return algorithm
}

// connect does everything until the shell has ended. What it returns is the
// last message for the page.
func (s *session) connect() Message {
	server, isKnown := s.m.server(s.address)
	var known ssh.PublicKey
	if isKnown {
		known, _ = server.publicKey()
	}
	old := s.old || server.OldAlgorithms

	s.print("Connecting to " + s.host + "…\n")
	dialer := net.Dialer{Timeout: dialTime}
	conn, err := dialer.DialContext(s.ctx, "tcp", s.address)
	if err != nil {
		return s.explain(err, old)
	}
	defer conn.Close()
	defer context.AfterFunc(s.ctx, func() { conn.Close() })()

	config := clientConfig(s.user, old, known)
	config.BannerCallback = func(text string) error {
		s.print(text)
		return nil
	}
	config.Auth = []ssh.AuthMethod{
		ssh.PublicKeys(s.m.key),
		ssh.RetryableAuthMethod(ssh.KeyboardInteractive(s.answerQuestions), loginTries),
		ssh.RetryableAuthMethod(ssh.PasswordCallback(s.passwordPrompt()), loginTries),
	}
	var shown ssh.PublicKey
	var refused error
	config.HostKeyCallback = func(_ string, _ net.Addr, key ssh.PublicKey) error {
		_ = conn.SetDeadline(time.Time{})
		shown = key
		refused = s.checkKey(server, known, key)
		return refused
	}
	_ = conn.SetDeadline(time.Now().Add(handshakeTime))
	sshConn, channels, requests, err := ssh.NewClientConn(conn, s.address, config)
	switch {
	case errors.Is(refused, errKeyChanged):
		return Message{Type: "error", Reason: "key_changed", KeyType: shown.Type(), Fingerprint: ssh.FingerprintSHA256(shown),
			KnownFingerprint: ssh.FingerprintSHA256(known), Error: "The identity of " + s.host + " has changed. " +
				"Either the computer was set up again, or another computer pretends to be it. " +
				"If you know the reason, forget the server in the host settings and connect again."}
	case refused != nil:
		return s.explain(refused, old)
	case err != nil && shown == nil && !isNegotiation(err) && s.ctx.Err() == nil:
		return s.explain(errNoSSHServer, old)
	case err != nil:
		return s.explain(err, old)
	}
	client := ssh.NewClient(sshConn, channels, requests)
	defer client.Close()
	if err := s.m.loggedIn(s.address, s.user); err != nil {
		s.m.logf("Terminal: saving %s failed: %v", s.address, err)
	}
	if s.m.opt.Note != nil {
		s.m.opt.Note(s.who, "Opened a terminal on "+s.host+" as "+s.user)
	}
	return s.shell(client)
}

// checkKey compares the key that the server shows with the known one, and
// asks the user about a server that is not known yet.
func (s *session) checkKey(server Server, known, key ssh.PublicKey) error {
	if known != nil && bytes.Equal(known.Marshal(), key.Marshal()) {
		return nil
	}
	if s.m.isOwnKey(s.host, key) {
		return nil // dezkvmd talks to the computer it runs on
	}
	if known != nil {
		return errKeyChanged
	}
	ok, err := s.ask(Message{Type: "hostkey", KeyType: key.Type(), Fingerprint: ssh.FingerprintSHA256(key)})
	if err != nil {
		return err
	}
	if !ok {
		return errRefusedKey
	}
	return s.m.saveServer(Server{
		Host: s.host, Port: s.port, User: s.user, OldAlgorithms: s.old, Added: time.Now().UTC().Truncate(time.Second),
		Key: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))),
	})
}

// isOwnKey tells whether key belongs to the SSH server of this computer. Its
// public keys can be read here, so nobody has to compare a fingerprint.
func (m *Manager) isOwnKey(host string, key ssh.PublicKey) bool {
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return false
	}
	files, _ := filepath.Glob(m.opt.OwnKeys)
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		own, _, _, _, err := ssh.ParseAuthorizedKey(text)
		if err == nil && bytes.Equal(own.Marshal(), key.Marshal()) {
			return true
		}
	}
	return false
}

func (m *Manager) loggedIn(address, user string) error {
	server, known := m.server(address)
	if !known {
		return nil // this computer itself
	}
	server.User = user
	return m.saveServer(server)
}

/* ---- Login ---- */

func (s *session) passwordPrompt() func() (string, error) {
	tries := 0
	return func() (string, error) {
		if tries++; tries > 1 {
			s.print("Wrong password, please try again.\n")
		}
		return s.readLine(s.user+"@"+s.host+"'s password: ", false)
	}
}

// answerQuestions lets the user answer what the server asks, such as a
// password followed by a one-time code.
func (s *session) answerQuestions(name, instruction string, questions []string, echo []bool) ([]string, error) {
	for _, text := range []string{name, instruction} {
		if text = strings.TrimSpace(text); text != "" {
			s.print(text + "\n")
		}
	}
	answers := make([]string, len(questions))
	for i, question := range questions {
		answer, err := s.readLine(question, echo[i])
		if err != nil {
			return nil, err
		}
		answers[i] = answer
	}
	return answers, nil
}

// readLine reads what the user types until Enter. Without echo nothing of it
// is shown.
func (s *session) readLine(prompt string, echo bool) (string, error) {
	s.print(prompt)
	var line, sequence []byte
	for {
		keys, err := s.readKeys()
		if err != nil {
			return "", err
		}
		for i, key := range keys {
			if len(sequence) > 0 { // arrow keys and the like, until their last byte
				sequence = append(sequence, key)
				first := len(sequence) == 2 && (key == '[' || key == 'O')
				if !first && key >= 0x40 && key <= 0x7e || len(sequence) > 16 {
					sequence = nil
				}
				continue
			}
			switch {
			case key == 0x1b:
				sequence = []byte{key}
			case key == '\r' || key == '\n':
				s.print("\n")
				s.unreadKeys(keys[i+1:])
				return string(line), nil
			case key == 0x03 || key == 0x04: // Ctrl+C, Ctrl+D
				s.print("\n")
				s.cancel(errCancelled)
				return "", errCancelled
			case key == 0x7f || key == 0x08:
				if len(line) > 0 {
					_, size := utf8.DecodeLastRune(line)
					line = line[:len(line)-size]
					if echo {
						s.printRaw("\b \b")
					}
				}
			case key == 0x15: // Ctrl+U
				if echo {
					s.printRaw(strings.Repeat("\b \b", utf8.RuneCount(line)))
				}
				line = nil
			case key >= 0x20 && len(line) < maxLineLength:
				line = append(line, key)
				if echo {
					s.printRaw(string([]byte{key}))
				}
			}
		}
	}
}

// print shows a text of dezkvmd or of a server that is not logged in to yet.
// It cannot control the terminal.
func (s *session) print(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return -1
	}, text)
	s.printRaw(strings.ReplaceAll(text, "\n", "\r\n"))
}

func (s *session) printRaw(text string) { _, _ = s.Write([]byte(text)) }

/* ---- Shell ---- */

func (s *session) shell(client *ssh.Client) Message {
	shell, err := client.NewSession()
	if err != nil {
		return s.explain(err, false)
	}
	defer shell.Close()
	shell.Stdout, shell.Stderr = s, s
	stdin, err := shell.StdinPipe()
	if err != nil {
		return s.explain(err, false)
	}
	cols, rows := s.size()
	if err := shell.RequestPty(terminalType, rows, cols, ssh.TerminalModes{}); err != nil {
		return Message{Type: "error", Error: s.host + " does not offer a terminal."}
	}
	if err := shell.Shell(); err != nil {
		return Message{Type: "error", Error: s.host + " did not start a shell."}
	}
	s.started(cols, rows, func(cols, rows int) { _ = shell.WindowChange(rows, cols) })
	go func() {
		for {
			keys, err := s.readKeys()
			if err != nil {
				return
			}
			if _, err := stdin.Write(keys); err != nil {
				return
			}
		}
	}()

	err = shell.Wait()
	var exit *ssh.ExitError
	switch {
	case s.ctx.Err() != nil:
		return s.explain(err, false)
	case err == nil:
		return Message{Type: "exit", Code: new(int)}
	case errors.As(err, &exit):
		code := exit.ExitStatus()
		return Message{Type: "exit", Code: &code}
	}
	return Message{Type: "exit"} // the server closed the connection, or it was lost
}

/* ---- Errors ---- */

func isNegotiation(err error) bool {
	var negotiation *ssh.AlgorithmNegotiationError
	return errors.As(err, &negotiation)
}

// explain says in a sentence why there is no terminal.
func (s *session) explain(err error, old bool) Message {
	m := Message{Type: "error"}
	if cause := context.Cause(s.ctx); cause != nil {
		if errors.Is(cause, errCancelled) {
			return Message{Type: "exit"}
		}
		m.Error = sentence(cause)
		return m
	}
	var name *net.DNSError
	var timeout net.Error
	switch {
	case errors.Is(err, errNoSSHServer):
		m.Error = fmt.Sprintf("There is no SSH server on port %d of %s.", s.port, s.host)
	case errors.As(err, &name):
		m.Error = "There is no computer with the name " + s.host + "."
	case errors.Is(err, syscall.ECONNREFUSED):
		m.Error = fmt.Sprintf("%s does not accept connections on port %d. Is an SSH server running there?", s.host, s.port)
	case errors.As(err, &timeout) && timeout.Timeout():
		m.Error = s.host + " does not answer."
	case isNegotiation(err) && !old:
		m.Reason = "old_algorithms"
		m.Error = s.host + " only offers outdated algorithms, which others in the network may be able to break."
	case isNegotiation(err):
		m.Error = s.host + " and DezKVM have no algorithm in common."
	case strings.Contains(err.Error(), "unable to authenticate"), strings.Contains(err.Error(), "authentication failures"):
		m.Error = s.host + " did not accept the login of " + s.user + "."
	case errors.Is(err, errRefusedKey):
		m.Error = sentence(err)
	default:
		var network *net.OpError
		if errors.As(err, &network) && network.Op == "dial" {
			m.Error = s.host + " cannot be reached."
		} else {
			m.Error = s.host + " ended the connection."
		}
	}
	return m
}

func sentence(err error) string {
	text := err.Error()
	return strings.ToUpper(text[:1]) + text[1:] + "."
}

package terminal

/*
	servers.go - what is stored for the terminal: the SSH servers whose
	identity was confirmed, and the key pair of dezkvmd
*/

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

const (
	// ServerBucket holds the known servers. It is part of a settings backup.
	ServerBucket = "ssh_servers"

	// keyBucket holds the key pair of dezkvmd. It never goes into a backup:
	// whoever has it can log in to the servers that know it.
	keyBucket = "ssh_key"
	keyName   = "private"

	maxUserLength = 64
)

// Server is an SSH server whose identity a user has confirmed.
type Server struct {
	Host          string    `json:"host"`
	Port          int       `json:"port"`
	User          string    `json:"user"`                     // who logged in last
	Key           string    `json:"key"`                      // public key of the server, as in known_hosts
	OldAlgorithms bool      `json:"old_algorithms,omitempty"` // allow outdated algorithms, for old network gear
	Added         time.Time `json:"added"`
}

// ServerView is what the page shows of a known server.
type ServerView struct {
	Address       string    `json:"address"` // host:port, names the server in the API
	Host          string    `json:"host"`
	Port          int       `json:"port"`
	User          string    `json:"user"`
	KeyType       string    `json:"key_type"`
	Fingerprint   string    `json:"fingerprint"`
	OldAlgorithms bool      `json:"old_algorithms"`
	Added         time.Time `json:"added"`
}

func addressOf(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func (s Server) publicKey() (ssh.PublicKey, error) {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(s.Key))
	return key, err
}

func (s Server) check() error {
	if host, err := cleanHost(s.Host); err != nil || host != s.Host {
		return errors.New("unusable name of an SSH server")
	}
	if s.Port < 1 || s.Port > 65535 {
		return errors.New("unusable port of an SSH server")
	}
	if _, err := s.publicKey(); err != nil {
		return errors.New("unusable key of an SSH server")
	}
	return nil
}

var hostPattern = regexp.MustCompile(`^[0-9a-z_][0-9a-z._-]{0,252}$`)

// cleanHost brings a host name or IP address into the form it is stored in.
func cleanHost(host string) (string, error) {
	host = strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if address, zone, _ := strings.Cut(host, "%"); net.ParseIP(address) != nil && len(zone) < 32 {
		return host, nil
	}
	if !hostPattern.MatchString(host) {
		return "", errors.New("enter the name or the IP address of the computer")
	}
	return host, nil
}

func checkUser(user string) error {
	if user == "" || len(user) > maxUserLength || strings.ContainsFunc(user, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return errors.New("enter the user name for the other computer")
	}
	return nil
}

// CheckBackup reports whether the known servers of a backup can be used.
func CheckBackup(values map[string]json.RawMessage) error {
	for name, raw := range values {
		var s Server
		if err := json.Unmarshal(raw, &s); err != nil || s.check() != nil || addressOf(s.Host, s.Port) != name {
			return fmt.Errorf("the backup has an unusable SSH server %q", name)
		}
	}
	return nil
}

// Reload reads the known servers again, after a backup was restored.
func (m *Manager) Reload() error {
	servers := map[string]Server{}
	err := m.opt.DB.Each(ServerBucket, func(name string, value json.RawMessage) error {
		var s Server
		if err := json.Unmarshal(value, &s); err != nil {
			return fmt.Errorf("SSH server %s: %w", name, err)
		}
		servers[name] = s
		return nil
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.servers = servers
	m.mu.Unlock()
	return nil
}

// Servers returns the known servers, sorted by address.
func (m *Manager) Servers() []ServerView {
	m.mu.Lock()
	defer m.mu.Unlock()
	views := []ServerView{}
	for address, s := range m.servers {
		view := ServerView{Address: address, Host: s.Host, Port: s.Port, User: s.User, OldAlgorithms: s.OldAlgorithms, Added: s.Added}
		if key, err := s.publicKey(); err == nil {
			view.KeyType, view.Fingerprint = key.Type(), ssh.FingerprintSHA256(key)
		}
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Address < views[j].Address })
	return views
}

func (m *Manager) server(address string) (Server, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, known := m.servers[address]
	return s, known
}

func (m *Manager) saveServer(s Server) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	address := addressOf(s.Host, s.Port)
	if m.servers[address] == s {
		return nil // nothing changed, spare the SD card
	}
	if err := m.opt.DB.Put(ServerBucket, address, s); err != nil {
		return err
	}
	m.servers[address] = s
	return nil
}

// ErrUnknownServer is returned for an address that is not among the servers.
var ErrUnknownServer = errors.New("this server is not saved")

// SetOldAlgorithms switches outdated algorithms for a known server.
func (m *Manager) SetOldAlgorithms(address string, on bool) error {
	s, known := m.server(address)
	if !known {
		return ErrUnknownServer
	}
	s.OldAlgorithms = on
	return m.saveServer(s)
}

// ForgetServer removes a server. The next connection asks for its identity
// again.
func (m *Manager) ForgetServer(address string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, known := m.servers[address]; !known {
		return ErrUnknownServer
	}
	if err := m.opt.DB.Delete(ServerBucket, address); err != nil {
		return err
	}
	delete(m.servers, address)
	return nil
}

// loadKey reads the key pair of dezkvmd, and makes it on the first start.
func (m *Manager) loadKey() error {
	var text string
	found, err := m.opt.DB.Get(keyBucket, keyName, &text)
	if err != nil {
		return err
	}
	if !found {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		block, err := ssh.MarshalPrivateKey(private, "dezkvm")
		if err != nil {
			return err
		}
		text = string(pem.EncodeToMemory(block))
		if err := m.opt.DB.Put(keyBucket, keyName, text); err != nil {
			return err
		}
	}
	m.key, err = ssh.ParsePrivateKey([]byte(text))
	if err != nil {
		return fmt.Errorf("SSH key of dezkvmd: %w", err)
	}
	return nil
}

// PublicKey returns the public half of dezkvmd's key pair, as one line for
// the file authorized_keys of a server.
func (m *Manager) PublicKey(comment string) string {
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(m.key.PublicKey())))
	return strings.TrimSpace(line + " " + comment)
}

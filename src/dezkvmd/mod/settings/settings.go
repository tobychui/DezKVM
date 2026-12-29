package settings

/*
	settings - host settings and what dezkvmd remembers of each port unit

	Everything is read from the settings file once and kept in memory. Every
	change is written before it takes effect.
*/

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/google/uuid"
	"imuslab.com/dezkvm/dezkvmd/mod/db"
	"imuslab.com/dezkvm/dezkvmd/mod/wol"
)

const (
	hostBucket = "host"
	hostKey    = "settings"
	portBucket = "ports"

	// DefaultPort is where the web page is served unless changed.
	DefaultPort = 9000

	maxNameLength = 48
)

// Host holds the settings of the whole host.
type Host struct {
	Name         string `json:"name"`          // shown in the page, the system's host name unless changed
	Port         int    `json:"port"`          // port of the page
	NodeID       string `json:"node_id"`       // random identity of this host
	ReverseProxy string `json:"reverse_proxy"` // see ParseProxies, empty without one
	STUNServer   string `json:"stun_server"`   // host:port, finds a way for WebRTC through NAT; empty for none
	PageTheme    string `json:"page_theme"`    // overview and login
	ViewerTheme  string `json:"viewer_theme"`  // the page with the remote screen
}

// Themes of the page.
const (
	ThemeLight = "light"
	ThemeDark  = "dark"
	ThemeAuto  = "auto" // like the device the browser runs on
)

// Which side gets the USB drive when dezkvmd starts.
const (
	DriveKeep     = ""         // leave it where it is
	DriveKVM      = "kvm"      // take it to dezkvmd
	DriveComputer = "computer" // give it to the remote computer
)

// Port is what is remembered of a port unit while it is unplugged.
type Port struct {
	Name         string          `json:"name"`
	Preferences  json.RawMessage `json:"preferences,omitempty"` // owned by mod/dezkvm
	LastPath     string          `json:"last_path,omitempty"`   // USB position, finds a unit whose AUX chip does not answer
	HasDrive     bool            `json:"has_drive,omitempty"`   // a USB drive was seen in this unit before
	DriveOnStart string          `json:"drive_on_start,omitempty"`
	WakeMAC      string          `json:"wake_mac,omitempty"`      // network card of the computer, for Wake-on-LAN
	NotConnected []string        `json:"not_connected,omitempty"` // some of Parts, which are not used then
	Video        VideoChoice     `json:"video,omitzero"`
}

// VideoChoice is how a port shows its picture, as far as somebody chose it.
// What is empty or 0 follows the defaults of the machine, see mod/machine.
type VideoChoice struct {
	Width       int    `json:"width,omitempty"` // with Height and FPS
	Height      int    `json:"height,omitempty"`
	FPS         int    `json:"fps,omitempty"`
	Stream      string `json:"stream,omitempty"`
	Encoder     string `json:"encoder,omitempty"`
	Variant     string `json:"variant,omitempty"`
	BitrateKbps int    `json:"bitrate_kbps,omitempty"`
}

// Store gives access to the settings.
type Store struct {
	db *db.DB

	mu    sync.Mutex
	host  Host
	ports map[string]Port
}

// New loads the settings, filling in the defaults of a new installation.
func New(d *db.DB) (*Store, error) {
	s := &Store{db: d}
	if err := s.Reload(); err != nil {
		return nil, err
	}
	return s, nil
}

// Reload reads everything again, after a backup was restored.
func (s *Store) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	host := defaultHost()
	if _, err := s.db.Get(hostBucket, hostKey, &host); err != nil {
		return fmt.Errorf("host settings: %w", err)
	}
	if host.NodeID == "" {
		host.NodeID = uuid.NewString()
		if err := s.db.Put(hostBucket, hostKey, host); err != nil {
			return err
		}
	}
	ports := map[string]Port{}
	err := s.db.Each(portBucket, func(key string, value json.RawMessage) error {
		var p Port
		if err := json.Unmarshal(value, &p); err != nil {
			return fmt.Errorf("settings of port %s: %w", key, err)
		}
		ports[key] = p
		return nil
	})
	if err != nil {
		return err
	}
	s.host, s.ports = host, ports
	return nil
}

func defaultHost() Host {
	return Host{Name: defaultHostName(), Port: DefaultPort, PageTheme: ThemeLight, ViewerTheme: ThemeDark}
}

// defaultHostName is used until someone picks a name.
func defaultHostName() string {
	name, err := os.Hostname()
	if err != nil || CheckName(name) != nil {
		return "DezKVM"
	}
	return name
}

// Host returns the host settings.
func (s *Store) Host() Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.host
}

// UpdateHost changes the host settings with fn. Nothing is changed if fn or
// the check of the result fails.
func (s *Store) UpdateHost(fn func(*Host)) (Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.host
	fn(&next)
	next.Name = strings.TrimSpace(next.Name)
	next.ReverseProxy = strings.TrimSpace(next.ReverseProxy)
	next.STUNServer = strings.TrimSpace(next.STUNServer)
	if err := CheckHost(next); err != nil {
		return s.host, err
	}
	if err := s.db.Put(hostBucket, hostKey, next); err != nil {
		return s.host, err
	}
	s.host = next
	return next, nil
}

// CheckHost reports why these host settings cannot be used.
func CheckHost(h Host) error {
	if err := CheckName(h.Name); err != nil {
		return err
	}
	if h.Port < 1 || h.Port > 65535 {
		return errors.New("the port must be between 1 and 65535")
	}
	if _, err := ParseProxies(h.ReverseProxy); err != nil {
		return err
	}
	if h.STUNServer != "" {
		host, port, err := net.SplitHostPort(h.STUNServer)
		if number, numberErr := strconv.ParseUint(port, 10, 16); err != nil || numberErr != nil || number == 0 || !hostPattern.MatchString(host) {
			return errors.New("the STUN server must look like stun.example.com:3478")
		}
	}
	for _, theme := range []string{h.PageTheme, h.ViewerTheme} {
		if theme != ThemeLight && theme != ThemeDark && theme != ThemeAuto {
			return errors.New("unknown theme")
		}
	}
	return nil
}

var hostPattern = regexp.MustCompile(`^[0-9A-Za-z:._-]+$`)

// ParseProxies reads the addresses of the reverse proxies in front of dezkvmd,
// such as "127.0.0.1" or "172.16.0.0/12, 192.168.0.4".
func ParseProxies(text string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' }) {
		network, err := netip.ParsePrefix(part)
		if address, addressErr := netip.ParseAddr(part); addressErr == nil {
			address = address.Unmap()
			network, err = netip.PrefixFrom(address, address.BitLen()), nil
		}
		if err != nil {
			return nil, fmt.Errorf("%q is not the IP address of a reverse proxy", part)
		}
		out = append(out, network.Masked())
	}
	return out, nil
}

// CheckName reports why name cannot be used for a host or a port.
func CheckName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("the name must not be empty")
	}
	if len([]rune(name)) > maxNameLength {
		return fmt.Errorf("the name can have at most %d characters", maxNameLength)
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return errors.New("the name contains characters that cannot be shown")
		}
	}
	return nil
}

// Port returns what is stored for a port unit.
func (s *Store) Port(id string) (Port, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.ports[id]
	return p, ok
}

// Ports returns all stored port units.
func (s *Store) Ports() map[string]Port {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Port, len(s.ports))
	for id, p := range s.ports {
		out[id] = p
	}
	return out
}

// UpdatePort changes the entry of a port unit with fn, creating it with the
// next free "KVM Port n" name if it is new.
func (s *Store) UpdatePort(id string, fn func(*Port)) (Port, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, known := s.ports[id]
	if !known {
		next.Name = s.freeNameLocked()
	}
	before, _ := json.Marshal(next)
	if fn != nil {
		fn(&next)
	}
	next.Name = strings.TrimSpace(next.Name)
	if err := CheckName(next.Name); err != nil {
		return s.ports[id], err
	}
	switch next.DriveOnStart {
	case DriveKeep, DriveKVM, DriveComputer:
	default:
		return s.ports[id], errors.New("unknown side for the USB drive")
	}
	if next.WakeMAC = strings.TrimSpace(next.WakeMAC); next.WakeMAC != "" {
		mac, err := wol.ParseMAC(next.WakeMAC)
		if err != nil {
			return s.ports[id], err
		}
		next.WakeMAC = mac
	}
	off, err := checkParts(next.NotConnected)
	if err != nil {
		return s.ports[id], err
	}
	next.NotConnected = off
	if after, _ := json.Marshal(next); known && string(after) == string(before) {
		return next, nil // nothing changed, spare the SD card
	}
	if err := s.db.Put(portBucket, id, next); err != nil {
		return s.ports[id], err
	}
	s.ports[id] = next
	return next, nil
}

// Parts of a port unit that can be switched off, because the computer has no
// cable for them.
const (
	Video    = "video"
	Keyboard = "keyboard" // and mouse
	Sound    = "sound"
	Drive    = "drive"
	Power    = "power" // buttons and lights on the front of the computer
)

var Parts = []string{Video, Keyboard, Sound, Drive, Power}

// checkParts returns the parts in the order of Parts, each only once.
func checkParts(names []string) (list []string, err error) {
	for _, name := range names {
		if !slices.Contains(Parts, name) {
			return nil, fmt.Errorf("there is no part %q, only %s", name, strings.Join(Parts, ", "))
		}
	}
	for _, part := range Parts {
		if slices.Contains(names, part) {
			list = append(list, part)
		}
	}
	return list, nil
}

// ForgetPort removes a port unit that is gone for good.
func (s *Store) ForgetPort(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.db.Delete(portBucket, id); err != nil {
		return err
	}
	delete(s.ports, id)
	return nil
}

func (s *Store) freeNameLocked() string {
	used := map[string]bool{}
	for _, p := range s.ports {
		used[p.Name] = true
	}
	for n := 1; ; n++ {
		if name := fmt.Sprintf("KVM Port %d", n); !used[name] {
			return name
		}
	}
}

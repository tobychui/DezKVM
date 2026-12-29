package settings

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/db"
)

func newStore(t *testing.T) (*Store, *db.DB) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "dezkvm.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	return s, d
}

func TestHostDefaultsAndLimits(t *testing.T) {
	s, d := newStore(t)
	if h := s.Host(); h.Port != DefaultPort || h.NodeID == "" || h.Name == "" {
		t.Fatalf("defaults: %+v", h)
	}
	for _, bad := range []func(*Host){
		func(h *Host) { h.Name = "  " },
		func(h *Host) { h.Name = "ok"; h.Port = 0 },
		func(h *Host) { h.Name = "ok"; h.Port = 70000 },
		func(h *Host) { h.Name = "a\nb" },
		func(h *Host) { h.Name = strings.Repeat("x", 100) },
		func(h *Host) { h.ReverseProxy = "my-proxy" },
		func(h *Host) { h.ReverseProxy = "10.0.0.0/99" },
		func(h *Host) { h.STUNServer = "stun.example.com" },
		func(h *Host) { h.STUNServer = "stun.example.com:0" },
		func(h *Host) { h.STUNServer = "a b:3478" },
		func(h *Host) { h.PageTheme = "pink" },
		func(h *Host) { h.ViewerTheme = "" },
	} {
		if _, err := s.UpdateHost(bad); err == nil {
			t.Errorf("bad settings accepted: %+v", s.Host())
		}
	}
	if s.Host().Port != DefaultPort {
		t.Fatal("a refused change took effect")
	}
	change := func(h *Host) {
		h.Name, h.Port = " Rack 1 ", 8443
		h.ReverseProxy, h.STUNServer = " 127.0.0.1", "[2001:db8::1]:3478"
		h.PageTheme, h.ViewerTheme = ThemeAuto, ThemeLight
	}
	if _, err := s.UpdateHost(change); err != nil {
		t.Fatal(err)
	}
	again, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	if again.Host() != s.Host() || again.Host().Name != "Rack 1" {
		t.Fatalf("not stored: %+v", again.Host())
	}
}

func TestPortNames(t *testing.T) {
	s, _ := newStore(t)
	a, _ := s.UpdatePort("a", nil)
	b, _ := s.UpdatePort("b", nil)
	if a.Name != "KVM Port 1" || b.Name != "KVM Port 2" {
		t.Fatalf("names %q %q", a.Name, b.Name)
	}
	if _, err := s.UpdatePort("a", func(p *Port) { p.Name = "Office PC" }); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.UpdatePort("c", nil); c.Name != "KVM Port 1" {
		t.Fatalf("free name not reused: %q", c.Name)
	}
	if _, err := s.UpdatePort("a", func(p *Port) { p.DriveOnStart = "moon" }); err == nil {
		t.Fatal("unknown drive side accepted")
	}
	if p, err := s.UpdatePort("a", func(p *Port) { p.WakeMAC = " 00-1a-2b-3c-4d-5e" }); err != nil || p.WakeMAC != "00:1A:2B:3C:4D:5E" {
		t.Fatalf("MAC address stored as %q: %v", p.WakeMAC, err)
	}
	if _, err := s.UpdatePort("a", func(p *Port) { p.WakeMAC = "00-1a" }); err == nil {
		t.Fatal("half a MAC address accepted")
	}
	if p, err := s.UpdatePort("a", func(p *Port) { p.WakeMAC = "" }); err != nil || p.WakeMAC != "" {
		t.Fatalf("MAC address not removed: %q %v", p.WakeMAC, err)
	}
	if p, err := s.UpdatePort("a", func(p *Port) { p.NotConnected = []string{Power, Drive, Power} }); err != nil || strings.Join(p.NotConnected, " ") != "drive power" {
		t.Fatalf("switched off: %q %v", p.NotConnected, err)
	}
	if _, err := s.UpdatePort("a", func(p *Port) { p.NotConnected = []string{"coffee"} }); err == nil {
		t.Fatal("an unknown part accepted")
	}
	if p, _ := s.Port("a"); len(p.NotConnected) != 2 {
		t.Fatalf("a mistake changed the settings: %q", p.NotConnected)
	}
}

func TestBackupRoundTrip(t *testing.T) {
	s, d := newStore(t)
	s.UpdateHost(func(h *Host) { h.Name = "Rack 1" })
	s.UpdatePort("a", func(p *Port) { p.Name = "Office PC" })
	d.Put("users", "u", map[string]string{"name": "x"})
	d.Put("logins", "secret", "x")

	var file bytes.Buffer
	if err := s.WriteBackup(&file, "users"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(file.String(), "logins") {
		t.Fatal("logins are in the backup")
	}

	s.UpdateHost(func(h *Host) { h.Name = "Changed" })
	s.ForgetPort("a")
	contents, err := ReadBackup(bytes.NewReader(file.Bytes()), []string{"later"}, "users")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Import(contents, "logins"); err != nil {
		t.Fatal(err)
	}
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if p, ok := s.Port("a"); !ok || p.Name != "Office PC" || s.Host().Name != "Rack 1" {
		t.Fatalf("not restored: %+v %+v", s.Host(), s.Ports())
	}
}

func TestReadBackupRefusesOtherFiles(t *testing.T) {
	for name, content := range map[string]string{
		"no JSON":        "hello",
		"other JSON":     `{"a":1}`,
		"newer version":  `{"format":"dezkvm-backup","version":9,"buckets":{}}`,
		"no users":       `{"format":"dezkvm-backup","version":1,"buckets":{"host":{"settings":{"name":"a","port":9000}},"ports":{}}}`,
		"impossible TCP": `{"format":"dezkvm-backup","version":1,"buckets":{"host":{"settings":{"name":"a","port":0}},"ports":{},"users":{}}}`,
	} {
		if _, err := ReadBackup(strings.NewReader(content), nil, "users"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseProxies(t *testing.T) {
	got, err := ParseProxies("127.0.0.1, ::ffff:10.0.0.2 172.16.5.5/12,fd00::/8")
	if err != nil {
		t.Fatal(err)
	}
	want := "[127.0.0.1/32 10.0.0.2/32 172.16.0.0/12 fd00::/8]"
	if fmt.Sprint(got) != want {
		t.Errorf("got %v, want %s", got, want)
	}
	if none, err := ParseProxies(""); err != nil || none != nil {
		t.Errorf("empty: %v %v", none, err)
	}
}

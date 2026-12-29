package wol

import (
	"bytes"
	"net"
	"testing"
	"time"
)

func TestParseMAC(t *testing.T) {
	for _, good := range []string{"00:1a:2B:3c:4D:5e", "00-1A-2B-3C-4D-5E", "001a.2b3c.4d5e", "001A2B3C4D5E", " 00:1A:2B:3C:4D:5E "} {
		if mac, err := ParseMAC(good); err != nil || mac != "00:1A:2B:3C:4D:5E" {
			t.Errorf("%q: %q %v", good, mac, err)
		}
	}
	for _, bad := range []string{"", "00:1A:2B:3C:4D", "00:1A:2B:3C:4D:5E:6F", "00:1A:2B:3C:4D:5G", "0x1A2B3C4D5E", "+01A2B3C4D5E", "00:00:00:00:00:00", "FF:FF:FF:FF:FF:FF", "01:00:5E:00:00:01", "192.168.0.10", "００1A2B3C4D5E"} {
		if mac, err := ParseMAC(bad); err == nil {
			t.Errorf("%q was read as %s", bad, mac)
		}
	}
}

func TestBroadcast(t *testing.T) {
	for network, want := range map[string]string{"192.168.0.15/24": "192.168.0.255", "10.1.2.3/20": "10.1.15.255", "10.0.0.1/8": "10.255.255.255",
		"192.168.0.1/32": "<nil>", "192.168.0.1/31": "<nil>", "fd00::1/64": "<nil>"} {
		ip, n, err := net.ParseCIDR(network)
		if err != nil {
			t.Fatal(err)
		}
		if got := broadcast(&net.IPNet{IP: ip, Mask: n.Mask}); got.String() != want {
			t.Errorf("%s: %s, not %s", network, got, want)
		}
	}
}

// The packets as another computer receives them
func TestSend(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	data, err := packet("00:1A:2B:3C:4D:5E")
	if err != nil {
		t.Fatal(err)
	}
	local := net.IPv4(127, 0, 0, 1)
	if err := send(data, network{local, local}, conn.LocalAddr().(*net.UDPAddr).Port); err != nil {
		t.Fatal(err)
	}
	mac := []byte{0x00, 0x1A, 0x2B, 0x3C, 0x4D, 0x5E}
	for range repeats {
		buf := make([]byte, 1500)
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		if n != 102 || !bytes.Equal(buf[:6], bytes.Repeat([]byte{0xFF}, 6)) || !bytes.Equal(buf[6:n], bytes.Repeat(mac, 16)) {
			t.Fatalf("wrong packet: % x", buf[:n])
		}
	}
}

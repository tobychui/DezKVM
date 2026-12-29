package wol

/*
	wol - Wake-on-LAN: wakes a computer through its network card

	A magic packet is six bytes FF and sixteen times the MAC address of the
	card. The sleeping computer has no IP address, so the packet goes to
	everybody on each network that this host is connected to.
*/

import (
	"bytes"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"time"
)

const (
	port = 9 // "discard", where such packets usually go
	// A lost packet is not noticed by anybody, so it is sent more than once
	repeats = 3
	pause   = 100 * time.Millisecond
)

// ParseMAC reads a MAC address in any of the usual notations and returns it
// as AA:BB:CC:DD:EE:FF.
func ParseMAC(text string) (string, error) {
	digits := strings.Map(func(r rune) rune {
		if strings.ContainsRune(":-. ", r) {
			return -1
		}
		return r
	}, text)
	mac, err := hex.DecodeString(digits)
	if err != nil || len(mac) != 6 {
		return "", errors.New("a MAC address has 12 digits from 0 to F, such as 00:1A:2B:3C:4D:5E")
	}
	if mac[0]&1 != 0 || bytes.Equal(mac, make([]byte, 6)) {
		return "", errors.New("this is not the MAC address of a network card")
	}
	return strings.ToUpper(net.HardwareAddr(mac).String()), nil
}

// packet builds the magic packet for a MAC address from ParseMAC.
func packet(mac string) ([]byte, error) {
	address, err := net.ParseMAC(mac)
	if err != nil {
		return nil, err
	}
	return append(bytes.Repeat([]byte{0xFF}, 6), bytes.Repeat(address, 16)...), nil
}

// broadcast returns the address of everybody on the network of an IPv4
// address, nil if there is none.
func broadcast(n *net.IPNet) net.IP {
	ip := n.IP.To4()
	ones, bits := n.Mask.Size()
	if ip == nil || bits != 32 || ones > 30 {
		return nil
	}
	out := make(net.IP, 4)
	for i := range out {
		out[i] = ip[i] | ^n.Mask[i]
	}
	return out
}

// network is one that this host is connected to.
type network struct{ own, everybody net.IP }

func networks() ([]network, error) {
	cards, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var list []network
	for _, card := range cards {
		if card.Flags&net.FlagUp == 0 || card.Flags&net.FlagBroadcast == 0 || card.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := card.Addrs()
		if err != nil {
			continue // it was unplugged just now
		}
		for _, a := range addresses {
			if n, ok := a.(*net.IPNet); ok {
				if everybody := broadcast(n); everybody != nil {
					list = append(list, network{n.IP.To4(), everybody})
				}
			}
		}
	}
	return list, nil
}

// Wake sends the magic packet for a MAC address from ParseMAC. Whether the
// computer wakes up cannot be known: it does not answer.
func Wake(mac string) error {
	data, err := packet(mac)
	if err != nil {
		return err
	}
	list, err := networks()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return errors.New("this host is not connected to a network")
	}
	var problems []error
	sent := false
	for _, n := range list {
		if err := send(data, n, port); err != nil {
			problems = append(problems, err)
			continue
		}
		sent = true
	}
	if !sent {
		return errors.Join(problems...)
	}
	return nil
}

func send(data []byte, n network, port int) error {
	// From its own address, or the system would choose the network
	conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: n.own}, &net.UDPAddr{IP: n.everybody, Port: port})
	if err != nil {
		return err
	}
	defer conn.Close()
	for i := range repeats {
		if i > 0 {
			time.Sleep(pause)
		}
		if _, err := conn.Write(data); err != nil {
			return err
		}
	}
	return nil
}

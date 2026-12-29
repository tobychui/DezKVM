// Package fakechip plays the CH9329 keyboard chip for tests. It answers like
// the real one and writes down what the remote computer would get.
package fakechip

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"imuslab.com/dezkvm/dezkvmd/mod/keymap"
)

// Chip is the other end of the serial port.
type Chip struct {
	// Delay is how long the chip takes for a command.
	Delay time.Duration
	// Fail makes the chip refuse the next reports, for testing.
	Fail int

	mu       sync.Mutex
	in       []byte
	out      chan []byte
	closed   chan struct{}
	once     sync.Once
	mods     uint8
	keys     [6]uint8
	text     strings.Builder
	log      []string
	buttons  uint8
	capsLock bool
	x, y     int
	reports  int

	// What the chip has stored, see settings.go
	stored         [50]byte
	names          [3]string
	baud           int // in use
	stubborn, dead bool
}

// New returns a chip that is connected to a computer and set up for DezKVM.
func New() *Chip {
	c := &Chip{out: make(chan []byte, 1024), closed: make(chan struct{})}
	c.stored = factory
	c.stored[0] = 2
	c.names = [3]string{"imuslab", "DezKVM"}
	c.SetBaud(115200)
	return c
}

func sum(b []byte) (s uint8) {
	for _, v := range b {
		s += v
	}
	return s
}

// Write takes commands: 57 AB 00 CMD LEN DATA SUM.
func (c *Chip) Write(p []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.in = append(c.in, p...)
	for len(c.in) >= 6 && len(c.in) >= 6+int(c.in[4]) {
		n := 6 + int(c.in[4])
		packet := c.in[:n]
		c.in = c.in[n:]
		if sum(packet[:n-1]) != packet[n-1] {
			panic(fmt.Sprintf("wrong checksum: % X", packet))
		}
		time.Sleep(c.Delay)
		answer := []byte{0x57, 0xAB, 0x00, packet[3] | 0x80, 1, 0}
		if packet[3] == 0x01 {
			answer = []byte{0x57, 0xAB, 0x00, 0x81, 8, 0x31, 1, 0, 0, 0, 0, 0, 0}
			if c.capsLock {
				answer[7] = 2
			}
		} else if c.Fail > 0 {
			c.Fail--
			answer[3], answer[5] = packet[3]|0xC0, 0xE6
		} else if data := c.settings(packet[3], packet[5:n-1]); data != nil {
			answer = append([]byte{0x57, 0xAB, 0x00, packet[3] | 0x80, byte(len(data))}, data...)
		} else {
			c.take(packet[3], packet[5:n-1])
		}
		c.out <- append(answer, sum(answer))
	}
	return len(p), nil
}

func (c *Chip) note(format string, v ...any) { c.log = append(c.log, fmt.Sprintf(format, v...)) }

func (c *Chip) take(cmd uint8, data []byte) {
	c.reports++
	switch cmd {
	case 0x02: // keyboard
		for _, k := range data[2:8] {
			if k == 0 || slices.Contains(c.keys[:], k) {
				continue
			}
			if k == 0x39 {
				c.capsLock = !c.capsLock
			}
			character := keymap.US.Character(keymap.Stroke{Modifiers: data[0], Key: k})
			if c.capsLock && unicode.IsUpper(character) {
				character = unicode.ToLower(character)
			} else if c.capsLock {
				character = unicode.ToUpper(character)
			}
			if character != 0 {
				c.text.WriteRune(character)
			}
			c.note("key %02X with %02X", k, data[0])
		}
		if data[0] != c.mods {
			c.note("modifiers %02X", data[0])
		}
		c.mods = data[0]
		copy(c.keys[:], data[2:8])
	case 0x04: // mouse, absolute
		c.x, c.y = int(data[2])|int(data[3])<<8, int(data[4])|int(data[5])<<8
		c.press(data[1])
		c.note("mouse at %d %d", c.x, c.y)
	case 0x05: // mouse, relative
		c.press(data[1])
		if data[2] != 0 || data[3] != 0 {
			c.note("mouse by %d %d", int8(data[2]), int8(data[3]))
		}
		if data[4] != 0 {
			c.note("wheel %d", int8(data[4]))
		}
	case 0x0F:
		c.note("reset")
	}
}

func (c *Chip) press(buttons uint8) {
	if buttons != c.buttons {
		c.note("buttons %d at %d %d", buttons, c.x, c.y)
	}
	c.buttons = buttons
}

// Read gives the answers.
func (c *Chip) Read(p []byte) (int, error) {
	select {
	case b := <-c.out:
		return copy(p, b), nil
	case <-c.closed:
		return 0, io.EOF
	case <-time.After(400 * time.Millisecond):
		return 0, io.EOF
	}
}

// Close ends the connection.
func (c *Chip) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

// Text returns what was typed since the last call.
func (c *Chip) Text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.text.Reset()
	return c.text.String()
}

// Log returns what happened since the last call.
func (c *Chip) Log() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	log := c.log
	c.log = nil
	return log
}

// Holds reports whether a key or button is held down.
func (c *Chip) Holds() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mods != 0 || c.keys != [6]uint8{} || c.buttons != 0
}

// SetCapsLock switches Caps Lock.
func (c *Chip) SetCapsLock(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.capsLock = on
}

// CapsLock reports whether Caps Lock is on.
func (c *Chip) CapsLock() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.capsLock
}

// SetFail makes the chip refuse the next n reports.
func (c *Chip) SetFail(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Fail = n
}

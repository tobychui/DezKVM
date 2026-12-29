package fakechip

/*
	settings.go - what the chip stores, and its serial port with a speed
*/

import (
	"encoding/binary"
	"errors"
	"io"
	"time"
)

// factory is what a real new chip answers to GET_PARA_CFG.
var factory = [50]byte{0x80, 0x80, 0x00, 0x00, 0x00, 0x25, 0x80, 0x08, 0x00, 0x00, 0x03, 0x86, 0x1A, 0x29, 0xE1,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x0D}

// NewFactory returns a chip as it is sold.
func NewFactory() *Chip {
	c := New()
	c.DEF()
	c.Replug()
	return c
}

// settings carries out the commands around the stored settings. It returns
// nil for all others.
func (c *Chip) settings(cmd uint8, data []byte) []byte {
	switch cmd {
	case 0x08:
		return append([]byte(nil), c.stored[:]...)
	case 0x09:
		copy(c.stored[:], data)
		c.note("settings % X", data[:7])
	case 0x0A:
		name := c.names[data[0]]
		return append([]byte{data[0], byte(len(name))}, name...)
	case 0x0B:
		c.names[data[0]] = string(data[2:])
		c.note("name %d %s", data[0], data[2:])
	case 0x0C:
		c.stored, c.names = factory, [3]string{}
		c.note("factory settings")
	case 0x0F:
		if !c.stubborn {
			c.useStored()
		}
		return nil // also in the log
	default:
		return nil
	}
	return []byte{0}
}

func (c *Chip) useStored() { c.baud = int(binary.BigEndian.Uint32(c.stored[3:7])) }

// SetBaud stores and uses a speed.
func (c *Chip) SetBaud(baud int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	binary.BigEndian.PutUint32(c.stored[3:7], uint32(baud))
	c.useStored()
}

// SetMode stores a working mode, as byte 0 of the settings.
func (c *Chip) SetMode(mode byte) { c.mu.Lock(); c.stored[0] = mode; c.mu.Unlock() }

// SetStubborn makes the chip use new settings only after Replug.
func (c *Chip) SetStubborn(on bool) { c.mu.Lock(); c.stubborn = on; c.mu.Unlock() }

// SetDead makes the chip silent, as without power.
func (c *Chip) SetDead(on bool) { c.mu.Lock(); c.dead = on; c.mu.Unlock() }

// Replug takes the power away and gives it back.
func (c *Chip) Replug() { c.mu.Lock(); c.useStored(); c.mu.Unlock() }

// DEF holds a wire between the DEF pin and GND.
func (c *Chip) DEF() { c.mu.Lock(); c.stored, c.names = factory, [3]string{}; c.mu.Unlock() }

// Open opens the serial port of the chip. It only understands what comes at
// the speed it uses.
func (c *Chip) Open(baud int, wait time.Duration) (io.ReadWriteCloser, error) {
	return &port{chip: c, baud: baud, wait: wait, closed: make(chan struct{})}, nil
}

type port struct {
	chip   *Chip
	baud   int
	wait   time.Duration
	closed chan struct{}
}

func (p *port) Write(b []byte) (int, error) {
	p.chip.mu.Lock()
	heard := p.baud == p.chip.baud && !p.chip.dead
	p.chip.mu.Unlock()
	if !heard {
		return len(b), nil
	}
	return p.chip.Write(b)
}

func (p *port) Read(b []byte) (int, error) {
	select {
	case answer := <-p.chip.out:
		return copy(b, answer), nil
	case <-p.closed:
		return 0, errors.New("the port is closed")
	case <-time.After(p.wait):
		return 0, io.EOF
	}
}

func (p *port) Close() error { close(p.closed); return nil }

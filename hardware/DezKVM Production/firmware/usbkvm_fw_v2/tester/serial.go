package main

/*
	serial.go

	Minimal raw serial port for macOS and Linux using termios.
	Reads use VMIN=0/VTIME=1 (100ms) and go through the raw fd so a quiet
	line shows up as a zero-length read instead of blocking forever.
*/

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

var errTimeout = errors.New("timeout")

type port struct {
	fd   int
	name string
}

func openPort(name string) (*port, error) {
	fd, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		unix.Close(fd)
		return nil, err
	}
	t, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("get termios: %w", err)
	}
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP |
		unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB
	t.Cflag |= unix.CS8 | unix.CLOCAL | unix.CREAD | unix.HUPCL
	setSpeed115200(t)
	t.Cc[unix.VMIN] = 0
	t.Cc[unix.VTIME] = 1
	if err := unix.IoctlSetTermios(fd, ioctlSetTermios, t); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("set termios: %w", err)
	}
	p := &port{fd: fd, name: name}
	p.drain(200 * time.Millisecond)
	return p, nil
}

func (p *port) close() error {
	return unix.Close(p.fd)
}

func (p *port) write(b []byte) error {
	for len(b) > 0 {
		n, err := unix.Write(p.fd, b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// readByte reads one byte, waiting until deadline
func (p *port) readByte(deadline time.Time) (byte, error) {
	buf := make([]byte, 1)
	for {
		n, err := unix.Read(p.fd, buf)
		if n == 1 {
			return buf[0], nil
		}
		if err != nil && err != unix.EINTR && err != unix.EAGAIN {
			return 0, err
		}
		if time.Now().After(deadline) {
			return 0, errTimeout
		}
	}
}

// readAll collects every byte that arrives until the line is quiet for quiet
// or max has passed
func (p *port) readAll(quiet, max time.Duration) []byte {
	var out []byte
	end := time.Now().Add(max)
	lastData := time.Now()
	buf := make([]byte, 128)
	for time.Now().Before(end) {
		n, _ := unix.Read(p.fd, buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			lastData = time.Now()
			continue
		}
		if time.Since(lastData) >= quiet {
			break
		}
	}
	return out
}

// drain discards pending input
func (p *port) drain(quiet time.Duration) int {
	return len(p.readAll(quiet, 2*time.Second))
}

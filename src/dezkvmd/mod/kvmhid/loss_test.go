package kvmhid

import (
	"errors"
	"io"
	"testing"
	"time"
)

type fakePort struct{ read func() (int, error) }

func (f fakePort) Read([]byte) (int, error) { return f.read() }

func endsWithin(t *testing.T, c *Controller, d time.Duration) bool {
	t.Helper()
	select {
	case <-c.Done():
		return true
	case <-time.After(d):
		return false
	}
}

// After an unplug the read loop used to spin forever at full CPU load.
func TestReadLoopEndsWhenDeviceIsLost(t *testing.T) {
	for name, read := range map[string]func() (int, error){
		"error":       func() (int, error) { return 0, errors.New("input/output error") },
		"instant EOF": func() (int, error) { return 0, io.EOF },
	} {
		c := NewHIDController(&Config{})
		go c.readLoop(fakePort{read})
		if !endsWithin(t, c, 2*time.Second) || c.Err() == nil {
			t.Fatalf("%s: read loop still running", name)
		}
		if err := c.Send([]byte{1}); err == nil {
			t.Errorf("%s: Send works on a lost device", name)
		}
		c.Close() // must not block without a reader
	}
}

// A quiet line also reads as EOF, but only after the read timeout.
func TestReadLoopKeepsWaitingOnAQuietLine(t *testing.T) {
	c := NewHIDController(&Config{})
	go c.readLoop(fakePort{func() (int, error) { time.Sleep(readTimeout * 3 / 5); return 0, io.EOF }})
	if endsWithin(t, c, 5*readTimeout) {
		t.Fatalf("quiet line taken for a lost device: %v", c.Err())
	}
	c.Close()
	if !endsWithin(t, c, 0) && !endsWithin(t, c, time.Second) {
		t.Fatal("Close did not end the controller")
	}
	if c.Err() != nil {
		t.Fatalf("Close reported as an error: %v", c.Err())
	}
}

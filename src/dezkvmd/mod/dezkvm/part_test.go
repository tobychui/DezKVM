package dezkvm

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

type fakeDriver struct {
	mu      sync.Mutex
	fail    error
	lost    chan error
	starts  []bool // the fresh argument of every start
	stops   int
	updates int
}

func (f *fakeDriver) start(_ context.Context, _ devices, fresh bool) (<-chan error, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, fresh)
	if f.fail != nil {
		return nil, f.fail
	}
	f.lost = make(chan error, 1)
	return f.lost, nil
}

func (f *fakeDriver) stop()          { f.mu.Lock(); f.stops++; f.mu.Unlock() }
func (f *fakeDriver) update(devices) { f.mu.Lock(); f.updates++; f.mu.Unlock() }

func (f *fakeDriver) setFail(err error) { f.mu.Lock(); f.fail = err; f.mu.Unlock() }
func (f *fakeDriver) counts() (starts, stops, updates int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.starts), f.stops, f.updates
}

func device(name, gen string) devices {
	return devices{main: usbtree.Node{Name: name, Gen: gen}}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not happening: %s", what)
		}
	}
}

func runPart(t *testing.T) (*part, *fakeDriver) {
	t.Helper()
	oldFirst, oldLast, oldGrace := firstRetry, lastRetry, unplugGrace
	firstRetry, lastRetry, unplugGrace = 20*time.Millisecond, 50*time.Millisecond, 100*time.Millisecond
	f := &fakeDriver{}
	p := newPart(f, func() {}, func() {})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		firstRetry, lastRetry, unplugGrace = oldFirst, oldLast, oldGrace
	})
	return p, f
}

func inState(p *part, want PartState) func() bool {
	return func() bool { s, _ := p.State(); return s == want }
}

func TestPartFollowsItsDevice(t *testing.T) {
	p, f := runPart(t)
	if s, _ := p.State(); s != PartAbsent {
		t.Fatalf("state %s without a device", s)
	}
	p.use(device("/dev/ttyUSB0", "1"))
	eventually(t, "start", inState(p, PartReady))

	// The sound device arrives a moment later: no restart
	d := device("/dev/ttyUSB0", "1")
	d.sound.Name = "/dev/snd/pcmC1D0c"
	p.use(d)
	eventually(t, "update", func() bool { _, _, u := f.counts(); return u == 1 })

	// Unplugged: the read error comes before the scan notices
	f.lost <- errors.New("input/output error")
	time.Sleep(30 * time.Millisecond)
	if s, _ := p.State(); s == PartFailed {
		t.Error("an unplugged part is shown as failed")
	}
	p.use(devices{})
	eventually(t, "stop", inState(p, PartAbsent))

	// Back in the same place under the same name
	p.use(device("/dev/ttyUSB0", "2"))
	eventually(t, "start after replug", inState(p, PartReady))
	if starts, stops, _ := f.counts(); starts != 2 || stops != 1 || !f.starts[1] {
		t.Errorf("%d starts %v, %d stops", starts, f.starts, stops)
	}
}

func TestPartIsTriedAgain(t *testing.T) {
	p, f := runPart(t)
	f.setFail(errors.New("device busy"))
	p.use(device("/dev/video0", "1"))
	eventually(t, "failure", inState(p, PartFailed))
	if _, reason := p.State(); reason != "device busy" {
		t.Errorf("reason %q", reason)
	}
	eventually(t, "more attempts", func() bool { n, _, _ := f.counts(); return n >= 3 })
	f.setFail(nil)
	eventually(t, "recovery", inState(p, PartReady))
	if f.starts[0] != true || f.starts[1] != false {
		t.Errorf("fresh %v, want it only for the first attempt", f.starts)
	}

	// It fails while plugged in
	f.lost <- errors.New("no reply")
	eventually(t, "restart after a loss", func() bool { _, stops, _ := f.counts(); return stops == 1 })
	eventually(t, "running again", inState(p, PartReady))
}

func TestPartRestart(t *testing.T) {
	p, f := runPart(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.restart(ctx); err == nil {
		t.Error("restart of a part that is not connected works")
	}
	p.use(device("/dev/video0", "1"))
	eventually(t, "start", inState(p, PartReady))
	if err := p.restart(ctx); err != nil {
		t.Fatal(err)
	}
	if starts, stops, _ := f.counts(); starts != 2 || stops != 1 {
		t.Errorf("%d starts, %d stops after one restart", starts, stops)
	}
	f.setFail(errors.New("wrong format"))
	if err := p.restart(ctx); err == nil || err.Error() != "wrong format" {
		t.Errorf("restart: %v", err)
	}
	f.setFail(nil)
	if err := p.restart(ctx); err != nil {
		t.Errorf("restart of a failed part: %v", err)
	}
}

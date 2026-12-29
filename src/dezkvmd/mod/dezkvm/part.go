package dezkvm

/*
	part.go - keeps one part of a port unit running

	The keyboard chip, the AUX chip and the capture card each run on their own.
	A part starts when its device is plugged in, stops when it is unplugged and
	is tried again after a failure, without touching the other parts.
*/

import (
	"context"
	"errors"
	"sync"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
)

// PartState is what a part of a port unit is doing.
type PartState string

const (
	PartAbsent   PartState = "absent" // not plugged in
	PartStarting PartState = "starting"
	PartReady    PartState = "ready"
	PartFailed   PartState = "failed" // see the reason; tried again regularly
)

var (
	firstRetry = 5 * time.Second
	lastRetry  = 60 * time.Second
	// An unplugged part fails before the USB scan notices, wait that long
	// before calling it a failure.
	unplugGrace = 2 * time.Second
	// A part that ran this long starts over with firstRetry
	stableTime = time.Minute
)

// devices is what a part runs on.
type devices struct {
	main  usbtree.Node
	sound usbtree.Node // the capture card's sound device
}

// driver starts and stops a part. The calls never overlap.
type driver interface {
	// start opens the devices. fresh is true if they were just plugged in,
	// also when dezkvmd starts. The channel receives the error that ended a
	// running part.
	start(ctx context.Context, d devices, fresh bool) (<-chan error, error)
	// update is called when only the sound device changed.
	update(d devices)
	stop()
}

type part struct {
	driver  driver
	changed func() // the state changed
	rescan  func() // look at the USB devices again

	wake chan struct{}

	mu        sync.Mutex
	want      devices
	restarts  int // counts requests to start again
	served    int // the last request that was carried out
	state     PartState
	reason    string
	stateCond chan struct{} // closed and replaced at every change
}

func newPart(d driver, changed, rescan func()) *part {
	return &part{driver: d, changed: changed, rescan: rescan, state: PartAbsent,
		wake: make(chan struct{}, 1), stateCond: make(chan struct{})}
}

// use sets the devices to run on. No main device stops the part.
func (p *part) use(d devices) {
	p.mu.Lock()
	same := p.want == d
	p.want = d
	p.mu.Unlock()
	if !same {
		p.poke()
	}
}

func (p *part) poke() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *part) wanted() devices {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.want
}

// State returns the state and, for a failed part, the reason.
func (p *part) State() (PartState, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state, p.reason
}

func (p *part) set(s PartState, reason string) {
	p.mu.Lock()
	same := p.state == s && p.reason == reason
	p.state, p.reason = s, reason
	if s == PartReady || s == PartFailed || s == PartAbsent {
		p.served = p.restarts
	}
	close(p.stateCond)
	p.stateCond = make(chan struct{})
	p.mu.Unlock()
	if !same {
		p.changed()
	}
}

// restart starts the part again and waits until that worked or failed.
func (p *part) restart(ctx context.Context) error {
	p.mu.Lock()
	p.restarts++
	mine := p.restarts
	p.mu.Unlock()
	p.poke()
	for {
		p.mu.Lock()
		served, state, reason, next := p.served, p.state, p.reason, p.stateCond
		p.mu.Unlock()
		if served >= mine {
			switch state {
			case PartReady:
				return nil
			case PartFailed:
				return errors.New(reason)
			case PartAbsent:
				return errors.New("it is not connected")
			}
		}
		select {
		case <-next:
		case <-ctx.Done():
			return errors.New("it takes too long to start")
		}
	}
}

func (p *part) restartWanted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.restarts != p.served
}

// run keeps the part running until ctx ends.
func (p *part) run(ctx context.Context) {
	defer p.set(PartAbsent, "")
	delay := firstRetry
	lastGen := ""
	for ctx.Err() == nil {
		d := p.wanted()
		if d.main.Name == "" {
			p.set(PartAbsent, "")
			select {
			case <-p.wake:
			case <-ctx.Done():
			}
			continue
		}

		fresh := d.main.Gen != lastGen
		lastGen = d.main.Gen
		if fresh || p.restartWanted() {
			delay = firstRetry
			p.setStarting()
		}
		lost, err := p.driver.start(ctx, d, fresh)
		if err == nil {
			started := time.Now()
			p.set(PartReady, "")
			err = p.watch(ctx, d, lost)
			p.driver.stop()
			if err == nil {
				p.setStarting() // replaced, restarted or unplugged
				continue
			}
			if time.Since(started) > stableTime {
				delay = firstRetry
			}
			p.rescan()
			if p.waitUnless(ctx, d, unplugGrace) {
				continue // it was unplugged
			}
		}
		if ctx.Err() != nil {
			return
		}
		p.set(PartFailed, err.Error())
		if !p.waitUnless(ctx, d, delay) {
			delay = min(delay*2, lastRetry)
		}
	}
}

// setStarting does not count as an answer to restart.
func (p *part) setStarting() {
	p.mu.Lock()
	same := p.state == PartStarting
	p.state, p.reason = PartStarting, ""
	p.mu.Unlock()
	if !same {
		p.changed()
	}
}

// watch waits while the part runs. It returns the error that ended it, or nil
// if it has to stop for another reason.
func (p *part) watch(ctx context.Context, d devices, lost <-chan error) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-lost:
			if err == nil {
				err = errors.New("the connection was lost")
			}
			return err
		case <-p.wake:
			now := p.wanted()
			if now.main != d.main || p.restartWanted() {
				return nil
			}
			if now != d {
				d = now
				p.driver.update(d)
			}
		}
	}
}

// waitUnless waits for a time. It returns true early if other devices are
// wanted now or a restart was asked for.
func (p *part) waitUnless(ctx context.Context, d devices, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		if p.wanted().main != d.main || p.restartWanted() {
			return true
		}
		select {
		case <-ctx.Done():
			return true
		case <-timer.C:
			return false
		case <-p.wake:
		}
	}
}

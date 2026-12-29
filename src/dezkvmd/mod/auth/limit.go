package auth

/*
	limit.go - makes guessing passwords slow

	Every check of a password counts for the address it comes from, before the
	password is compared, so many tries at the same time do not slip through.
	After 5 wrong ones the address has to wait, first 1 second and then twice
	as long after every further one, up to 5 minutes. Other addresses are not
	affected, so nobody can lock out somebody else.
*/

import (
	"fmt"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

const (
	freeTries   = 5
	maxTryWait  = 5 * time.Minute
	forgetTries = 15 * time.Minute // without a wrong password
	maxLimited  = 4096             // addresses that are remembered
)

// TooManyTries is returned instead of checking a password.
type TooManyTries struct{ Wait time.Duration }

// Seconds returns the time to wait, rounded up.
func (e *TooManyTries) Seconds() int { return int((e.Wait + time.Second - 1) / time.Second) }

func (e *TooManyTries) Error() string {
	unit := "seconds"
	if e.Seconds() == 1 {
		unit = "second"
	}
	return fmt.Sprintf("too many wrong passwords, try again in %d %s", e.Seconds(), unit)
}

type tries struct {
	wrong int
	last  time.Time
	until time.Time
}

type limiter struct {
	mu   sync.Mutex
	from map[string]*tries
}

// begin counts a try. It returns how long to wait if there were too many.
func (l *limiter) begin(address string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.from[address]
	if t != nil && now.Sub(t.last) > forgetTries {
		t = nil
	}
	if t == nil {
		l.makeRoomLocked(now)
		t = &tries{}
		l.from[address] = t
	}
	if wait := t.until.Sub(now); wait > 0 {
		return wait
	}
	t.wrong++
	t.last = now
	if t.wrong >= freeTries {
		wait := maxTryWait
		if doubled := t.wrong - freeTries; doubled < 9 {
			wait = min(wait, time.Second<<doubled)
		}
		t.until = now.Add(wait)
	}
	return 0
}

// right takes back the try that begin counted. The earlier wrong ones stay, or
// a user could log in between two guesses at the password of somebody else.
func (l *limiter) right(address string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.from[address]
	if t == nil {
		return
	}
	t.wrong--
	t.until = time.Time{}
	if t.wrong <= 0 {
		delete(l.from, address)
	}
}

// makeRoomLocked drops what is old, and the oldest entry if that is not
// enough. Caller holds l.mu.
func (l *limiter) makeRoomLocked(now time.Time) {
	if l.from == nil {
		l.from = map[string]*tries{}
	}
	if len(l.from) < maxLimited {
		return
	}
	oldest := ""
	for address, t := range l.from {
		if now.Sub(t.last) > forgetTries {
			delete(l.from, address)
		} else if oldest == "" || t.last.Before(l.from[oldest].last) {
			oldest = address
		}
	}
	if len(l.from) >= maxLimited {
		delete(l.from, oldest)
	}
}

// addressOf returns the address that tries are counted for. An IPv6 user has a
// whole /64 network to pick addresses from, so that counts as one.
func addressOf(r *http.Request) string {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	address := from.Addr().Unmap().WithZone("")
	if address.Is6() {
		if network, err := address.Prefix(64); err == nil {
			return network.String()
		}
	}
	return address.String()
}

package auth

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTooManyTries(t *testing.T) {
	a, _ := withAdmin(t, "hunter2")
	now := time.Now()
	a.now = func() time.Time { return now }
	login := func(from, password string) error {
		r := httptest.NewRequest("POST", "/api/v1/login", strings.NewReader(`{"username":"admin","password":"`+password+`"}`))
		r.RemoteAddr = from
		return a.LoginUser(httptest.NewRecorder(), r)
	}
	const attacker = "192.0.2.7:50000"
	for i := 0; i < 5; i++ {
		if err := login(attacker, "guess"); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("try %d: %v", i+1, err)
		}
	}
	// Now even the right password has to wait, from any port of that address
	var wait *TooManyTries
	for _, want := range []time.Duration{1, 2, 4, 8, 16, 32, 64, 128, 256, 300, 300} {
		if err := login("192.0.2.7:50001", "hunter2"); !errors.As(err, &wait) || wait.Wait != want*time.Second {
			t.Fatalf("want a wait of %d s, got %v", want, err)
		}
		now = now.Add(wait.Wait)
		if err := login(attacker, "guess"); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("after the wait of %d s: %v", want, err)
		}
	}
	// Everybody else can log in
	if err := login("192.0.2.8:50000", "hunter2"); err != nil {
		t.Fatalf("another address: %v", err)
	}
	// The right password after the wait works, but does not forget the rest
	now = now.Add(maxTryWait)
	if err := login(attacker, "hunter2"); err != nil {
		t.Fatalf("right password after the wait: %v", err)
	}
	if err := login(attacker, "guess"); !errors.Is(err, ErrWrongPassword) {
		t.Fatal(err)
	}
	if err := login(attacker, "guess"); !errors.As(err, &wait) || wait.Wait != maxTryWait {
		t.Fatalf("guessing goes on after an own login: %v", err)
	}
	now = now.Add(forgetTries + time.Second)
	for i := 0; i < 4; i++ {
		if err := login(attacker, "guess"); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("the tries were not forgotten: %v", err)
		}
	}
}

func TestTriesAtTheSameTime(t *testing.T) {
	var l limiter
	now := time.Now()
	var checked atomic.Int32
	var all sync.WaitGroup
	for i := 0; i < 200; i++ {
		all.Add(1)
		go func() {
			defer all.Done()
			if l.begin("192.0.2.7", now) == 0 {
				checked.Add(1)
			}
		}()
	}
	all.Wait()
	if checked.Load() != freeTries {
		t.Errorf("%d passwords checked, want %d", checked.Load(), freeTries)
	}
}

func TestAddressOf(t *testing.T) {
	for remote, want := range map[string]string{
		"192.0.2.7:1234":            "192.0.2.7",
		"[::ffff:192.0.2.7]:1234":   "192.0.2.7",
		"[2001:db8:1:2:3:4:5:6]:1":  "2001:db8:1:2::/64",
		"[2001:db8:1:2:ffff::1]:99": "2001:db8:1:2::/64",
		"[fe80::1%eth0]:99":         "fe80::/64",
		"@":                         "@",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		if got := addressOf(r); got != want {
			t.Errorf("%s: %q, want %q", remote, got, want)
		}
	}
}

func TestLimiterStaysSmall(t *testing.T) {
	var l limiter
	now := time.Now()
	for i := 0; i < maxLimited+50; i++ {
		l.begin(fmt.Sprint(i), now.Add(time.Duration(i)*time.Millisecond))
	}
	if len(l.from) != maxLimited || l.from["0"] != nil || l.from[fmt.Sprint(maxLimited+49)] == nil {
		t.Errorf("%d addresses remembered", len(l.from))
	}
}

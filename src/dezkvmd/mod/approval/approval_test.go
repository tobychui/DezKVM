package approval

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/events"
)

func yes(string) bool { return true }

func TestAnswers(t *testing.T) {
	hub := events.NewHub()
	sub := hub.Subscribe()
	defer sub.Close()
	d := New(hub, "power")
	type result struct {
		by  string
		err error
	}
	ask := func(ctx context.Context) (Request, chan result) {
		done := make(chan result, 1)
		go func() {
			by, err := d.Ask(ctx, Request{Port: "p1", Agent: "Claude", Action: "press the power button"})
			done <- result{by, err}
		}()
		e := <-sub.C
		if e.Type != "approval" || e.Port != "p1" || e.Need != "power" {
			t.Fatalf("event %+v", e)
		}
		return e.Data.(Request), done
	}
	over := func(allowed bool) {
		t.Helper()
		if e := <-sub.C; e.Type != "approval_over" || e.Data.(map[string]any)["allowed"] != allowed {
			t.Fatalf("event %+v", e)
		}
	}

	r, done := ask(t.Context())
	if r.SecondsLeft != 45 || len(d.Open(yes)) != 1 || len(d.Open(func(string) bool { return false })) != 0 {
		t.Fatalf("open: %+v", d.Open(yes))
	}
	if _, err := d.Answer(r.ID, "ben", true, func(string) bool { return false }); !errors.Is(err, ErrUnknown) {
		t.Fatal("somebody without the permission could answer")
	}
	if _, err := d.Answer(r.ID, "anna", true, yes); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.by != "anna" || got.err != nil {
		t.Fatalf("allowed: %+v", got)
	}
	over(true)
	if _, err := d.Answer(r.ID, "ben", false, yes); !errors.Is(err, ErrUnknown) {
		t.Fatal("answered twice")
	}

	r, done = ask(t.Context())
	d.Answer(r.ID, "ben", false, yes)
	if got := <-done; got.err == nil || !strings.Contains(got.err.Error(), "ben") {
		t.Fatalf("refused: %+v", got)
	}
	over(false)

	d.wait = 20 * time.Millisecond
	_, done = ask(t.Context())
	if got := <-done; got.err == nil || !strings.Contains(got.err.Error(), "nobody") {
		t.Fatalf("no answer: %+v", got)
	}
	over(false)

	d.wait = Wait
	ctx, cancel := context.WithCancel(t.Context())
	_, done = ask(ctx)
	cancel()
	if got := <-done; !errors.Is(got.err, context.Canceled) || len(d.Open(yes)) != 0 {
		t.Fatalf("the agent has left: %+v", got)
	}
}

package control

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

var (
	anna = Person{ID: "1", Name: "anna", Admin: true}
	ben  = Person{ID: "2", Name: "ben"}
	carl = Person{ID: "3", Name: "carl"}
	bot  = Agent{ID: "t1", Name: "Claude"}
	bot2 = Agent{ID: "t2", Name: "Hermes"}
)

func newTestDesk() (*Desk, func(time.Duration)) {
	now := time.Now()
	d := NewDesk(nil)
	d.now = func() time.Time { return now }
	return d, func(by time.Duration) {
		d.mu.Lock()
		now = now.Add(by)
		d.mu.Unlock()
		d.change(func() {})
	}
}

func want(t *testing.T, what string, p *Page, state PageState) {
	t.Helper()
	if got := p.State(); got != state {
		t.Fatalf("%s: %+v, want %+v", what, got, state)
	}
	if (p.Input() != nil) != state.Input {
		t.Fatalf("%s: its input counts is %v, want %v", what, !state.Input, state.Input)
	}
}

var (
	has       = PageState{Main: true, Input: true}
	waits     = PageState{Main: true} // an agent has keyboard and mouse
	watch     = PageState{}
	elsewhere = PageState{Moved: true}
	guest     = PageState{Watch: true}
	guestMain = PageState{Main: true, Watch: true} // nobody else is there
)

func TestSameUserMovesOtherUserWatches(t *testing.T) {
	d, _ := newTestDesk()
	a := d.Enter("a", ben)
	want(t, "first page", a, has)
	b := d.Enter("b", ben)
	want(t, "new page of the same user", b, has)
	want(t, "old page", a, elsewhere)
	a.Leave(false)
	// The old page must not get the session back by connecting again
	want(t, "old page again", d.Enter("a", ben), elsewhere)
	want(t, "new page", b, has)

	c := d.Enter("c", carl)
	want(t, "another user", c, watch)
	if from, err := c.Take(); err != nil || from != "ben" {
		t.Fatalf("taking over: from %q, %v", from, err)
	}
	want(t, "another user after taking over", c, has)
	want(t, "the page before", b, watch)
	c.Leave(true)
	want(t, "the page that watched", b, has)
}

// A page that was away, like a laptop that slept, does not take the session
// from the window where its user has gone on.
func TestComingBackLate(t *testing.T) {
	d, pass := newTestDesk()
	a := d.Enter("a", ben)
	a.Leave(true)
	a = d.Enter("a", ben)
	want(t, "back, nobody else was there", a, has)
	a.Leave(false)
	pass(time.Hour)
	b := d.Enter("b", ben)
	a = d.Enter("a", ben)
	want(t, "back, but the user went on elsewhere", a, elsewhere)
	want(t, "the other window", b, has)
	a.Leave(true)

	// The window is gone without a word and its user opens a new one. Nobody
	// else may slip in, but the new one does not have to wait.
	b.Leave(false)
	c := d.Enter("c", carl)
	want(t, "another user while the place is kept", c, watch)
	b2 := d.Enter("b2", ben)
	want(t, "a new window right after the old one was lost", b2, has)
	b = d.Enter("b", ben)
	want(t, "the lost window is back after all", b, elsewhere)
	want(t, "the new window", b2, has)
	b.Leave(true)
	b2.Leave(true)

	b = d.Enter("b", ben)
	want(t, "back, but another user is there", b, watch)
	want(t, "the other user", c, has)
	want(t, "a new window of that user", d.Enter("c2", carl), has)
}

func TestPeople(t *testing.T) {
	d, pass := newTestDesk()
	if p := d.People(); p == nil || len(p) != 0 {
		t.Fatalf("nobody is there: %#v", p)
	}
	start := d.now()
	c := d.Enter("c", carl)
	pass(time.Minute)
	b := d.Enter("b", ben)
	if p := d.People(); len(p) != 2 || p[0] != (Someone{"carl", false, start}) || p[1] != (Someone{"ben", true, start.Add(time.Minute)}) {
		t.Fatalf("two people: %+v", p)
	}
	if _, err := b.Take(); err != nil {
		t.Fatal(err)
	}
	if p := d.People(); p[0].Name != "ben" || p[0].Watching || !p[1].Watching {
		t.Fatalf("the main page comes first: %+v", p)
	}
	// A lost connection does not start the time again
	c.Leave(true)
	b.Leave(false)
	pass(time.Second)
	d.Enter("b", ben)
	if p := d.People(); len(p) != 1 || !p[0].Since.Equal(start.Add(time.Minute)) {
		t.Fatalf("after a lost connection: %+v", p)
	}
}

func TestOnlyWatching(t *testing.T) {
	d, _ := newTestDesk()
	dora := Person{ID: "u9", Name: "dora", OnlyWatch: true}
	g := d.Enter("g", dora)
	want(t, "alone", g, guestMain)
	if d.View().Person != "" {
		t.Fatal("somebody who only watches is in control")
	}
	if !d.IsMain("g") {
		t.Fatal("no sound though nobody else is there")
	}
	if _, err := g.Take(); !errors.Is(err, ErrOnlyWatch) {
		t.Fatalf("taking over without the permission: %v", err)
	}
	b := d.Enter("b", ben)
	want(t, "somebody who may use the keyboard", b, has)
	want(t, "the one who only watches", g, guest)
	if d.IsMain("g") {
		t.Fatal("two pages have the sound")
	}
	c := d.Enter("c", carl)
	g2 := d.Enter("g2", dora)
	b.Leave(true)
	want(t, "the next who may use the keyboard", c, has)

	// The permission is taken away: the page comes back at once and only watches
	c.Leave(false)
	b = d.Enter("b2", ben)
	want(t, "while the page is away", b, watch)
	carlNow := carl
	carlNow.OnlyWatch = true
	c = d.Enter("c", carlNow)
	want(t, "without the permission", c, guest)
	want(t, "the next one", b, has)
	b.Leave(true)
	want(t, "the longest there of those who only watch", g, guestMain)
	want(t, "the others", g2, guest)
	if _, done, err := d.Turn(bot); err != nil {
		t.Fatalf("an agent cannot work while somebody only watches: %v", err)
	} else {
		done()
	}
}

func TestLostConnectionKeepsThePlace(t *testing.T) {
	d, wait := newTestDesk()
	a := d.Enter("a", ben)
	c := d.Enter("c", carl)
	a.Leave(false)
	want(t, "watching while the page is away", c, watch)
	if d.IsMain("c") || !d.IsMain("a") {
		t.Fatal("sound and WebRTC are not kept for the page that is away")
	}
	a = d.Enter("a", ben)
	want(t, "back again", a, has)
	a.Leave(false)
	wait(returnTime + time.Second)
	want(t, "after a while", c, has)
}

func TestOperatorCannotTakeFromAdmin(t *testing.T) {
	d, _ := newTestDesk()
	a := d.Enter("a", anna)
	b := d.Enter("b", ben)
	if _, err := b.Take(); !errors.Is(err, ErrAdmin) {
		t.Fatalf("an operator took over from an admin: %v", err)
	}
	want(t, "admin", a, has)
	if _, _, err := d.Turn(bot); !errors.Is(err, ErrAdmin) {
		t.Fatalf("the agent of an operator took over from an admin: %v", err)
	}
	a.Leave(true)
	want(t, "operator afterwards", b, has)
	a = d.Enter("a2", anna)
	want(t, "admin comes back", a, watch)
	if _, err := a.Take(); err != nil {
		t.Fatal(err)
	}
	want(t, "admin takes over", a, has)
}

func TestAgentAndPerson(t *testing.T) {
	d, wait := newTestDesk()
	a := d.Enter("a", ben)
	typing := a.Input() // counts as activity
	if _, _, err := d.Turn(bot); !errors.As(err, new(BusyError)) {
		t.Fatalf("the agent did not wait for the person: %v", err)
	}
	wait(personActive)
	ctx, done, err := d.Turn(bot)
	if err != nil {
		t.Fatal(err)
	}
	if typing.Err() == nil {
		t.Fatal("the typing of the page goes on while the agent works")
	}
	want(t, "page while the agent works", a, waits)
	if !d.IsMain("a") {
		t.Fatal("the page lost sound and WebRTC to an agent")
	}
	if _, _, err := d.Turn(bot2); !errors.As(err, new(BusyError)) {
		t.Fatalf("two agents at once: %v", err)
	}
	if v := d.View(); v.Agent != "Claude" || v.Person != "ben" {
		t.Fatalf("view %+v", v)
	}

	if from, err := a.Take(); err != nil || from != "Claude" {
		t.Fatalf("taking over: from %q, %v", from, err)
	}
	want(t, "page after taking over", a, has)
	var paused PausedError
	if !errors.As(context.Cause(ctx), &paused) || paused.By != "ben" {
		t.Fatalf("the agent was not stopped: %v", context.Cause(ctx))
	}
	done()
	for _, agent := range []Agent{bot, bot2} {
		if _, _, err := d.Turn(agent); !errors.As(err, &paused) {
			t.Fatalf("%s goes on after a person took over: %v", agent.Name, err)
		}
	}
	if d.MayWork() == nil {
		t.Fatal("agents may still switch the drive")
	}
	wait(24 * time.Hour)
	if d.MayWork() == nil {
		t.Fatal("agents went on by themselves")
	}

	d.PauseAgents(false, "ben")
	if _, done, err = d.Turn(bot); err != nil {
		t.Fatal(err)
	}
	done()
	want(t, "page while the agent is thinking", a, waits)
	wait(agentIdle)
	want(t, "page after the agent was idle", a, has)
}

func TestWatcherTakesOverFromAgent(t *testing.T) {
	d, _ := newTestDesk()
	_, done, err := d.Turn(bot) // nobody is there
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	a := d.Enter("a", ben)
	want(t, "page that opens while an agent works", a, waits)
	c := d.Enter("c", carl)
	if _, err := c.Take(); err != nil {
		t.Fatal(err)
	}
	want(t, "watcher", c, has)
	want(t, "first page", a, watch)
}

func TestForgottenTokenStops(t *testing.T) {
	d, _ := newTestDesk()
	ctx, done, err := d.Turn(bot)
	if err != nil {
		t.Fatal(err)
	}
	d.Forget("t2")
	if ctx.Err() != nil {
		t.Fatal("the wrong agent was stopped")
	}
	d.Forget("t1")
	done()
	if ctx.Err() == nil || d.View().Agent != "" {
		t.Fatal("the agent goes on without its token")
	}
}

func TestTellsAboutChanges(t *testing.T) {
	var told atomic.Int32
	d := NewDesk(func() { told.Add(1) })
	a := d.Enter("a", ben)
	select {
	case <-a.Changed():
	default:
		t.Fatal("the page was not told that it has the port")
	}
	before := told.Load()
	_, done, _ := d.Turn(bot)
	done()
	if told.Load() == before {
		t.Fatal("nobody heard of the agent")
	}
	select {
	case <-a.Changed():
	default:
		t.Fatal("the page was not told about the agent")
	}
}

package control

/*
	control - who may use keyboard and mouse of a port

	Any number of pages can watch a port, one of them is its main page: it has
	keyboard, mouse, sound and the WebRTC stream. An AI agent takes keyboard
	and mouse when it starts to work, and the main page gets them back when the
	agent has been idle for a while. A person can take over at any time, which
	stops the agent and keeps all agents away from the port until a person lets
	them go on.

	A page is known by a random ID. The same user opening the port once more
	moves the session to the new page, as with a second window. Another user
	watches at first and may take over. Somebody without the permission for
	keyboard and mouse can only watch, and makes room for everybody else.

	A page that comes back after it was away does not push out another page of
	its user: opening a laptop must not end the session on the desk.
*/

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	// agentIdle is when keyboard and mouse go back to the main page.
	agentIdle = 60 * time.Second
	// personActive is how long after the last key or mouse move of a person an
	// agent has to wait.
	personActive = 10 * time.Second
	// returnTime is how long the place of a page is kept that lost its
	// connection.
	returnTime = 5 * time.Second
	// rememberTime is how long a page is remembered that was here before.
	rememberTime = 24 * time.Hour
)

// Person is a user in front of a page.
type Person struct {
	ID        string // of the user
	Name      string
	Admin     bool
	OnlyWatch bool // may not use keyboard and mouse
}

// Agent is a program with an access token.
type Agent struct {
	ID     string // of the token
	Name   string
	Admin  bool // belongs to an admin
	Script bool // is no AI agent, but a script
}

// Pause keeps agents away from a port.
type Pause struct {
	By    string    `json:"by"`
	Since time.Time `json:"since"`
}

// View is what the pages show.
type View struct {
	Person string `json:"person,omitempty"` // user of the main page, unless that one only watches
	Agent  string `json:"agent,omitempty"`  // has keyboard and mouse now
	Script bool   `json:"script,omitempty"` // Agent is a script
	Paused *Pause `json:"paused,omitempty"` // agents must not do anything
}

// Someone has the port open in a page.
type Someone struct {
	Name     string    `json:"name"`
	Watching bool      `json:"watching"` // is not the main page, or may only watch
	Since    time.Time `json:"since"`
}

// PageState is the place of one page.
type PageState struct {
	Main  bool `json:"main"`  // has the port, though an agent may be working on it
	Input bool `json:"input"` // its keyboard and mouse count
	Moved bool `json:"moved"` // the same user went on in another page
	Watch bool `json:"watch"` // the user has no permission for more
}

var (
	// ErrAdmin refuses to take a port away from an admin.
	ErrAdmin = errors.New("an admin controls this port, only another admin can take over")
	// ErrOnlyWatch refuses keyboard and mouse without the permission.
	ErrOnlyWatch = errors.New("you may only watch this port")
	// ErrLost is why the work of someone ends who lost keyboard and mouse.
	ErrLost = errors.New("somebody else has the keyboard and mouse now")
)

// PausedError tells an agent that a person took over.
type PausedError struct{ Pause }

func (e PausedError) Error() string {
	return fmt.Sprintf("%s took over this computer at %s. Do nothing more on it and tell your user. It goes on when a person lets agents continue on this port in DezKVM",
		e.By, e.Since.Local().Format("15:04"))
}

// BusyError tells an agent that it has to wait.
type BusyError struct{ Who string }

func (e BusyError) Error() string {
	return e.Who + " is using the keyboard and mouse of this computer right now, wait a moment and try again"
}

// Desk is the place in front of one computer.
type Desk struct {
	mu        sync.Mutex
	changed   func()
	pages     []*Page // the longest there first
	main      *Page
	lastInput time.Time // of the main page
	returning string    // ID of the main page while its connection is lost
	returnBy  time.Time
	returnWho string               // ID of its user
	cameAt    time.Time            // when that page was opened
	moved     map[string]time.Time // IDs of pages whose session went elsewhere
	left      map[string]time.Time // IDs of pages that were here before

	agent *Turns
	pause *Pause

	timer *time.Timer
	now   func() time.Time // swappable in tests
}

// NewDesk returns the desk of a port. changed is called when its View may be
// different.
func NewDesk(changed func()) *Desk {
	return &Desk{changed: changed, moved: map[string]time.Time{}, left: map[string]time.Time{}, now: time.Now}
}

// View describes who is there.
func (d *Desk) View() View {
	d.mu.Lock()
	defer d.mu.Unlock()
	var v View
	if d.main != nil && !d.main.person.OnlyWatch {
		v.Person = d.main.person.Name
	}
	if d.agent != nil {
		v.Agent, v.Script = d.agent.who.Name, d.agent.who.Script
	}
	if d.pause != nil {
		p := *d.pause
		v.Paused = &p
	}
	return v
}

// People lists who has the port open, the main page first and then the longest
// there.
func (d *Desk) People() []Someone {
	d.mu.Lock()
	defer d.mu.Unlock()
	people := []Someone{}
	for _, p := range d.pages {
		s := Someone{Name: p.person.Name, Watching: p != d.main || p.person.OnlyWatch, Since: p.since}
		if p == d.main {
			people = slices.Insert(people, 0, s)
		} else {
			people = append(people, s)
		}
	}
	return people
}

// IsMain reports whether the page with this ID may have the sound and the
// WebRTC stream, of which a port has only one.
func (d *Desk) IsMain(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.main != nil {
		return d.main.id == id
	}
	return d.returning == "" || d.returning == id
}

// update brings everything in line after a change. The caller holds mu and
// has to call the returned function without it.
func (d *Desk) updateLocked() func() {
	now := d.now()
	if d.agent != nil && d.agent.busy == 0 && now.Sub(d.agent.last) >= agentIdle {
		d.dropAgentLocked()
	}
	if d.main == nil && !(d.returning != "" && now.Before(d.returnBy)) {
		d.returning = ""
		if next := d.nextLocked(); next != nil {
			d.setMainLocked(next)
		}
	}
	for _, p := range d.pages {
		p.refreshLocked()
	}

	// Look again when the time of something is over
	var next time.Time
	if d.agent != nil && d.agent.busy == 0 {
		next = d.agent.last.Add(agentIdle)
	}
	if d.returning != "" && (next.IsZero() || d.returnBy.Before(next)) {
		next = d.returnBy
	}
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	if !next.IsZero() {
		d.timer = time.AfterFunc(max(next.Sub(now), 0)+10*time.Millisecond, func() { d.change(func() {}) })
	}
	return d.changed
}

// nextLocked returns the page that gets a free place: the longest there of
// those who may use keyboard and mouse, or else the longest there.
func (d *Desk) nextLocked() *Page {
	for _, p := range d.pages {
		if !p.person.OnlyWatch {
			return p
		}
	}
	if len(d.pages) > 0 {
		return d.pages[0]
	}
	return nil
}

// change runs fn with the lock and tells everybody afterwards.
func (d *Desk) change(fn func()) {
	d.mu.Lock()
	fn()
	tell := d.updateLocked()
	d.mu.Unlock()
	if tell != nil {
		tell()
	}
}

/* ---- Pages ---- */

// Page is one page that shows the port.
type Page struct {
	desk   *Desk
	id     string
	person Person
	since  time.Time
	notify chan struct{}

	// Guarded by desk.mu
	moved bool
	state PageState
	ctx   context.Context // while its input counts
	stop  context.CancelCauseFunc
}

// Enter adds a page. Call Leave when its connection ends.
func (d *Desk) Enter(id string, who Person) *Page {
	p := &Page{desk: d, id: id, person: who, notify: make(chan struct{}, 1), state: PageState{Watch: who.OnlyWatch}}
	d.change(func() {
		now := d.now()
		p.since = now
		if id != "" && d.returning == id {
			p.since = d.cameAt
		}
		for _, ids := range []map[string]time.Time{d.moved, d.left} {
			maps.DeleteFunc(ids, func(_ string, at time.Time) bool { return now.Sub(at) > rememberTime })
		}
		_, moved := d.moved[id]
		if _, back := d.left[id]; back && d.main != nil && d.main.id != id && d.main.person.ID == who.ID {
			moved = true
		}
		if moved && id != "" {
			p.moved = true
			p.state.Moved = true
			return
		}
		d.pages = append(d.pages, p)
		switch {
		case d.main != nil && (d.main.person.ID == who.ID || d.main.person.OnlyWatch && !who.OnlyWatch):
			d.moveLocked(p)
		case d.main == nil && d.returning != "" && (d.returning == id || d.returnWho == who.ID) && !who.OnlyWatch:
			d.setMainLocked(p) // the page is back, or its user opened a new one
		case d.main == nil && d.returning == id:
			d.returning = "" // the user may only watch now, so the place is free
		}
	})
	return p
}

// moveLocked makes p the main page. The page that was it before stops if it
// belongs to the same user, and watches otherwise.
func (d *Desk) moveLocked(p *Page) {
	old := d.main
	if old == p {
		return
	}
	if old != nil && old.person.ID == p.person.ID {
		old.moved = true
		if old.id != "" && old.id != p.id {
			d.moved[old.id] = d.now()
		}
		d.removeLocked(old)
	}
	d.setMainLocked(p)
	if old != nil {
		old.refreshLocked()
	}
}

func (d *Desk) setMainLocked(p *Page) {
	d.main, d.returning, d.lastInput = p, "", time.Time{}
}

func (d *Desk) removeLocked(p *Page) {
	d.pages = slices.DeleteFunc(d.pages, func(other *Page) bool { return other == p })
}

// refreshLocked works out the state of the page and tells it about a change.
func (p *Page) refreshLocked() {
	d := p.desk
	next := PageState{Moved: p.moved, Watch: p.person.OnlyWatch}
	next.Main = d.main == p
	next.Input = next.Main && d.agent == nil && !p.person.OnlyWatch
	if next == p.state {
		return
	}
	p.state = next
	if next.Input {
		p.ctx, p.stop = context.WithCancelCause(context.Background())
	} else if p.stop != nil {
		p.stop(ErrLost)
		p.ctx, p.stop = nil, nil
	}
	select {
	case p.notify <- struct{}{}:
	default:
	}
}

// Leave removes the page. If it comes back soon, as after a lost connection,
// it finds its place again.
func (p *Page) Leave(forGood bool) {
	d := p.desk
	d.change(func() {
		d.removeLocked(p)
		if p.id != "" {
			d.left[p.id] = d.now()
		}
		if d.main == p {
			d.main = nil
			if !forGood && p.id != "" && !p.person.OnlyWatch {
				d.returning, d.returnWho = p.id, p.person.ID
				d.returnBy, d.cameAt = d.now().Add(returnTime), p.since
			}
		}
		if p.stop != nil {
			p.stop(ErrLost)
			p.ctx, p.stop = nil, nil
		}
	})
}

// Changed gets a value when State may be different.
func (p *Page) Changed() <-chan struct{} { return p.notify }

// State returns the place of the page.
func (p *Page) State() PageState {
	p.desk.mu.Lock()
	defer p.desk.mu.Unlock()
	return p.state
}

// Name of the user.
func (p *Page) Name() string { return p.person.Name }

// Owner is a name for the keys this page holds.
func (p *Page) Owner() string { return "page " + p.id }

// Input has to be called before every key and mouse command. The context ends
// when the page loses keyboard and mouse; it is nil if it does not have them.
func (p *Page) Input() context.Context {
	d := p.desk
	d.mu.Lock()
	defer d.mu.Unlock()
	if p.ctx != nil {
		d.lastInput = d.now()
	}
	return p.ctx
}

// Take makes this the main page, with keyboard and mouse. An agent that works
// on the port is stopped. The first result says whose work ended.
func (p *Page) Take() (from string, err error) {
	d := p.desk
	d.change(func() {
		switch {
		case p.moved || !slices.Contains(d.pages, p):
			err = ErrLost
		case p.person.OnlyWatch:
			err = ErrOnlyWatch
		case d.main != nil && d.main != p && d.main.person.Admin && !p.person.Admin:
			err = ErrAdmin
		default:
			if d.main != nil && d.main != p {
				from = d.main.person.Name
			}
			if d.agent != nil {
				from = d.agent.who.Name
				d.pauseLocked(p.person.Name)
			}
			d.moveLocked(p)
			d.lastInput = d.now()
		}
	})
	return from, err
}

/* ---- Agents ---- */

// Turns is the time an agent has keyboard and mouse.
type Turns struct {
	desk *Desk
	who  Agent
	ctx  context.Context
	stop context.CancelCauseFunc
	busy int
	last time.Time
}

// Turn gives keyboard and mouse to the agent for one action. The context ends
// when a person takes over. Call done afterwards.
func (d *Desk) Turn(a Agent) (ctx context.Context, done func(), err error) {
	var t *Turns
	d.change(func() {
		now := d.now()
		switch {
		case d.pause != nil:
			err = PausedError{*d.pause}
		case d.agent != nil && d.agent.who.ID == a.ID:
			t = d.agent
		case d.agent != nil && (d.agent.busy > 0 || now.Sub(d.agent.last) < agentIdle):
			err = BusyError{"Another agent or script (" + d.agent.who.Name + ")"}
		case d.main != nil && d.main.person.Admin && !a.Admin:
			err = ErrAdmin
		case d.main != nil && now.Sub(d.lastInput) < personActive:
			err = BusyError{d.main.person.Name}
		default:
			d.dropAgentLocked()
			t = &Turns{desk: d, who: a}
			t.ctx, t.stop = context.WithCancelCause(context.Background())
			d.agent = t
		}
		if t != nil {
			t.busy++
			t.last = now
		}
	})
	if err != nil {
		return nil, nil, err
	}
	return t.ctx, func() {
		d.change(func() {
			t.busy--
			t.last = d.now()
		})
	}, nil
}

// MayWork reports why agents must leave this port alone, for actions that need
// no keyboard and mouse.
func (d *Desk) MayWork() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pause != nil {
		return PausedError{*d.pause}
	}
	return nil
}

func (d *Desk) dropAgentLocked() {
	if d.agent != nil {
		d.agent.stop(ErrLost)
		d.agent = nil
	}
}

func (d *Desk) pauseLocked(by string) {
	if d.pause == nil {
		d.pause = &Pause{By: by, Since: d.now()}
	}
	if d.agent != nil {
		d.agent.stop(PausedError{*d.pause})
		d.agent = nil
	}
}

// PauseAgents stops all agents on this port, or lets them go on.
func (d *Desk) PauseAgents(on bool, by string) {
	d.change(func() {
		if on {
			d.pauseLocked(by)
		} else {
			d.pause = nil
		}
	})
}

// Forget ends the work of an agent whose token was deleted.
func (d *Desk) Forget(agentID string) {
	d.change(func() {
		if d.agent != nil && d.agent.who.ID == agentID {
			d.dropAgentLocked()
		}
	})
}

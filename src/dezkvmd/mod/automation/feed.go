package automation

/*
	feed.go - tells scripts and webhooks what happens on the ports

	The pages get everything as it comes from the port units. For scripts this
	makes a few events with a clear meaning out of it: a light has to stay on
	or off for some seconds, because it blinks while a computer sleeps.

	GET /events is one answer that does not end (Server-Sent Events). It starts
	with the state of everything, so a script that comes back after a break
	knows what it missed.
*/

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

const (
	// gather is how long changes are collected, the light of a hard disk
	// blinks all the time.
	gather = 100 * time.Millisecond
	// pingEvery keeps the connection open, proxies end one that is quiet.
	pingEvery = 15 * time.Second
	// waitingEvents is how many events a script may be behind.
	waitingEvents = 100
)

// lightTime is how long the power light has to stay on or off.
var lightTime = 3 * time.Second

// The kinds of events.
const (
	PortChanged = "port"
	PortRemoved = "port_removed"
	PowerOn     = "power_on"
	PowerOff    = "power_off"
	JobStarted  = "job_started"
	JobEnded    = "job_ended"
	testEvent   = "test" // only for webhooks
)

// EventTypes are what scripts can choose from.
var EventTypes = []string{PortChanged, PortRemoved, PowerOn, PowerOff, JobStarted, JobEnded}

// Event is something that happened.
type Event struct {
	ID   uint64       `json:"id"`
	Time time.Time    `json:"time"`
	Type string       `json:"type"`
	Port *portInfo    `json:"port,omitempty"`
	Job  *operate.Job `json:"job,omitempty"`
}

// ports returns the IDs of those it is about.
func (e Event) ports() []string {
	switch {
	case e.Port != nil:
		return []string{e.Port.ID}
	case e.Job != nil:
		return e.Job.PortIDs
	}
	return nil
}

// feed makes the events while somebody listens.
type feed struct {
	operator *operate.Operator
	hub      *events.Hub
	stop     chan struct{}
	over     sync.WaitGroup
	wake     chan struct{}

	mu        sync.Mutex
	listeners map[*listener]struct{}
	lastID    uint64
	ports     map[string]*portMemory
	jobs      map[string]bool // true for those that are over
}

// portMemory is what was said about a port last.
type portMemory struct {
	info  portInfo
	power string    // of the computer, the last time it was known
	light string    // which may be blinking
	since time.Time // when it became so
}

const lightUnknown = "unknown"

func newMemory(info portInfo) *portMemory {
	m := &portMemory{info: info, light: info.PowerLight, since: time.Now()}
	if m.light != lightUnknown {
		m.power = m.light
	}
	return m
}

// listener gets the events. C is closed if it is too slow.
type listener struct {
	C <-chan Event
	c chan Event
	f *feed
}

func newFeed(operator *operate.Operator, hub *events.Hub) *feed {
	f := &feed{operator: operator, hub: hub, stop: make(chan struct{}), wake: make(chan struct{}, 1), listeners: map[*listener]struct{}{}}
	f.over.Go(f.run)
	return f
}

func (f *feed) close() {
	close(f.stop)
	f.over.Wait()
}

// listen starts sending events to a listener.
func (f *feed) listen() *listener {
	c := make(chan Event, waitingEvents)
	l := &listener{C: c, c: c, f: f}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.listeners) == 0 { // nobody looked until now
		f.ports, f.jobs = map[string]*portMemory{}, map[string]bool{}
		for _, p := range f.operator.Host.Ports() {
			f.ports[p.ID] = newMemory(infoOf(f.operator, p))
		}
		for _, v := range f.operator.Host.Jobs() {
			if v.State != jobs.Waiting {
				f.jobs[v.ID] = v.Over()
			}
		}
	}
	f.listeners[l] = struct{}{}
	return l
}

func (l *listener) close() {
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	l.f.dropLocked(l)
}

func (f *feed) dropLocked(l *listener) {
	if _, ok := f.listeners[l]; ok {
		delete(f.listeners, l)
		close(l.c)
	}
}

func (f *feed) sendLocked(e Event) {
	f.lastID++
	e.ID, e.Time = f.lastID, time.Now().UTC().Truncate(time.Millisecond)
	for l := range f.listeners {
		select {
		case l.c <- e:
		default:
			f.dropLocked(l)
		}
	}
}

func (f *feed) run() {
	sub := f.hub.Subscribe()
	defer func() { sub.Close() }()
	look := time.NewTimer(time.Hour)
	defer look.Stop()
	soon := false // the timer runs for changes that are here already
	for {
		select {
		case <-f.stop:
			return
		case <-look.C:
			soon = false
			if again := f.look(); again > 0 {
				look.Reset(again)
			}
		case e, ok := <-sub.C:
			if !ok { // too much at once, so look at everything
				sub = f.hub.Subscribe()
				for _, v := range f.operator.Host.Jobs() {
					f.job(v)
				}
				e.Type = "port"
			}
			switch e.Type {
			case "port", "port_removed", "lights":
				if !soon {
					soon = true
					look.Reset(gather)
				}
			case "job":
				if v, ok := e.Data.(jobs.View); ok {
					f.job(v)
				}
			case "job_removed":
				if v, ok := e.Data.(jobs.View); ok {
					f.mu.Lock()
					delete(f.jobs, v.ID)
					f.mu.Unlock()
				}
			}
		}
	}
}

// look compares the ports with what was said about them. It returns when it
// has to look again although nothing changes.
func (f *feed) look() (again time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.listeners) == 0 {
		return 0
	}
	here := map[string]bool{}
	for _, p := range f.operator.Host.Ports() {
		here[p.ID] = true
		info, m := infoOf(f.operator, p), f.ports[p.ID]
		if m == nil {
			f.ports[p.ID] = newMemory(info)
			f.sendLocked(Event{Type: PortChanged, Port: &info})
			continue
		}
		if p.PowerLight != m.light {
			m.light, m.since = p.PowerLight, time.Now()
		}
		turned := ""
		if m.light != lightUnknown && m.light != m.info.PowerLight {
			if rest := lightTime - time.Since(m.since); rest > 0 {
				info.PowerLight = m.info.PowerLight
				if again == 0 || rest < again {
					again = rest
				}
			} else {
				if m.power != "" && m.power != m.light {
					turned = m.light
				}
				m.power = m.light
			}
		}
		if reflect.DeepEqual(info, m.info) {
			continue
		}
		m.info = info
		switch turned {
		case "on":
			f.sendLocked(Event{Type: PowerOn, Port: &info})
		case "off":
			f.sendLocked(Event{Type: PowerOff, Port: &info})
		}
		f.sendLocked(Event{Type: PortChanged, Port: &info})
	}
	for id, m := range f.ports {
		if !here[id] {
			delete(f.ports, id)
			f.sendLocked(Event{Type: PortRemoved, Port: &m.info})
		}
	}
	return again
}

// job tells about the start and the end. A short job may be over when it is
// seen for the first time, and the end may be seen more than once.
func (f *feed) job(v jobs.View) {
	f.mu.Lock()
	defer f.mu.Unlock()
	over, known := f.jobs[v.ID]
	if len(f.listeners) == 0 || v.State == jobs.Waiting || known && over == v.Over() {
		return
	}
	job := f.operator.JobOf(v)
	if !known && v.Started != nil {
		f.sendLocked(Event{Type: JobStarted, Job: &job})
	}
	if v.Over() {
		f.sendLocked(Event{Type: JobEnded, Job: &job})
	}
	f.jobs[v.ID] = v.Over()
}

/* ---- Event stream ---- */

var eventRoutes = []route{{"GET /events", auth.See, "", streamEvents}}

// checkTypes reports event types that do not exist.
func checkTypes(types []string) error {
	for _, t := range types {
		if !slices.Contains(EventTypes, t) {
			return bad("there is no event %q, only %s", t, strings.Join(EventTypes, ", "))
		}
	}
	return nil
}

func streamEvents(rq *request) error {
	types, port := []string{}, ""
	if list := rq.text("types", ""); list != "" {
		types = strings.Split(list, ",")
	}
	if name := rq.text("port", ""); name != "" {
		p, err := rq.FindPort(name)
		if err != nil {
			return err
		}
		port = p.ID
	}
	if err := rq.parameters(); err != nil {
		return err
	}
	if err := checkTypes(types); err != nil {
		return err
	}

	// Listen first, so nothing is lost between the state and the events
	l := rq.server.feed.listen()
	defer l.close()
	h := rq.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no") // nginx would collect the events
	rq.w.WriteHeader(http.StatusOK)
	out, connection := rq.output(), http.NewResponseController(rq.w)
	defer out.close()
	send := func(kind string, id uint64, v any) bool {
		raw, err := json.Marshal(v)
		if err != nil {
			return false
		}
		number := ""
		if id > 0 {
			number = fmt.Sprintf("id: %d\n", id)
		}
		_, err = fmt.Fprintf(out, "event: %s\n%sdata: %s\n\n", kind, number, raw)
		return err == nil && connection.Flush() == nil
	}
	if !send("hello", 0, map[string]any{"type": "hello", "ports": rq.allPorts(), "jobs": rq.Jobs()}) {
		return nil
	}
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		select {
		case <-rq.ctx.Done():
			return nil
		case <-ping.C:
			if _, err := out.Write([]byte(": still here\n\n")); err != nil || connection.Flush() != nil {
				return nil
			}
		case e, ok := <-l.C:
			if !ok {
				return nil // too slow, it connects again and gets the state
			}
			about := e.ports()
			if len(types) > 0 && !slices.Contains(types, e.Type) || port != "" && !slices.Contains(about, port) || !operate.MayOnAll(rq.Agent, auth.See, about) {
				continue
			}
			if !send(e.Type, e.ID, e) {
				return nil
			}
		}
	}
}

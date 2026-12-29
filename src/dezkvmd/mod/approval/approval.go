// Package approval asks people whether an agent may do something.
package approval

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
)

// Wait is how long somebody has to answer. Claude Code gives up on a tool after
// 60 seconds.
const Wait = 45 * time.Second

// Request is a question to everybody with the permission Need on the port.
type Request struct {
	ID          string    `json:"id"`
	Port        string    `json:"port"`
	Agent       string    `json:"agent"`
	User        string    `json:"user"`   // owner of the access token
	Action      string    `json:"action"` // what it wants to do, "press the power button"
	Warning     string    `json:"warning,omitempty"`
	Asked       time.Time `json:"asked"`
	SecondsLeft int       `json:"seconds_left"`

	answer chan answer
}

type answer struct {
	by    string
	allow bool
}

// Desk holds the open questions.
type Desk struct {
	hub  *events.Hub
	need string
	wait time.Duration

	mu   sync.Mutex
	open map[string]*Request
}

// New returns a desk. need is the permission of those who can answer.
func New(hub *events.Hub, need string) *Desk {
	return &Desk{hub: hub, need: need, wait: Wait, open: map[string]*Request{}}
}

// ErrUnknown is returned for a question that is not open any more.
var ErrUnknown = errors.New("this request is over already")

// Ask waits for the answer. It returns the name of who allowed it.
func (d *Desk) Ask(ctx context.Context, r Request) (by string, err error) {
	r.ID, r.Asked, r.answer = uuid.NewString(), time.Now().UTC(), make(chan answer, 1)
	d.mu.Lock()
	d.open[r.ID] = &r
	d.mu.Unlock()
	d.publish("approval", r.Port, r.view(d.wait))
	defer func() {
		d.mu.Lock()
		delete(d.open, r.ID)
		d.mu.Unlock()
		d.publish("approval_over", r.Port, map[string]any{"id": r.ID, "by": by, "allowed": err == nil})
	}()

	timer := time.NewTimer(d.wait)
	defer timer.Stop()
	select {
	case a := <-r.answer:
		if !a.allow {
			by = a.by
			return by, fmt.Errorf("%s did not allow it. Ask your user before you try again", a.by)
		}
		return a.by, nil
	case <-timer.C:
		return "", fmt.Errorf("nobody answered within %d seconds, so it was not done. A person has to allow this in the DezKVM page. Tell your user before you try again", int(d.wait.Seconds()))
	case <-ctx.Done():
		return "", context.Cause(ctx)
	}
}

func (d *Desk) publish(kind, port string, data any) {
	d.hub.Publish(events.Event{Type: kind, Port: port, Need: d.need, Data: data})
}

func (r Request) view(wait time.Duration) Request {
	r.answer = nil
	r.SecondsLeft = max(0, int((wait - time.Since(r.Asked)).Round(time.Second).Seconds()))
	return r
}

// Open lists the questions about ports that fit.
func (d *Desk) Open(fits func(port string) bool) []Request {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := []Request{}
	for _, r := range d.open {
		if fits(r.Port) {
			list = append(list, r.view(d.wait))
		}
	}
	return list
}

// Answer allows or refuses a request. may tells whether the user can do that
// for the port.
func (d *Desk) Answer(id, by string, allow bool, may func(port string) bool) (Request, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.open[id]
	if r == nil || !may(r.Port) {
		return Request{}, ErrUnknown
	}
	select {
	case r.answer <- answer{by, allow}:
		return r.view(d.wait), nil
	default:
		return Request{}, ErrUnknown // somebody else was faster
	}
}

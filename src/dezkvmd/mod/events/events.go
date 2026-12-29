package events

/*
	events - tells the open pages what changed

	Anything that changes publishes an event, every open page gets it over its
	websocket (/api/v1/events). A page that cannot keep up is disconnected; it
	connects again and gets the full state.
*/

import "sync"

// Event is sent to the page as JSON.
type Event struct {
	Type string `json:"type"`
	Port string `json:"port,omitempty"` // ID of the port unit it is about
	Data any    `json:"data,omitempty"`

	// Ports is set instead of Port if it is about more than one. Only users
	// who may see all of them get the event.
	Ports []string `json:"-"`

	// Need is the permission that a user has to have on the port instead of
	// seeing it, "" for that.
	Need string `json:"-"`

	// User is the ID of the only user who gets it, "" for everybody.
	User string `json:"-"`
}

// queueLength is how many events a page may be behind.
const queueLength = 64

// Hub hands events to all subscribers.
type Hub struct {
	mu   sync.Mutex
	subs map[*Subscription]struct{}
}

// Subscription receives events until it is closed. C is closed when the
// subscriber was too slow, or by Close.
type Subscription struct {
	C   <-chan Event
	c   chan Event
	hub *Hub
}

// NewHub returns an empty hub.
func NewHub() *Hub {
	return &Hub{subs: map[*Subscription]struct{}{}}
}

// Subscribe starts receiving events.
func (h *Hub) Subscribe() *Subscription {
	c := make(chan Event, queueLength)
	s := &Subscription{C: c, c: c, hub: h}
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
}

// Close stops receiving. It may be called more than once.
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	s.hub.dropLocked(s)
}

func (h *Hub) dropLocked(s *Subscription) {
	if _, ok := h.subs[s]; ok {
		delete(h.subs, s)
		close(s.c)
	}
}

// Publish sends the event to every subscriber. It never blocks.
func (h *Hub) Publish(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		select {
		case s.c <- e:
		default:
			h.dropLocked(s)
		}
	}
}

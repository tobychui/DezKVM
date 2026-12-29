package activity

/*
	activity - what users and agents did on the port units and on the host

	The newest entries stay in memory and in the settings file. They are written
	together now and then, because an agent makes many and an SD card does not
	like that. An action that repeats is one entry with a count.
*/

import (
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strconv"
	"sync"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/db"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
)

const (
	// Bucket holds the entries. It is not part of a backup.
	Bucket = "activity"

	keep       = 2000
	writeEvery = 10 * time.Second
	// sameWithin is how long after the last time an action still counts as
	// repeated.
	sameWithin = 10 * time.Minute
)

// Entry is one thing that somebody did.
type Entry struct {
	ID      uint64    `json:"id"`
	Time    time.Time `json:"time"`
	User    string    `json:"user"`              // name
	Agent   string    `json:"agent,omitempty"`   // name of the access token, if an agent or a script did it for the user
	Script  bool      `json:"script,omitempty"`  // it was a script
	Port    string    `json:"port,omitempty"`    // ID of the port unit
	Other   string    `json:"other,omitempty"`   // ID of a second one, if Action names it
	Action  string    `json:"action"`            // a sentence without the dot
	Problem string    `json:"problem,omitempty"` // why it did not work
	Count   int       `json:"count"`
	Last    time.Time `json:"last"` // the last of Count times
}

func (e Entry) same(o Entry) bool {
	return e.User == o.User && e.Agent == o.Agent && e.Script == o.Script && e.Port == o.Port && e.Other == o.Other && e.Action == o.Action && e.Problem == o.Problem
}

// Log holds the entries.
type Log struct {
	db  *db.DB
	hub *events.Hub

	mu      sync.Mutex
	entries []Entry // the oldest first
	next    uint64
	changed map[string]any // not written yet
	dropped []string

	stop chan struct{}
	done sync.WaitGroup
	now  func() time.Time // swappable in tests
}

func key(id uint64) string { return fmt.Sprintf("%016x", id) }

// Open reads the stored entries. hub hears of every new one.
func Open(d *db.DB, hub *events.Hub) (*Log, error) {
	l := &Log{db: d, hub: hub, next: 1, changed: map[string]any{}, stop: make(chan struct{}), now: time.Now}
	err := d.Each(Bucket, func(k string, value json.RawMessage) error {
		var e Entry
		id, err := strconv.ParseUint(k, 16, 64)
		if err != nil || json.Unmarshal(value, &e) != nil {
			l.dropped = append(l.dropped, k)
			return nil
		}
		e.ID = id
		l.entries = append(l.entries, e)
		l.next = id + 1
		return nil
	})
	if err != nil {
		return nil, err
	}
	l.done.Go(func() {
		ticker := time.NewTicker(writeEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				l.write()
			case <-l.stop:
				l.write()
				return
			}
		}
	})
	return l, nil
}

// Close writes what is left.
func (l *Log) Close() {
	close(l.stop)
	l.done.Wait()
}

func (l *Log) write() {
	l.mu.Lock()
	changed, dropped := l.changed, l.dropped
	l.changed, l.dropped = map[string]any{}, nil
	l.mu.Unlock()
	if len(changed)+len(dropped) == 0 {
		return
	}
	if err := l.db.Change(Bucket, changed, dropped...); err != nil {
		log.Println("The activity log could not be written:", err)
	}
}

// Add puts an entry at the end. ID and times are filled in.
func (l *Log) Add(e Entry) {
	l.mu.Lock()
	e.Time = l.now().UTC()
	e.Last, e.Count = e.Time, 1
	// Others may have done something in between, but not on this port
	for i := len(l.entries) - 1; i >= 0 && i >= len(l.entries)-20; i-- {
		last := &l.entries[i]
		if last.Port != e.Port {
			continue
		}
		if last.same(e) && e.Time.Sub(last.Last) < sameWithin {
			last.Count++
			last.Last = e.Time
			e = *last
		}
		break
	}
	if e.Count == 1 {
		e.ID = l.next
		l.next++
		l.entries = append(l.entries, e)
	}
	l.changed[key(e.ID)] = e
	if extra := len(l.entries) - keep; extra > 0 {
		for _, old := range l.entries[:extra] {
			delete(l.changed, key(old.ID))
			l.dropped = append(l.dropped, key(old.ID))
		}
		l.entries = slices.Clone(l.entries[extra:])
	}
	l.mu.Unlock()
	if l.hub != nil {
		l.hub.Publish(events.Event{Type: "activity", Port: e.Port, Data: e})
	}
}

// List returns at most limit entries that fit, the newest first. before is the
// ID of the last entry that was already shown, 0 for the start.
func (l *Log) List(before uint64, limit int, fits func(Entry) bool) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	list := []Entry{}
	for _, e := range slices.Backward(l.entries) {
		if len(list) == limit {
			break
		}
		if (before == 0 || e.ID < before) && fits(e) {
			list = append(list, e)
		}
	}
	return list
}

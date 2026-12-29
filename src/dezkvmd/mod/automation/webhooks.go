package automation

/*
	webhooks.go - tells other programs about events, by calling an address

	An admin adds an address in the settings. DezKVM then sends every event of
	the chosen kinds there as a POST request with JSON. The request is signed
	with the secret of the webhook, so the other side can check that it comes
	from here.

	Every webhook has a queue and a worker of its own, so one address that does
	not answer holds up nothing else.
*/

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// WebhookBucket is where they are stored. Backups may have been made
	// before there was one.
	WebhookBucket = "webhooks"

	maxWebhooks  = 20
	maxQueue     = 100
	answerWithin = 10 * time.Second
)

// retryAfter are the pauses before an event is sent again.
var retryAfter = []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute}

// Webhook is an address that gets events.
type Webhook struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	URL    string   `json:"url"`
	Events []string `json:"events"`          // of EventTypes
	Ports  []string `json:"ports,omitempty"` // IDs, all if empty
	Secret string   `json:"secret,omitempty"`
}

// Delivery is how sending an event went.
type Delivery struct {
	Time    time.Time `json:"time"`
	Event   string    `json:"event"`
	Problem string    `json:"problem,omitempty"`
	Again   bool      `json:"again,omitempty"` // it is sent again soon
}

// WebhookView is what the page shows, without the secret.
type WebhookView struct {
	Webhook
	Last    *Delivery `json:"last,omitempty"`
	Waiting int       `json:"waiting,omitempty"` // events
}

// ErrNoWebhook is for IDs that do not exist (any more).
var ErrNoWebhook = errors.New("this webhook does not exist any more")

// Webhooks sends the events.
type Webhooks struct {
	options Options
	feed    *feed
	client  *http.Client
	ctx     context.Context
	cancel  context.CancelFunc
	over    sync.WaitGroup

	mu       sync.Mutex
	list     map[string]*hook
	listener *listener // while there is a webhook
}

// hook is a webhook at work.
type hook struct {
	Webhook
	queue chan Event
	stop  context.CancelFunc

	mu   sync.Mutex
	last *Delivery
}

func openWebhooks(o Options, f *feed) (*Webhooks, error) {
	w := &Webhooks{options: o, feed: f, list: map[string]*hook{}, client: &http.Client{
		Timeout: answerWithin,
		// The signature is for this address only
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	w.ctx, w.cancel = context.WithCancel(context.Background())
	if err := w.Reload(); err != nil {
		w.cancel()
		return nil, err
	}
	return w, nil
}

// Reload starts with what is stored now, after a backup was restored.
func (w *Webhooks) Reload() error {
	stored := []Webhook{}
	err := w.options.DB.Each(WebhookBucket, func(id string, raw json.RawMessage) error {
		var h Webhook
		if json.Unmarshal(raw, &h) != nil || h.ID != id {
			w.options.Log("The webhook %s cannot be read, it is left out", id)
			return nil
		}
		stored = append(stored, h)
		return nil
	})
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for id := range w.list {
		w.stopLocked(id)
	}
	for _, h := range stored {
		w.startLocked(h)
	}
	return nil
}

// CheckBackup checks the webhooks of a backup, by their IDs.
func CheckBackup(bucket map[string]json.RawMessage) error {
	for id, raw := range bucket {
		var h Webhook
		if json.Unmarshal(raw, &h) != nil || h.ID != id || h.Secret == "" || checkWebhook(h) != nil {
			return fmt.Errorf("the backup has an unusable webhook %s", id)
		}
	}
	return nil
}

func (w *Webhooks) close() {
	w.cancel()
	w.mu.Lock()
	if w.listener != nil {
		w.listener.close()
	}
	w.mu.Unlock()
	w.over.Wait()
}

func (w *Webhooks) startLocked(stored Webhook) {
	h := &hook{Webhook: stored, queue: make(chan Event, maxQueue)}
	var ctx context.Context
	ctx, h.stop = context.WithCancel(w.ctx)
	w.list[h.ID] = h
	w.over.Go(func() { w.work(ctx, h) })
	if w.listener == nil {
		w.listener = w.feed.listen()
		l := w.listener
		w.over.Go(func() { w.handOut(l) })
	}
}

// handOut puts the events into the queues.
func (w *Webhooks) handOut(l *listener) {
	for {
		for e := range l.C {
			w.mu.Lock()
			for _, h := range w.list {
				if h.wants(e) {
					h.put(e)
				}
			}
			w.mu.Unlock()
		}
		// It was closed, because of too much at once or for good
		w.mu.Lock()
		if w.listener != l || w.ctx.Err() != nil {
			w.mu.Unlock()
			return
		}
		l = w.feed.listen()
		w.listener = l
		w.mu.Unlock()
	}
}

func (h *hook) wants(e Event) bool {
	if !slices.Contains(h.Events, e.Type) {
		return false
	}
	return len(h.Ports) == 0 || slices.ContainsFunc(e.ports(), func(id string) bool { return slices.Contains(h.Ports, id) })
}

func (h *hook) put(e Event) {
	select {
	case h.queue <- e:
	default:
		h.note(Delivery{Event: e.Type, Problem: fmt.Sprintf("left out, because %d events are waiting already", maxQueue)})
	}
}

func (h *hook) note(d Delivery) {
	d.Time = time.Now().UTC()
	h.mu.Lock()
	h.last = &d
	h.mu.Unlock()
}

// work sends the events of one webhook, in their order.
func (w *Webhooks) work(ctx context.Context, h *hook) {
	down := false // after an event was given up, the next ones get one try each
	for {
		var e Event
		select {
		case <-ctx.Done():
			return
		case e = <-h.queue:
		}
		for try := 0; ; try++ {
			again, err := w.send(ctx, h.Webhook, e)
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				h.note(Delivery{Event: e.Type})
				down = false
				break
			}
			if again = again && !down && try < len(retryAfter); !again {
				h.note(Delivery{Event: e.Type, Problem: err.Error()})
				down = true
				break
			}
			h.note(Delivery{Event: e.Type, Problem: err.Error(), Again: true})
			select {
			case <-ctx.Done():
				return
			case <-time.After(retryAfter[try]):
			}
		}
	}
}

// send sends one event. again tells whether it may work later.
func (w *Webhooks) send(ctx context.Context, h Webhook, e Event) (again bool, err error) {
	content, err := json.Marshal(struct {
		Event
		Host string `json:"host"`
	}{e, w.options.HostName()})
	if err != nil {
		return false, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(content))
	if err != nil {
		return false, errors.New("the address cannot be used")
	}
	sign := hmac.New(sha256.New, []byte(h.Secret))
	sign.Write(content)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "DezKVM")
	r.Header.Set("X-DezKVM-Event", e.Type)
	r.Header.Set("X-DezKVM-Signature", "sha256="+hex.EncodeToString(sign.Sum(nil)))
	answer, err := w.client.Do(r)
	if err != nil {
		var wrapped *url.Error // its text has the address, which may be a secret
		if errors.As(err, &wrapped) {
			if wrapped.Timeout() {
				return true, fmt.Errorf("no answer within %.0f seconds", answerWithin.Seconds())
			}
			err = wrapped.Err
		}
		return true, err
	}
	defer answer.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(answer.Body, 64<<10))
	switch code := answer.StatusCode; {
	case code < 300:
		return false, nil
	case code < 400:
		return false, fmt.Errorf("the answer sends to another address (%s), enter that one", answer.Status)
	default:
		return code >= 500 || code == http.StatusRequestTimeout || code == http.StatusTooManyRequests, fmt.Errorf("the answer was %s", answer.Status)
	}
}

/* ---- For the page ---- */

// List returns all webhooks by name.
func (w *Webhooks) List() []WebhookView {
	w.mu.Lock()
	defer w.mu.Unlock()
	list := []WebhookView{}
	for _, h := range w.list {
		h.mu.Lock()
		v := WebhookView{Webhook: h.Webhook, Last: h.last, Waiting: len(h.queue)}
		h.mu.Unlock()
		v.Secret = ""
		list = append(list, v)
	}
	slices.SortFunc(list, func(a, b WebhookView) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return list
}

func checkWebhook(h Webhook) error {
	if h.Name == "" || utf8.RuneCountInString(h.Name) > 60 {
		return errors.New("a webhook needs a name of up to 60 characters")
	}
	address, err := url.Parse(h.URL)
	if err != nil || address.Scheme != "http" && address.Scheme != "https" || address.Hostname() == "" || len(h.URL) > 2000 {
		return errors.New("the address has to start with http:// or https://")
	}
	if len(h.Events) == 0 {
		return errors.New("choose at least one event")
	}
	return checkTypes(h.Events)
}

// Add stores a webhook and starts it. Only this answer has the secret.
func (w *Webhooks) Add(h Webhook) (Webhook, error) {
	h.Name, h.URL = strings.TrimSpace(h.Name), strings.TrimSpace(h.URL)
	if err := checkWebhook(h); err != nil {
		return Webhook{}, err
	}
	id, secret := make([]byte, 8), make([]byte, 32)
	_, _ = rand.Read(id)
	_, _ = rand.Read(secret)
	h.ID, h.Secret = hex.EncodeToString(id), hex.EncodeToString(secret)
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.list) >= maxWebhooks {
		return Webhook{}, fmt.Errorf("there can be at most %d webhooks", maxWebhooks)
	}
	for _, other := range w.list {
		if strings.EqualFold(other.Name, h.Name) {
			return Webhook{}, errors.New("there is a webhook with this name already")
		}
	}
	if err := w.options.DB.Put(WebhookBucket, h.ID, h); err != nil {
		return Webhook{}, err
	}
	w.startLocked(h)
	return h, nil
}

// Delete removes a webhook. Events that wait are not sent any more.
func (w *Webhooks) Delete(id string) (Webhook, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	h := w.list[id]
	if h == nil {
		return Webhook{}, ErrNoWebhook
	}
	if err := w.options.DB.Delete(WebhookBucket, id); err != nil {
		return Webhook{}, err
	}
	w.stopLocked(id)
	return h.Webhook, nil
}

func (w *Webhooks) stopLocked(id string) {
	w.list[id].stop()
	delete(w.list, id)
	if len(w.list) == 0 {
		w.listener.close()
		w.listener = nil
	}
}

// Test sends an event of its own kind right away and returns how it went.
func (w *Webhooks) Test(ctx context.Context, id string) (Delivery, error) {
	w.mu.Lock()
	h := w.list[id]
	w.mu.Unlock()
	if h == nil {
		return Delivery{}, ErrNoWebhook
	}
	d := Delivery{Event: testEvent}
	if _, err := w.send(ctx, h.Webhook, Event{Type: testEvent, Time: time.Now().UTC().Truncate(time.Millisecond)}); err != nil {
		d.Problem = err.Error()
	}
	h.note(d)
	h.mu.Lock()
	defer h.mu.Unlock()
	return *h.last, nil
}

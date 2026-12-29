package events

import "testing"

func TestPublishAndSlowSubscriber(t *testing.T) {
	h := NewHub()
	h.Publish(Event{Type: "nobody listens"})

	fast, slow := h.Subscribe(), h.Subscribe()
	for i := 0; i < queueLength+1; i++ {
		h.Publish(Event{Type: "port", Port: "a"})
		if e := <-fast.C; e.Port != "a" {
			t.Fatalf("event %+v", e)
		}
	}
	got := 0
	for range slow.C { // ends because the hub closed it
		got++
	}
	if got != queueLength {
		t.Fatalf("slow subscriber got %d events before it was dropped", got)
	}
	slow.Close() // closing twice is fine

	fast.Close()
	h.Publish(Event{Type: "after close"})
	if _, open := <-fast.C; open {
		t.Fatal("event after Close")
	}
}

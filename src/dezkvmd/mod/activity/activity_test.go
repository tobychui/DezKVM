package activity

import (
	"path/filepath"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/db"
)

func all(Entry) bool { return true }

func TestLog(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l, err := Open(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	l.now = func() time.Time { return now }
	look := Entry{User: "anna", Agent: "Claude", Port: "1", Action: "Looked at the screen"}
	l.Add(look)
	now = now.Add(time.Minute)
	l.Add(Entry{User: "ben", Port: "2", Action: "Pressed the power button"})
	l.Add(look)
	got := l.List(0, 10, all)
	if len(got) != 2 || got[0].Port != "2" || got[1].Count != 2 || got[1].Last.Sub(got[1].Time) != time.Minute {
		t.Fatalf("repeated: %+v", got)
	}
	l.Add(Entry{User: "anna", Agent: "Claude", Port: "1", Action: "Clicked"})
	l.Add(look)
	now = now.Add(sameWithin)
	l.Add(look)
	if got = l.List(0, 10, all); len(got) != 5 {
		t.Fatalf("%d entries, want 5: %+v", len(got), got)
	}
	if got := l.List(got[1].ID, 1, func(e Entry) bool { return e.Port == "1" }); len(got) != 1 || got[0].Action != "Clicked" {
		t.Fatalf("next page: %+v", got)
	}

	for n := range keep {
		l.Add(Entry{User: "x", Action: "n", Port: string(rune('a' + n%2))})
		l.Add(Entry{User: "x", Action: "m", Port: string(rune('a' + n%2))})
	}
	l.Close()
	if l, err = Open(d, nil); err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got = l.List(0, 2*keep, all)
	if len(got) != keep || got[0].ID != 5+2*keep || got[0].Action != "m" {
		t.Fatalf("after a restart: %d entries, the newest %+v", len(got), got[0])
	}
	l.Add(Entry{Action: "one more"})
	if got := l.List(0, 1, all); got[0].ID != 6+2*keep {
		t.Fatalf("the IDs start again: %+v", got)
	}
}

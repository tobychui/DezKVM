package jobs

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/events"
)

func TestJobReportsProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := events.NewHub()
		sub := hub.Subscribe()
		m := New(hub)
		j := m.Start(Options{Kind: Copy, Title: "a.txt", Ports: []string{"A", "B"}, User: "me", Total: 100}, func(ctx context.Context, j *Job) error {
			j.Step("writing", "a.txt")
			for range 10 {
				time.Sleep(time.Second)
				j.Wrote(10)
			}
			if v := j.View(); v.Percent != 50 || v.SpeedBps != 10 || v.SecondsLeft != 10 || v.State != Running {
				t.Errorf("half way: %+v", v)
			}
			time.Sleep(time.Second)
			j.Checked(100)
			j.Result("a.txt")
			return nil
		})
		if err := j.Wait(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		sub.Close()
		var seen []View
		for e := range sub.C {
			if e.Type != "job" || len(e.Ports) != 2 {
				t.Errorf("event %+v", e)
			}
			seen = append(seen, e.Data.(View))
		}
		last := seen[len(seen)-1]
		if len(seen) < 10 || len(seen) > 14 || last.State != Done || last.Percent != 100 || last.FilesDone != 1 || last.Step != "" {
			t.Errorf("%d events, the last: %+v", len(seen), last)
		}
		if got := j.Results(); len(got) != 1 || got[0] != "a.txt" {
			t.Errorf("results %v", got)
		}
	})
}

func TestQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(events.NewHub())
		var order []string
		start := func(name string, seconds int, queue bool, ports ...string) *Job {
			return m.Start(Options{Title: name, Ports: ports, Queue: queue}, func(ctx context.Context, j *Job) error {
				order = append(order, name)
				select {
				case <-time.After(time.Duration(seconds) * time.Second):
				case <-ctx.Done():
					return context.Cause(ctx)
				}
				return nil
			})
		}
		start("AB", 10, true, "A", "B")
		synctest.Wait()
		bc := start("BC", 10, true, "B", "C") // waits for AB
		synctest.Wait()
		start("CD", 1, true, "C", "D") // waits for BC, although C is free now
		synctest.Wait()
		start("E", 1, true, "E")
		synctest.Wait()
		start("A now", 1, false, "A") // has its drive already
		synctest.Wait()
		if got := fmt.Sprint(order); got != "[AB E A now]" {
			t.Errorf("started %s", got)
		}
		if err := m.Cancel(bc.View().ID, "other"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if v := bc.View(); v.State != Cancelled || v.Message != "Cancelled by other" || v.Started != nil {
			t.Errorf("cancelled while waiting: %+v", v)
		}
		if got := fmt.Sprint(order); got != "[AB E A now CD]" {
			t.Errorf("after the cancel %s", got)
		}
		m.Close()
		if v := m.List(); len(v) != 5 || v[4].State != Failed || v[4].Message != "dezkvmd was stopped" {
			t.Errorf("after the end: %+v", v)
		}
	})
}

func TestEnds(t *testing.T) {
	m := New(events.NewHub())
	bad := m.Start(Options{}, func(context.Context, *Job) error { return errors.New("no space") })
	if err := bad.Wait(); err == nil || bad.View().State != Failed || bad.View().Message != "no space" {
		t.Errorf("%v, %+v", err, bad.View())
	}
	partly := m.Start(Options{}, func(_ context.Context, j *Job) error {
		j.Problem("a", "unreadable")
		j.Update(func(v *View) { v.Message = "1 of 2 files" })
		return nil
	})
	if err := partly.Wait(); err == nil || partly.View().State != Failed || partly.View().Message != "1 of 2 files" {
		t.Errorf("%v, %+v", err, partly.View())
	}
	// Ended jobs are taken off the list, by hand and by themselves
	if err := m.Cancel(bad.View().ID, "me"); err != nil || len(m.List()) != 1 {
		t.Errorf("%v, %d left", err, len(m.List()))
	}
	for range keepFinished + 5 {
		_ = m.Start(Options{}, func(context.Context, *Job) error { return nil }).Wait()
	}
	if n := len(m.List()); n > keepFinished+1 {
		t.Errorf("%d jobs are kept", n)
	}
	if _, err := m.Get("nothing"); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
	// Nothing starts after the end
	m.Close()
	late := m.Start(Options{}, func(ctx context.Context, _ *Job) error { t.Error("ran"); return nil })
	if err := late.Wait(); !errors.Is(err, errShutdown) {
		t.Error(err)
	}
}

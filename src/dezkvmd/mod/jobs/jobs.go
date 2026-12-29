package jobs

/*
	jobs - long work with progress: writing images and copying files

	A job runs in the background and goes on when the page is closed. Its state
	goes to the open pages as "job" events. The last finished jobs stay in the
	list, so the result can still be read later.

	A job names the ports whose drives it needs. With Queue set it waits until
	earlier jobs are done with them.
*/

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/events"
)

// State of a job.
type State string

const (
	Waiting   State = "waiting"
	Running   State = "running"
	Done      State = "done"
	Failed    State = "failed"
	Cancelled State = "cancelled"
)

// Kind of a job.
type Kind string

const (
	Image Kind = "image" // writes an image to a drive
	Copy  Kind = "copy"  // copies files
	Move  Kind = "move"  // copies files and deletes the originals
)

const (
	keepFinished = 20
	keepProblems = 50
	keepResults  = 10000
	// publishEvery bounds how often the progress is sent
	publishEvery = 500 * time.Millisecond
)

// Problem is something that did not work, while the job went on.
type Problem struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// View is what the page gets to know about a job.
type View struct {
	ID    string   `json:"id"`
	Kind  Kind     `json:"kind"`
	Title string   `json:"title"` // the image or the copied files
	Ports []string `json:"ports"` // the ports whose drives it uses, for a copy: from, to
	User  string   `json:"user"`  // who started it
	State State    `json:"state"`

	Step     string `json:"step,omitempty"` // what it is doing now, e.g. "writing"
	Item     string `json:"item,omitempty"` // the current file
	TotalB   int64  `json:"total_b"`        // 0 if not known
	WrittenB int64  `json:"written_b"`
	CheckedB int64  `json:"checked_b"` // read back and compared

	Files     int       `json:"files,omitempty"`
	FilesDone int       `json:"files_done,omitempty"`
	Skipped   int       `json:"skipped,omitempty"` // existed already
	Problems  []Problem `json:"problems,omitempty"`
	Message   string    `json:"message,omitempty"` // why it failed, or a note

	Percent     float64    `json:"percent"`      // -1 if not known
	SpeedBps    int64      `json:"speed_bps"`    // written and read back
	SecondsLeft int64      `json:"seconds_left"` // -1 if not known
	Created     time.Time  `json:"created"`
	Started     *time.Time `json:"started,omitempty"`
	Ended       *time.Time `json:"ended,omitempty"`
}

// Over reports whether the job has ended.
func (v View) Over() bool { return v.State != Waiting && v.State != Running }

// Options describe a new job.
type Options struct {
	Kind  Kind
	Title string
	Ports []string
	User  string
	Total int64 // bytes, 0 if not known
	Queue bool  // wait for earlier jobs with the same ports
}

// Job is one piece of work.
type Job struct {
	manager *Manager
	ctx     context.Context
	cancel  context.CancelCauseFunc
	done    chan struct{}
	changed chan struct{}
	queue   bool

	mu      sync.Mutex
	view    View
	results []string
	err     error
}

// Manager runs jobs.
type Manager struct {
	hub  *events.Hub
	wait sync.WaitGroup

	mu     sync.Mutex
	jobs   []*Job // in the order they were started
	lastID int64
	closed bool
}

var (
	errCancelled = errors.New("it was cancelled")
	errShutdown  = errors.New("dezkvmd was stopped")

	// ErrUnknown is returned for a job that is not in the list.
	ErrUnknown = errors.New("there is no such job")
)

// New returns a manager that publishes the progress to the hub.
func New(hub *events.Hub) *Manager {
	// Goes on counting after a restart, so an old page never mixes up two jobs
	return &Manager{hub: hub, lastID: time.Now().Unix()}
}

// Start runs work in the background. The job is cancelled through ctx. After
// that, context.Cause tells why.
func (m *Manager) Start(o Options, work func(ctx context.Context, j *Job) error) *Job {
	ctx, cancel := context.WithCancelCause(context.Background())
	j := &Job{
		manager: m, ctx: ctx, cancel: cancel, queue: o.Queue,
		done: make(chan struct{}), changed: make(chan struct{}, 1),
	}
	m.mu.Lock()
	m.lastID++
	j.view = View{
		ID: strconv.FormatInt(m.lastID, 36), Kind: o.Kind, Title: o.Title, Ports: slices.Clone(o.Ports), User: o.User,
		State: Waiting, TotalB: o.Total, Percent: -1, SecondsLeft: -1, Created: time.Now(),
	}
	m.jobs = append(m.jobs, j)
	dropped := m.trimLocked()
	closed := m.closed
	m.wait.Add(1)
	m.mu.Unlock()
	if closed {
		cancel(errShutdown)
	}
	for _, old := range dropped {
		m.publish("job_removed", old.View())
	}

	finished := make(chan struct{})
	go func() {
		defer close(finished)
		j.report()
	}()
	go func() {
		defer m.wait.Done()
		err := j.waitTurn()
		if err == nil {
			j.Update(func(v *View) {
				now := time.Now()
				v.State, v.Started = Running, &now
			})
			err = work(ctx, j)
		}
		j.end(err)
		close(j.done)
		<-finished
		cancel(nil)
	}()
	return j
}

// trimLocked forgets the oldest finished jobs. Caller holds m.mu.
func (m *Manager) trimLocked() (dropped []*Job) {
	finished := 0
	for k := len(m.jobs) - 1; k >= 0; k-- {
		if !m.jobs[k].View().Over() {
			continue
		}
		if finished++; finished > keepFinished {
			dropped = append(dropped, m.jobs[k])
			m.jobs = slices.Delete(m.jobs, k, k+1)
		}
	}
	return dropped
}

// waitTurn returns when no earlier job needs the same drives.
func (j *Job) waitTurn() error {
	for {
		before := j.manager.blocking(j)
		if before == nil {
			return context.Cause(j.ctx)
		}
		select {
		case <-before.done:
		case <-j.ctx.Done():
			return context.Cause(j.ctx)
		}
	}
}

func (m *Manager) blocking(j *Job) *Job {
	if !j.queue {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, other := range m.jobs {
		if other == j {
			return nil
		}
		v := other.View()
		if !v.Over() && slices.ContainsFunc(v.Ports, func(port string) bool { return slices.Contains(j.view.Ports, port) }) {
			return other
		}
	}
	return nil
}

func (j *Job) end(err error) {
	j.Update(func(v *View) {
		now := time.Now()
		v.Ended, v.Item, v.Step = &now, "", ""
		j.err = err
		switch {
		case err == nil:
			v.State = Done
			if len(v.Problems) > 0 {
				v.State = Failed
				j.err = errors.New(v.Message)
			}
		case errors.Is(context.Cause(j.ctx), errCancelled):
			v.State, j.err = Cancelled, errCancelled
		default:
			v.State, v.Message = Failed, err.Error()
		}
	})
}

// report publishes the progress until the job has ended.
func (j *Job) report() {
	for {
		j.manager.publish("job", j.View())
		select {
		case <-time.After(publishEvery):
		case <-j.done:
			j.manager.publish("job", j.View())
			return
		}
		select {
		case <-j.changed:
		case <-j.done:
			j.manager.publish("job", j.View())
			return
		}
	}
}

func (m *Manager) publish(kind string, v View) {
	m.hub.Publish(events.Event{Type: kind, Ports: v.Ports, Data: v})
}

/* ---- For the work ---- */

// Update changes what is known about the job.
func (j *Job) Update(change func(v *View)) {
	j.mu.Lock()
	change(&j.view)
	j.mu.Unlock()
	select {
	case j.changed <- struct{}{}:
	default:
	}
}

// Step tells what the job is doing now. item may be empty.
func (j *Job) Step(step, item string) {
	j.Update(func(v *View) { v.Step, v.Item = step, item })
}

// Wrote counts bytes that were written.
func (j *Job) Wrote(n int64) { j.Update(func(v *View) { v.WrittenB += n }) }

// Checked counts bytes that were read back.
func (j *Job) Checked(n int64) { j.Update(func(v *View) { v.CheckedB += n }) }

// Result adds a finished file to the list of the job.
func (j *Job) Result(name string) {
	j.Update(func(v *View) {
		v.FilesDone++
		if len(j.results) < keepResults {
			j.results = append(j.results, name)
		}
	})
}

// Problem notes something that did not work while the job goes on. A job with
// problems ends as failed.
func (j *Job) Problem(name, reason string) {
	j.Update(func(v *View) {
		if len(v.Problems) < keepProblems {
			v.Problems = append(v.Problems, Problem{name, reason})
		}
	})
}

/* ---- For everybody else ---- */

// View returns the current state with the numbers that follow from it.
func (j *Job) View() View {
	j.mu.Lock()
	v := j.view
	v.Problems = slices.Clone(v.Problems)
	j.mu.Unlock()

	// Everything is written and then read back
	did, all := v.WrittenB+v.CheckedB, 2*v.TotalB
	v.Percent, v.SecondsLeft = -1, -1
	if v.State == Done {
		v.Percent = 100
	} else if all > 0 {
		v.Percent = min(100, float64(did)/float64(all)*100)
	}
	if v.Started != nil {
		until := time.Now()
		if v.Ended != nil {
			until = *v.Ended
		}
		if seconds := until.Sub(*v.Started).Seconds(); seconds > 0 {
			v.SpeedBps = int64(float64(did) / seconds)
			if v.State == Running && seconds > 3 && v.SpeedBps > 0 && all > 0 {
				v.SecondsLeft = max(0, (all-did)/v.SpeedBps)
			}
		}
	}
	return v
}

// Context ends when the job is cancelled or over.
func (j *Job) Context() context.Context { return j.ctx }

// Results lists the finished files.
func (j *Job) Results() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.results)
}

// Wait returns when the job has ended, with the reason if it did not work.
func (j *Job) Wait() error {
	<-j.done
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.err
}

// List returns all jobs, the newest first.
func (m *Manager) List() []View {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]View, 0, len(m.jobs))
	for _, j := range slices.Backward(m.jobs) {
		list = append(list, j.View())
	}
	return list
}

// Get returns a job by its ID.
func (m *Manager) Get(id string) (*Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.view.ID == id { // never changes
			return j, nil
		}
	}
	return nil, ErrUnknown
}

// Cancel ends a job. One that is over already is taken off the list.
func (m *Manager) Cancel(id, user string) error {
	j, err := m.Get(id)
	if err != nil {
		return err
	}
	if v := j.View(); !v.Over() {
		if user != "" && user != v.User {
			j.Update(func(v *View) { v.Message = fmt.Sprintf("Cancelled by %s", user) })
		}
		j.cancel(errCancelled)
		return nil
	}
	m.mu.Lock()
	m.jobs = slices.DeleteFunc(m.jobs, func(o *Job) bool { return o == j })
	m.mu.Unlock()
	m.publish("job_removed", j.View())
	return nil
}

// Close cancels all jobs and waits for them.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, j := range m.jobs {
		j.cancel(errShutdown)
	}
	m.mu.Unlock()
	m.wait.Wait()
}

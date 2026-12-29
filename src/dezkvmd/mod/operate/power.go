package operate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/approval"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

// PowerActions are the choices of Power.
var PowerActions = []string{"press", "hold", "reset"}

// allowed asks a person, unless the token does without.
func (c *Call) allowed(ctx context.Context, action, warning string) error {
	if c.Agent.Token.NoApproval {
		return nil
	}
	by, err := c.Approvals.Ask(ctx, approval.Request{Port: c.Port.ID, Agent: c.Agent.Token.Name, User: c.Agent.Owner.Name, Action: action, Warning: warning})
	if err != nil {
		return coded{NotAllowed, err}
	}
	c.Action += ", allowed by " + by
	if !c.Auth.HasToken(c.Agent.Token.ID) {
		return errors.New("the access token was deleted meanwhile")
	}
	return c.Unit.Desk().MayWork() // somebody may have stopped the agents
}

// Power presses a button on the front of the computer.
func (c *Call) Power(ctx context.Context, action string) error {
	c.Action = "Used the power buttons"
	if err := c.Port.needs(settings.Power); err != nil {
		return err
	}
	button, done, what, warning := "power_click", "Pressed the power button", "press the power button", ""
	// The light stays off if its cable is not connected
	if c.Port.PowerLight == "on" || c.Port.Picture == "ok" {
		warning = "The computer is on, so this asks it to shut down or sleep."
	}
	switch action {
	case "press":
	case "hold":
		button, done, what = "power_hold", "Held the power button for 6 seconds", "hold the power button for 6 seconds"
		warning = "This switches the computer off at once. Unsaved work is lost."
	case "reset":
		button, done, what = "reset_click", "Pressed the reset button", "press the reset button"
		warning = "This restarts the computer at once. Unsaved work is lost."
	default:
		return oneOf("action", action, PowerActions...)
	}
	c.Action = done
	if err := c.allowed(ctx, what, warning); err != nil {
		return err
	}
	return c.Host.PressButton(c.Port.ID, button)
}

// WriteImage starts to write an image of the library to the USB drive.
func (c *Call) WriteImage(ctx context.Context, name string) (Job, error) {
	c.Action = "Wrote a disk image to the USB drive"
	if err := c.Port.needs(settings.Drive); err != nil {
		return Job{}, err
	}
	if err := c.hasImage(name); err != nil {
		return Job{}, err
	}
	c.Action = "Started to write " + name + " to the USB drive"
	if c.Port.Drive != "kvm" {
		return Job{}, fail(DriveAway, "the USB drive is not connected to the KVM, switch it there first")
	}
	if err := c.allowed(ctx, "write "+name+" to the USB drive", "This erases everything on the drive."); err != nil {
		return Job{}, err
	}
	job, err := c.Host.WriteImage(c.Port.ID, name, c.Who())
	if err != nil {
		return Job{}, c.notStarted(err)
	}
	return c.JobOf(job), nil
}

func (c *Call) hasImage(name string) error {
	images, err := c.Host.Images()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(images, func(i Image) bool { return i.Name == name }) {
		return fail(NotFound, "there is no image %q in the library", name)
	}
	return nil
}

// DeleteImage deletes an image of the library.
func (c *Call) DeleteImage(name string) error {
	c.Action = "Deleted an image of the library"
	if err := c.OnAnyPort(); err != nil {
		return err
	}
	if err := c.hasImage(name); err != nil {
		return err
	}
	c.Action = "Deleted the image " + name
	return c.Host.DeleteImage(name)
}

// notStarted sorts the reasons why a job does not begin. Most are about what
// was asked for, such as a file that does not exist or a drive that is too
// small.
func (c *Call) notStarted(err error) error {
	if c.CodeOf(err) == Failed {
		return coded{BadInput, err}
	}
	return err
}

/* ---- Copies and jobs ---- */

// Job is what a program gets to know about something that takes long.
type Job struct {
	ID          string         `json:"id"`
	Kind        jobs.Kind      `json:"kind"`
	Title       string         `json:"title"`
	Ports       []string       `json:"ports"`              // names
	PortIDs     []string       `json:"port_ids,omitempty"` // for scripts
	State       jobs.State     `json:"state"`
	Step        string         `json:"step,omitempty"`
	Percent     float64        `json:"percent"`
	SecondsLeft int64          `json:"seconds_left"`
	Message     string         `json:"message,omitempty"`
	Skipped     int            `json:"skipped_files,omitempty"`
	Problems    []jobs.Problem `json:"problems,omitempty"`
}

// Over reports whether the job has ended.
func (j Job) Over() bool { return jobs.View{State: j.State}.Over() }

// JobOf converts a job.
func (o *Operator) JobOf(v jobs.View) Job {
	names := []string{}
	ports := o.Host.Ports()
	for _, id := range v.Ports {
		name := id
		for _, p := range ports {
			if p.ID == id {
				name = p.Name
			}
		}
		names = append(names, name)
	}
	return Job{ID: v.ID, Kind: v.Kind, Title: v.Title, Ports: names, PortIDs: v.Ports, State: v.State, Step: v.Step, Percent: v.Percent,
		SecondsLeft: v.SecondsLeft, Message: v.Message, Skipped: v.Skipped, Problems: v.Problems}
}

// MayOnAll reports whether the program has a permission on all of the ports.
func MayOnAll(agent *auth.Agent, p auth.Permission, ports []string) bool {
	return len(ports) > 0 && !slices.ContainsFunc(ports, func(port string) bool { return !agent.May(p, port) })
}

// Jobs lists the jobs on ports that the program may see, the newest first.
func (c *Call) Jobs() []Job {
	list := []Job{}
	for _, v := range c.Host.Jobs() {
		if MayOnAll(c.Agent, auth.See, v.Ports) {
			list = append(list, c.JobOf(v))
		}
	}
	return list
}

// Job returns one job. If it is still going on, it waits for the end, but not
// longer than that.
func (c *Call) Job(ctx context.Context, id string, wait time.Duration) (Job, error) {
	for until := time.Now().Add(wait); ; {
		list := c.Host.Jobs()
		n := slices.IndexFunc(list, func(v jobs.View) bool { return v.ID == id && MayOnAll(c.Agent, auth.See, v.Ports) })
		if n < 0 {
			return Job{}, fail(NotFound, "there is no job %q", id)
		}
		job := c.JobOf(list[n])
		if job.Over() || !time.Now().Before(until) {
			return job, nil
		}
		if err := pause(ctx, min(500*time.Millisecond, time.Until(until))); err != nil {
			return Job{}, err
		}
	}
}

// CancelJob ends a job.
func (c *Call) CancelJob(ctx context.Context, id string) error {
	c.Action = "Stopped a job"
	job, err := c.Job(ctx, id, 0)
	if err != nil {
		return err
	}
	c.Action = "Stopped the job " + job.Title
	c.Port.ID = job.PortIDs[0]
	if c.Need = auth.Files; job.Kind == jobs.Image {
		c.Need = auth.Power
	}
	if !MayOnAll(c.Agent, c.Need, job.PortIDs) {
		return c.refuse(" on " + strings.Join(job.Ports, " and "))
	}
	if job.Over() {
		return fail(BadInput, "this job is over already")
	}
	return c.Host.CancelJob(id, c.Who())
}

// CopyFiles starts a copy from the port of the call to another one. Paths and
// what to do with existing files are checked by the host.
func (c *Call) CopyFiles(in Copy) (Job, error) {
	c.Action = "Copied files to another port"
	to, err := c.FindPort(in.To)
	if err != nil {
		return Job{}, err
	}
	unit, err := c.Host.Unit(to.ID)
	if err != nil {
		return Job{}, err
	}
	if err := unit.Desk().MayWork(); err != nil {
		return Job{}, err
	}
	c.Action = fmt.Sprintf("Started to copy %s to %s", strings.Join(in.Paths, ", "), to.Name)
	if len(in.Paths) > 3 {
		c.Action = fmt.Sprintf("Started to copy %d files and folders to %s", len(in.Paths), to.Name)
	}
	if to.ID != c.Port.ID {
		c.Other = to.ID
	}
	if in.Existing == "" {
		in.Existing = "skip"
	}
	if err := oneOf("existing", in.Existing, ExistingFiles...); err != nil {
		return Job{}, err
	}
	if len(in.Paths) == 0 {
		return Job{}, fail(BadInput, "there are no files to copy")
	}
	in.From, in.To = c.Port.ID, to.ID
	job, err := c.Host.CopyFiles(in, c.Who())
	if err != nil {
		return Job{}, c.notStarted(err)
	}
	if to.ID != c.Port.ID { // show it on both ports
		c.Log.Add(c.entry(to.ID, c.Port.ID, "Started to copy "+job.Title+" from "+c.Port.Name))
	}
	return c.JobOf(job), nil
}

// ExistingFiles are the choices for files that a copy finds at the other side.
var ExistingFiles = []string{"skip", "replace", "keep"}

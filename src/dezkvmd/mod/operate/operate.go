package operate

/*
	operate - what programs with an access token do on the port units

	AI agents (mod/agents, the MCP server) and scripts (mod/automation, the
	REST API) work with the same functions, so both follow the same rules: what
	the token allows, that a person at the keyboard comes first and can stop
	them, and that everything is written into the activity log.

	Every use is a Call. Do finds its port, checks the permission and writes the
	log. The functions of Call do one thing each and leave a sentence about it
	in Action.
*/

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"imuslab.com/dezkvm/dezkvmd/mod/activity"
	"imuslab.com/dezkvm/dezkvmd/mod/approval"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/frames"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

// Port is what programs get to know about a port unit.
type Port struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	State      string            `json:"state"` // of the port unit, not of the computer
	Problems   map[string]string `json:"problems,omitempty"`
	Picture    string            `json:"picture"`     // "ok", "none" or "unknown"
	PowerLight string            `json:"power_light"` // "on", "off" or "unknown"
	Drive      string            `json:"usb_drive"`   // "kvm", "computer", "none" or "unknown"
	DriveBusy  string            `json:"usb_drive_busy,omitempty"`
	Layout     string            `json:"keyboard_layout"`
	Computer   string            `json:"computer,omitempty"` // Windows, macOS, ..., "" if nobody said it
	// NotConnected are the settings.Parts that somebody switched off in the
	// settings of the port, because the computer has no cable for them.
	NotConnected []string `json:"not_connected,omitempty"`
}

var partNames = map[string]string{
	settings.Video: "screen", settings.Keyboard: "keyboard and mouse", settings.Sound: "sound",
	settings.Drive: "USB drive", settings.Power: "power buttons",
}

// partFor is what a permission is of no use without.
var partFor = map[auth.Permission]string{auth.Input: settings.Keyboard, auth.Files: settings.Drive}

// needs returns an error if a part is not connected.
func (p Port) needs(part string) error {
	if slices.Contains(p.NotConnected, part) {
		return fail(NotConnected, "not connected on %s: %s. The settings of the port in DezKVM say so, trying again does not help", p.Name, partNames[part])
	}
	return nil
}

// PortState is a port together with who is using it.
type PortState struct {
	Port
	InUseBy string `json:"in_use_by,omitempty"`
	Paused  string `json:"agents_paused_by,omitempty"` // scripts are paused too
}

// Unit is a port unit.
type Unit interface {
	Desk() *control.Desk
	Keyboard() (*kvmhid.Controller, error)
	Pictures() (*frames.Board, error)
	SwitchDrive(toKVM bool) error
	GetMassStorageMountPoint() (string, error)
	Uploads() (*upload.Store, error)
}

// Copy is a copy between the drives of two ports.
type Copy struct {
	From, To string // port IDs
	Paths    []string
	Folder   string
	Existing string // "skip", "replace" or "keep"
	HandOver bool
}

// Image is a file in the image library.
type Image struct {
	Name string `json:"name"`
	Size int64  `json:"size_bytes"`
}

// Host is the rest of dezkvmd.
type Host interface {
	Ports() []Port
	Unit(port string) (Unit, error)
	PressButton(port, button string) error
	CopyFiles(c Copy, user string) (jobs.View, error)
	Jobs() []jobs.View
	CancelJob(id, user string) error

	Images() ([]Image, error)
	WriteImage(port, image, user string) (jobs.View, error)
	DeleteImage(name string) error
	// ImageUploads returns the uploads to the image library, and how they are
	// started for a user.
	ImageUploads() (*upload.Store, func(user string) upload.Open)

	// CodeOf sorts errors that come from the host, "" for those it does not
	// know.
	CodeOf(err error) Code
}

// Options are what programs work with.
type Options struct {
	Host      Host
	Auth      *auth.AuthManager
	Log       *activity.Log
	Approvals *approval.Desk
}

// Operator lets programs work on the ports.
type Operator struct {
	Options

	mu      sync.Mutex
	seen    map[string]*look                        // last picture by token and port, see WaitForChange
	running map[*auth.Agent]context.CancelCauseFunc // requests that are answered now
	heavy   chan struct{}                           // held by the one who searches a picture
}

var (
	// ErrRemoved is why a program stops whose access token was deleted.
	ErrRemoved = errors.New("the access token was removed")
	// ErrChanged is why a program stops whose owner may do other things now.
	ErrChanged = errors.New("what this access token may do was changed, so look at the ports again")
)

// New returns an operator.
func New(o Options) *Operator {
	return &Operator{Options: o, seen: map[string]*look{}, running: map[*auth.Agent]context.CancelCauseFunc{}, heavy: make(chan struct{}, 1)}
}

// Begin returns a context for a request, which ends when Stop is called for
// its token. end has to be called when the request is over.
func (o *Operator) Begin(parent context.Context, agent *auth.Agent) (ctx context.Context, end func()) {
	ctx, stop := context.WithCancelCause(parent)
	o.mu.Lock()
	o.running[agent] = stop
	o.mu.Unlock()
	return ctx, func() {
		o.mu.Lock()
		delete(o.running, agent)
		o.mu.Unlock()
		stop(nil)
	}
}

// Stop ends what the program with this access token is doing. why is
// ErrRemoved or ErrChanged.
func (o *Operator) Stop(tokenID string, why error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for agent, stop := range o.running {
		if agent.Token.ID == tokenID {
			stop(why)
		}
	}
	for key := range o.seen {
		if strings.HasPrefix(key, tokenID+" ") {
			delete(o.seen, key)
		}
	}
}

/* ---- Calls ---- */

// Call is one thing that a program asks for.
type Call struct {
	*Operator
	Agent *auth.Agent
	Need  auth.Permission
	Port  Port
	Unit  Unit
	// Action is a sentence for the activity log, "" to leave it out.
	Action string
	Other  string // ID of a second port that Action names
	// Problem is for the log instead of the error, if that must not be there.
	Problem string
}

// Do runs a call and writes down what happened. port is the name or ID of the
// port that it is about, nil if it is about none.
func (o *Operator) Do(ctx context.Context, agent *auth.Agent, need auth.Permission, port *string, action string, run func(*Call) error) (err error) {
	c := &Call{Operator: o, Agent: agent, Need: need, Action: action}
	defer func() {
		if c.Action != "" {
			c.note(ctx, err)
		}
	}()
	if port != nil {
		if err := c.Use(*port); err != nil {
			return err
		}
	}
	return run(c)
}

func (c *Call) note(ctx context.Context, err error) {
	entry := c.entry(c.Port.ID, c.Other, c.Action)
	if err != nil {
		entry.Problem = err.Error()
		if c.Problem != "" {
			entry.Problem = c.Problem
		}
		if errors.Is(err, context.Canceled) {
			entry.Problem = "the agent did not wait for the end"
			if entry.Script {
				entry.Problem = "the script did not wait for the end"
			}
		}
		if cause := context.Cause(ctx); cause == ErrRemoved || cause == ErrChanged {
			entry.Problem = cause.Error()
		}
		// What follows is advice for the program
		entry.Problem, _, _ = strings.Cut(entry.Problem, ". ")
	}
	c.Log.Add(entry)
}

func (c *Call) entry(port, other, action string) activity.Entry {
	return activity.Entry{User: c.Agent.Owner.Name, Agent: c.Agent.Token.Name, Script: c.script(), Port: port, Other: other, Action: action}
}

func (c *Call) script() bool { return c.Agent.Token.Kind == auth.ScriptToken }

// Who is the name that jobs show.
func (c *Call) Who() string { return c.Agent.Token.Name + " (" + c.Agent.Owner.Name + ")" }

// Ports lists what the program may see.
func (c *Call) Ports() []Port { return c.Operator.PortsOf(c.Agent) }

// PortsOf lists the ports that a program may see.
func (o *Operator) PortsOf(agent *auth.Agent) []Port {
	list := []Port{}
	for _, p := range o.Host.Ports() {
		if agent.May(auth.See, p.ID) {
			list = append(list, p)
		}
	}
	return list
}

// StateOf adds who is using the port.
func (o *Operator) StateOf(p Port) PortState {
	s := PortState{Port: p}
	if unit, err := o.Host.Unit(p.ID); err == nil {
		v := unit.Desk().View()
		s.InUseBy = v.Person
		if v.Agent != "" {
			s.InUseBy = v.Agent
		}
		if v.Paused != nil {
			s.Paused = v.Paused.By
		}
	}
	return s
}

// Allowed lists what the program may do on a port.
func Allowed(agent *auth.Agent, port string) (may []auth.Permission) {
	for _, p := range auth.AgentPermissions {
		if agent.May(p, port) {
			may = append(may, p)
		}
	}
	return may
}

// FindPort returns the port with this name or ID if the program may use it.
func (c *Call) FindPort(name string) (Port, error) {
	ports := c.Ports()
	names := []string{}
	var found *Port
	for n, p := range ports {
		names = append(names, p.Name)
		if p.ID == name {
			found = &ports[n]
			break
		}
		if strings.EqualFold(p.Name, strings.TrimSpace(name)) || name == "" && len(ports) == 1 {
			if found != nil {
				return Port{}, fail(BadInput, "there are two ports with the name %q, use the ID", name)
			}
			found = &ports[n]
		}
	}
	switch {
	case len(ports) == 0:
		return Port{}, fail(NotAllowed, "there is no port that you may use")
	case found == nil && name == "":
		return Port{}, fail(BadInput, "say which port: %s", strings.Join(names, ", "))
	case found == nil:
		return Port{}, fail(NotFound, "there is no port %q, or you may not use it. Ports: %s", name, strings.Join(names, ", "))
	case !c.Agent.May(c.Need, found.ID):
		return *found, c.refuse(" on " + found.Name)
	}
	return *found, found.needs(partFor[c.Need])
}

func (c *Call) refuse(where string) error {
	if c.script() {
		return fail(NotAllowed, "this API key does not have the permission %q%s", c.Need, where)
	}
	return fail(NotAllowed, "you have no permission for this%s. Your user can give it to you on the page “AI agents” of DezKVM", where)
}

// OnAnyPort checks the permission for something that all ports share.
func (c *Call) OnAnyPort() error {
	if !c.Agent.Wants(c.Need) {
		return c.refuse("")
	}
	return nil
}

// Use makes the port the one that the call is about.
func (c *Call) Use(name string) error {
	p, err := c.FindPort(name)
	c.Port = p
	if err != nil {
		return err
	}
	if c.Unit, err = c.Host.Unit(p.ID); err != nil {
		return coded{NotFound, err}
	}
	return c.Unit.Desk().MayWork()
}

/* ---- Errors ---- */

// Code tells programs what kind of problem it is. The text of the error is for
// people.
type Code string

const (
	BadInput     Code = "bad_request" // the program has to ask for something else
	NotAllowed   Code = "forbidden"
	NotFound     Code = "not_found"
	Exists       Code = "exists"
	Paused       Code = "paused" // a person took over, and has to let programs go on
	Busy         Code = "busy"   // somebody else uses it, later it works
	DriveAway    Code = "drive_not_here"
	WrongPart    Code = "wrong_part"    // of an upload, ask how much is here
	Unavailable  Code = "unavailable"   // a part of the port unit does not answer
	NotConnected Code = "not_connected" // the settings of the port say so
	Failed       Code = "failed"
)

type coded struct {
	code Code
	error
}

func (e coded) Unwrap() error { return e.error }

func fail(code Code, format string, v ...any) error { return coded{code, fmt.Errorf(format, v...)} }

// CodeOf sorts an error.
func (o *Operator) CodeOf(err error) Code {
	var c coded
	switch {
	case errors.As(err, new(control.PausedError)):
		return Paused
	case errors.As(err, new(control.BusyError)), errors.Is(err, control.ErrAdmin), errors.Is(err, control.ErrLost):
		return Busy
	case errors.As(err, &c):
		return c.code
	case errors.Is(err, upload.ErrAway):
		return DriveAway
	case errors.Is(err, upload.ErrUnknown), errors.Is(err, upload.ErrDeleted):
		return NotFound
	case errors.Is(err, upload.ErrTooLong):
		return BadInput
	case errors.As(err, new(upload.GapError)), errors.Is(err, upload.ErrDamaged):
		return WrongPart
	case errors.Is(err, upload.ErrAgain), errors.Is(err, upload.ErrMoved):
		return Busy
	}
	if code := o.Host.CodeOf(err); code != "" {
		return code
	}
	return Failed
}

func oneOf(what, value string, allowed ...string) error {
	if slices.Contains(allowed, value) {
		return nil
	}
	return fail(BadInput, "%s can be %s", what, strings.Join(allowed, ", "))
}

// Wrong returns an error with the code BadInput.
func Wrong(format string, v ...any) error { return fail(BadInput, format, v...) }

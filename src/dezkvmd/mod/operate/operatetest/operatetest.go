package operatetest

/*
	operatetest - a host with three port units whose computers show what a test
	paints, for the tests of the MCP server and of the REST API
*/

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/activity"
	"imuslab.com/dezkvm/dezkvmd/mod/approval"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/db"
	"imuslab.com/dezkvm/dezkvmd/mod/driveupload"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/frames"
	"imuslab.com/dezkvm/dezkvmd/mod/isostore"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid/fakechip"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
)

// Unit is a port unit with a computer.
type Unit struct {
	operate.Port
	Place  *control.Desk
	Chip   *fakechip.Chip
	Folder string // of the USB drive

	keyboard *kvmhid.Controller
	board    frames.Board
	uploads  *upload.Store

	mu     sync.Mutex
	screen *image.RGBA
}

func (u *Unit) Desk() *control.Desk                   { return u.Place }
func (u *Unit) Keyboard() (*kvmhid.Controller, error) { return u.keyboard, nil }
func (u *Unit) Pictures() (*frames.Board, error)      { return &u.board, nil }

var errAway = errors.New("the USB drive is not connected to this host")

func (u *Unit) SwitchDrive(toKVM bool) error {
	if !toKVM && u.uploads.Busy() {
		return ErrBusy
	}
	u.Drive = map[bool]string{true: "kvm", false: "computer"}[toKVM]
	return nil
}

func (u *Unit) GetMassStorageMountPoint() (string, error) {
	if u.Drive != "kvm" {
		return "", errAway
	}
	return u.Folder, nil
}

func (u *Unit) Uploads() (*upload.Store, error) {
	if u.Drive != "kvm" {
		return nil, fmt.Errorf("%w: %v", upload.ErrAway, errAway)
	}
	return u.uploads, nil
}

// Paint changes the screen of the computer.
func (u *Unit) Paint(r image.Rectangle, c color.Color) {
	u.mu.Lock()
	defer u.mu.Unlock()
	draw.Draw(u.screen, r, &image.Uniform{c}, image.Point{}, draw.Src)
}

// Shown waits until programs get what was painted.
func (u *Unit) Shown(t *testing.T) {
	t.Helper()
	f, err := u.board.Next(t.Context(), u.board.Last()) // may have been drawn before
	if err == nil {
		_, err = u.board.Next(t.Context(), f)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (u *Unit) run(ctx context.Context) {
	for ctx.Err() == nil {
		var b bytes.Buffer
		u.mu.Lock()
		_ = jpeg.Encode(&b, u.screen, nil)
		u.mu.Unlock()
		u.board.Show(b.Bytes())
		time.Sleep(20 * time.Millisecond)
	}
}

// ErrBusy is what the drive says while something else uses it.
var ErrBusy = errors.New("the drive is in use")

// Bench is the host. It has the user anna, who is an admin.
type Bench struct {
	*testing.T
	Units     []*Unit
	Pressed   []string
	Copies    []operate.Copy
	Written   []string
	Cancelled []string
	Running   []jobs.View
	Library   *isostore.Manager
	DB        *db.DB
	Hub       *events.Hub
	Users     *auth.AuthManager
	Activity  *activity.Log
	Questions *approval.Desk
	Operator  *operate.Operator

	mu     sync.Mutex
	images string // folder of the library
}

func (b *Bench) Ports() (list []operate.Port) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, u := range b.Units {
		list = append(list, u.Port)
	}
	return list
}

func (b *Bench) Unit(id string) (operate.Unit, error) {
	for _, u := range b.Units {
		if u.ID == id {
			return u, nil
		}
	}
	return nil, errors.New("no such port")
}

func (b *Bench) PressButton(port, button string) error {
	b.Pressed = append(b.Pressed, port+" "+button)
	return nil
}

func (b *Bench) CopyFiles(c operate.Copy, user string) (jobs.View, error) {
	b.Copies = append(b.Copies, c)
	return jobs.View{ID: "j1", Kind: jobs.Copy, Title: c.Paths[0], Ports: []string{c.From, c.To}, User: user, State: jobs.Running}, nil
}

func (b *Bench) Jobs() []jobs.View {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.Running)
}

// SetJobs replaces the list of the jobs.
func (b *Bench) SetJobs(list ...jobs.View) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Running = list
}

// SetPort changes what a port says about itself and tells everybody.
func (b *Bench) SetPort(n int, change func(p *operate.Port)) {
	b.mu.Lock()
	change(&b.Units[n].Port)
	id := b.Units[n].ID
	b.mu.Unlock()
	b.Hub.Publish(events.Event{Type: "port", Port: id})
}

// SendJob tells everybody how a job goes on.
func (b *Bench) SendJob(v jobs.View) {
	b.Hub.Publish(events.Event{Type: "job", Ports: v.Ports, Data: v})
}

func (b *Bench) CancelJob(id, user string) error {
	b.Cancelled = append(b.Cancelled, id)
	return nil
}

func (b *Bench) Images() (list []operate.Image, err error) {
	entries, err := b.Library.List()
	for _, e := range entries {
		list = append(list, operate.Image{Name: e.Name, Size: e.Size})
	}
	return list, err
}

// AddImage puts an image into the library.
func (b *Bench) AddImage(name string) {
	b.Helper()
	if err := os.WriteFile(filepath.Join(b.images, name), []byte("image"), 0o600); err != nil {
		b.Fatal(err)
	}
}

func (b *Bench) WriteImage(port, image, user string) (jobs.View, error) {
	b.Written = append(b.Written, port+" "+image)
	return jobs.View{ID: "j2", Kind: jobs.Image, Title: image, Ports: []string{port}, User: user, State: jobs.Running}, nil
}

func (b *Bench) DeleteImage(name string) error { return b.Library.Delete(name) }

func (b *Bench) ImageUploads() (*upload.Store, func(user string) upload.Open) {
	return b.Library.Store(), b.Library.OpenUpload
}

func (b *Bench) CodeOf(err error) operate.Code {
	if errors.Is(err, ErrBusy) {
		return operate.Busy
	}
	return ""
}

// New returns a host with three ports, p1 to p3. Only the first one has a
// picture.
func New(t *testing.T) *Bench {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	b := &Bench{T: t, DB: d, Hub: events.NewHub(), Running: []jobs.View{{ID: "j1", Ports: []string{"p1"}, State: jobs.Running}, {ID: "j3", Ports: []string{"p1", "p3"}, State: jobs.Done}}}
	if b.Users, err = auth.NewAuthManager(auth.Options{DB: d}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Users.SetPassword("anna", "test password"); err != nil {
		t.Fatal(err)
	}
	if b.Activity, err = activity.Open(d, b.Hub); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Activity.Close)
	b.images = t.TempDir()
	if b.Library, err = isostore.NewManager(b.images, func() {}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Library.Close)
	b.Questions = approval.New(b.Hub, string(auth.Power))
	for n := 1; n <= 3; n++ {
		u := &Unit{
			Port:   operate.Port{ID: fmt.Sprint("p", n), Name: fmt.Sprint("KVM Port ", n), State: "ready", Picture: "ok", PowerLight: "on", Drive: "kvm"},
			Place:  control.NewDesk(nil),
			Chip:   fakechip.New(),
			Folder: t.TempDir(),
			screen: image.NewRGBA(image.Rect(0, 0, 1920, 1080)),
		}
		u.keyboard = kvmhid.NewHIDController(&kvmhid.Config{ScrollSensitivity: 1})
		u.keyboard.Attach(u.Chip)
		t.Cleanup(u.keyboard.Close)
		if u.uploads, err = driveupload.Open(u.Folder, nil, nil); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { u.uploads.Close(upload.ErrAway) })
		u.Paint(u.screen.Rect, color.RGBA{20, 60, 120, 255})
		if n == 1 {
			ctx, stop := context.WithCancel(context.Background())
			t.Cleanup(stop)
			go u.run(ctx)
		}
		b.Units = append(b.Units, u)
	}
	b.Operator = operate.New(operate.Options{Host: b, Auth: b.Users, Log: b.Activity, Approvals: b.Questions})
	return b
}

// Everything are all permissions.
var Everything = []auth.Permission{auth.See, auth.Input, auth.Files, auth.Power}

// AllPorts allows everything everywhere.
var AllPorts = map[string][]auth.Permission{auth.AllPorts: Everything}

// Admin returns anna.
func (b *Bench) Admin() *auth.User { return b.Users.FindUser("anna") }

// Token makes an access token for anna.
func (b *Bench) Token(t auth.Token) (string, auth.Token) {
	b.Helper()
	secret, made, err := b.Users.CreateToken(b.Admin(), t)
	if err != nil {
		b.Fatal(err)
	}
	return secret, made
}

// Contains reports what is missing in a text.
func (b *Bench) Contains(text string, parts ...string) {
	b.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			b.Fatalf("%q is missing in: %s", part, text)
		}
	}
}

// Actions returns the activity log, one line each: user/program port: action
// [problem].
func (b *Bench) Actions() string {
	list := []string{}
	for _, e := range b.Activity.List(0, 1000, func(activity.Entry) bool { return true }) {
		list = append(list, fmt.Sprintf("%s/%s %s: %s [%s]", e.User, e.Agent, e.Port, e.Action, e.Problem))
	}
	slices.Reverse(list)
	return strings.Join(list, "\n")
}

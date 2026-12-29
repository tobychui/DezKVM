package dezkvm

/*
	transfer.go - copies files between the USB drives of two port units

	The copy is a job (mod/jobs) and has both drives for itself, so nobody can
	switch, format or unmount them meanwhile. Files can still be listed,
	downloaded and uploaded.
*/

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/filecopy"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
)

const (
	jobCopy = "copying files"

	// watchedBusRate is how much a copy may move over a USB bus while
	// somebody watches a port on it: 480 Mbit/s less two pictures of 90.
	watchedBusRate = 300_000_000 / 8 // bytes per second
)

// Transfer is what the page asks for. From and To are port IDs and may be the
// same.
type Transfer struct {
	From     string            `json:"from"`
	Paths    []string          `json:"paths"`
	To       string            `json:"to"`
	Folder   string            `json:"folder"`
	Existing filecopy.Existing `json:"existing"`  // "replace", "keep", "skip" or "" if nothing exists
	Omit     bool              `json:"omit"`      // leave out files that cannot be copied
	Move     bool              `json:"move"`      // delete the originals
	HandOver bool              `json:"hand_over"` // connect the target drive to its computer afterwards
}

func (d *DezkVM) transferUnits(t Transfer) (from, to *UsbKvmDeviceInstance, err error) {
	if len(t.Paths) == 0 {
		return nil, nil, errors.New("no files are selected")
	}
	if !slices.Contains([]filecopy.Existing{filecopy.Undecided, filecopy.Replace, filecopy.KeepBoth, filecopy.Skip}, t.Existing) {
		return nil, nil, fmt.Errorf("existing files: %q is not possible, use replace, keep or skip", t.Existing)
	}
	if from, err = d.GetInstanceByUUID(t.From); err != nil {
		return nil, nil, err
	}
	if to, err = d.GetInstanceByUUID(t.To); err != nil {
		return nil, nil, err
	}
	for _, i := range []*UsbKvmDeviceInstance{from, to} {
		if _, err := i.GetMassStorageMountPoint(); err != nil {
			return nil, nil, i.driveSays(err)
		}
	}
	return from, to, nil
}

func (i *UsbKvmDeviceInstance) driveSays(err error) error { return fmt.Errorf("%s: %w", i.name(), err) }

// withPlan looks at the files and calls use with the result.
func (t Transfer) withPlan(ctx context.Context, from, to *UsbKvmDeviceInstance, use func(*filecopy.Plan) error) error {
	var roots [2]*os.Root
	for n, i := range []*UsbKvmDeviceInstance{from, to} {
		folder, err := i.GetMassStorageMountPoint()
		if err != nil {
			return i.driveSays(err)
		}
		if roots[n], err = os.OpenRoot(folder); err != nil {
			return i.driveSays(errors.New("the USB drive cannot be read"))
		}
		defer roots[n].Close()
	}
	plan, err := filecopy.MakePlan(ctx, filecopy.Request{
		From: roots[0], Paths: t.Paths, To: roots[1], Folder: t.Folder, Existing: t.Existing, Move: t.Move,
	})
	if err != nil {
		return err
	}
	return use(plan)
}

// CheckTransfer tells what a copy would do and what is in its way.
func (d *DezkVM) CheckTransfer(ctx context.Context, t Transfer) (*filecopy.Plan, error) {
	from, to, err := d.transferUnits(t)
	if err != nil {
		return nil, err
	}
	var plan *filecopy.Plan
	err = t.withPlan(ctx, from, to, func(p *filecopy.Plan) error { plan = p; return nil })
	return plan, err
}

// StartTransfer copies in the background. A copy that needs the same drive as
// an earlier one waits for it.
func (d *DezkVM) StartTransfer(t Transfer, user string) (*jobs.Job, error) {
	from, to, err := d.transferUnits(t)
	if err != nil {
		return nil, err
	}
	kind := jobs.Copy
	if t.Move {
		kind = jobs.Move
	}
	title := strings.Trim(t.Paths[0], "/")
	title = title[strings.LastIndex(title, "/")+1:]
	if len(t.Paths) > 1 {
		title = fmt.Sprintf("%s and %d more", title, len(t.Paths)-1)
	}
	return d.option.Jobs.Start(jobs.Options{Kind: kind, Title: title, Ports: []string{t.From, t.To}, User: user, Queue: true},
		func(ctx context.Context, j *jobs.Job) error {
			if err := d.copyFiles(ctx, j, t, from, to); err != nil {
				return err
			}
			if !t.HandOver {
				return nil
			}
			j.Step("switching", "")
			if err := to.SwitchDrive(false); err != nil {
				j.Update(func(v *jobs.View) { v.Message = "The drive was not handed to the computer: " + err.Error() })
			}
			return nil
		}), nil
}

func (d *DezkVM) copyFiles(ctx context.Context, j *jobs.Job, t Transfer, from, to *UsbKvmDeviceInstance) error {
	release, err := takeDrives(ctx, jobCopy, from, to)
	if err != nil {
		return err
	}
	defer release()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go endWithDrive(ctx, stop, from)
	go endWithDrive(ctx, stop, to)

	j.Step("looking", "")
	return t.withPlan(ctx, from, to, func(plan *filecopy.Plan) error {
		if err := plan.Problem(t.Omit); err != nil {
			return err
		}
		j.Update(func(v *jobs.View) { v.TotalB, v.Files, v.Skipped = plan.Bytes, plan.Files, plan.Skipped })
		err := plan.Run(ctx, &transferProgress{Job: j, from: from, to: to})
		if ctx.Err() != nil {
			return context.Cause(ctx) // says more than "input/output error"
		}
		if v := j.View(); err == nil && len(v.Problems) > 0 {
			j.Update(func(v *jobs.View) { v.Message = fmt.Sprintf("%d of %d files were copied", v.FilesDone, v.Files) })
		}
		return err
	})
}

// takeDrives reserves the drives of all units, or waits until it can.
func takeDrives(ctx context.Context, job string, units ...*UsbKvmDeviceInstance) (release func(), err error) {
	units = slices.Compact(slices.Clone(units)) // a copy on the same drive
	for {
		taken := 0
		for _, i := range units {
			select {
			case i.driveSlot <- struct{}{}:
				taken++
				continue
			default:
			}
			break
		}
		if taken == len(units) {
			releases := make([]func(), len(units))
			for n, i := range units {
				releases[n] = i.driveTaken(job)
			}
			return func() {
				for _, release := range releases {
					release()
				}
			}, nil
		}
		// Holding one while waiting for the other could block both forever
		for _, i := range units[:taken] {
			<-i.driveSlot
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// endWithDrive stops the work when the drive is unplugged.
func endWithDrive(ctx context.Context, stop context.CancelCauseFunc, i *UsbKvmDeviceInstance) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if _, here := i.drivePath(); !here {
			stop(fmt.Errorf("the USB drive of %s was unplugged", i.name()))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// transferProgress reports to the job and slows the copy down where somebody
// watches.
type transferProgress struct {
	*jobs.Job
	from, to *UsbKvmDeviceInstance
}

func (p *transferProgress) Pace(ctx context.Context, target bool, n int64) error {
	if target {
		return p.to.pace(ctx, n)
	}
	return p.from.pace(ctx, n)
}

// pace waits before n bytes are moved from or to the drive.
func (i *UsbKvmDeviceInstance) pace(ctx context.Context, n int64) error {
	i.mu.Lock()
	bus, _, _ := strings.Cut(i.hub, "-")
	i.mu.Unlock()
	return i.parent.pace(ctx, bus, n)
}

// pacer spreads the data of all copies over time, per USB bus.
type pacer struct {
	mu   sync.Mutex
	free map[string]time.Time // when the bus has moved everything so far
}

// use returns how long to wait before moving n bytes.
func (p *pacer) use(bus string, n int64, now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.free == nil {
		p.free = map[string]time.Time{}
	}
	start := p.free[bus]
	if start.Before(now) {
		start = now
	}
	p.free[bus] = start.Add(time.Duration(float64(n) / watchedBusRate * float64(time.Second)))
	return start.Sub(now)
}

func (d *DezkVM) pace(ctx context.Context, bus string, n int64) error {
	if !d.watched(bus) {
		return nil
	}
	select {
	case <-time.After(d.pacer.use(bus, n, time.Now())):
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// watched reports whether somebody watches a port on the USB bus.
func (d *DezkVM) watched(bus string) bool {
	return slices.ContainsFunc(d.instances(), func(i *UsbKvmDeviceInstance) bool {
		i.mu.Lock()
		capture, here := i.usbCaptureDevice, strings.HasPrefix(i.hub, bus+"-")
		i.mu.Unlock()
		return here && capture != nil && capture.Watched()
	})
}

package kvmhid

/*
	input.go - keyboard and mouse for dezkvmd itself: typing text, pressing key
	combinations and moving the mouse to a place on the screen

	Pages and agents take turns, so every action names its owner. When another
	one comes, everything the last one still holds down is released first.
*/

import (
	"context"
	"errors"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/keymap"
)

// MaxPosition is the largest mouse position in both directions.
const MaxPosition = 4095

// Buttons of the mouse.
const (
	ButtonLeft   = 1
	ButtonRight  = 2
	ButtonMiddle = 3
)

const (
	// reportGap leaves the remote computer time to fetch each report. A USB
	// keyboard is only asked every few milliseconds.
	reportGap = 8 * time.Millisecond
	// A lost report could leave a key down, which would be typed again and
	// again
	reportTries = 5
	reportWait  = 50 * time.Millisecond

	dragSteps = 16
	dragStep  = 15 * time.Millisecond
	clickTime = 60 * time.Millisecond

	keyCapsLock  = 0x39
	capsLockTime = 150 * time.Millisecond // a Mac ignores a shorter press
)

// as runs fn for owner.
func (c *Controller) as(owner string, fn func() error) error {
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	if c.owner != owner {
		_ = c.releaseLocked()
		c.owner = owner
	}
	return fn()
}

// releaseLocked lets go of all keys and buttons.
func (c *Controller) releaseLocked() (err error) {
	if keys := (HIDState{}); c.hidState.Modkey != 0 || c.hidState.KeyboardButtons != keys.KeyboardButtons {
		c.hidState.Modkey, c.hidState.KeyboardButtons = 0, keys.KeyboardButtons
		err = again(func() error { _, err := keyboardSendKeyCombinations(c); return err })
	}
	if c.hidState.MouseButtons != 0 {
		c.hidState.MouseButtons = 0
		err = errors.Join(err, again(func() error { _, err := c.MouseMoveRelative(0, 0, 0); return err }))
	}
	return err
}

func again(fn func() error) (err error) {
	for n := range reportTries {
		if n > 0 {
			time.Sleep(reportWait)
		}
		if err = fn(); err == nil {
			return nil
		}
	}
	return err
}

// ReleaseAll lets go of the keys and buttons that owner holds down.
func (c *Controller) ReleaseAll(owner string) error {
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	if c.owner != owner {
		return nil // someone else has them now
	}
	return c.releaseLocked()
}

// ReleaseEverything does that for whoever has keyboard and mouse.
func (c *Controller) ReleaseEverything() error {
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	return c.releaseLocked()
}

// keys sends a keyboard report with exactly these keys. Sending the same one
// again changes nothing on the remote computer, so a lost one is repeated.
func (c *Controller) keys(ctx context.Context, owner string, modifiers uint8, keys ...uint8) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	err := c.as(owner, func() error {
		c.hidState.Modkey = modifiers
		c.hidState.KeyboardButtons = [6]uint8{}
		copy(c.hidState.KeyboardButtons[:], keys)
		return again(func() error { _, err := keyboardSendKeyCombinations(c); return err })
	})
	if err != nil {
		return err
	}
	return pause(ctx, reportGap)
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-time.After(d):
		return nil
	}
}

// SetLayout says which keyboard layout the remote computer uses.
func (c *Controller) SetLayout(l *keymap.Layout) { c.layout.Store(l) }

// Layout is the keyboard layout that texts are typed with.
func (c *Controller) Layout() *keymap.Layout {
	if l := c.layout.Load(); l != nil {
		return l
	}
	return keymap.US
}

// Type presses one key after the other. progress may be nil and gets the number
// of keys. Type returns how many characters were typed.
func (c *Controller) Type(ctx context.Context, owner string, strokes []keymap.Stroke, progress func(done int)) (typed int, err error) {
	defer func() {
		if released := c.ReleaseAll(owner); err == nil {
			err = released
		}
	}()
	c.RecordActivity()
	// With Caps Lock on, all letters would come out wrong
	if info, err := c.GetChipInfo(); err == nil && info.CapsLock && len(strokes) > 0 {
		if err := c.pressCapsLock(ctx, owner); err != nil {
			return 0, err
		}
		defer func() { _ = c.pressCapsLock(context.Background(), owner) }()
	}
	held := uint8(0)
	for n, s := range strokes {
		if s.Modifiers != held { // before the key, some programs miss it otherwise
			if err := c.keys(ctx, owner, s.Modifiers); err != nil {
				return typed, err
			}
			held = s.Modifiers
		}
		if err := c.keys(ctx, owner, s.Modifiers, s.Key); err != nil {
			return typed, err
		}
		if !s.Accent {
			typed++
		}
		if n+1 < len(strokes) { // the last key is released with everything else
			if err := c.keys(ctx, owner, s.Modifiers); err != nil {
				return typed, err
			}
		}
		if progress != nil {
			progress(n + 1)
		}
		c.RecordActivity()
	}
	return typed, nil
}

func (c *Controller) pressCapsLock(ctx context.Context, owner string) error {
	if err := c.keys(ctx, owner, 0, keyCapsLock); err != nil {
		return err
	}
	err := pause(ctx, capsLockTime)
	return errors.Join(err, c.ReleaseAll(owner))
}

// Press holds a key combination down for a while. The modifiers go down first
// and up last.
func (c *Controller) Press(ctx context.Context, owner string, k keymap.Combination, hold time.Duration) (err error) {
	defer func() { err = errors.Join(err, c.ReleaseAll(owner)) }()
	c.RecordActivity()
	if k.Modifiers != 0 {
		if err := c.keys(ctx, owner, k.Modifiers); err != nil {
			return err
		}
	}
	for n := range k.Keys {
		if err := c.keys(ctx, owner, k.Modifiers, k.Keys[:n+1]...); err != nil {
			return err
		}
	}
	if err := pause(ctx, hold); err != nil {
		return err
	}
	if len(k.Keys) > 0 && k.Modifiers != 0 {
		return c.keys(ctx, owner, k.Modifiers)
	}
	return nil
}

// Move puts the mouse at a place, 0 to MaxPosition from the left and the top.
func (c *Controller) Move(owner string, x, y int) error {
	c.RecordActivity()
	x, y = min(max(x, 0), MaxPosition), min(max(y, 0), MaxPosition)
	return c.as(owner, func() error {
		_, err := c.MouseMoveAbsolute(uint8(x), uint8(x>>8), uint8(y), uint8(y>>8))
		return err
	})
}

// Button presses or releases a mouse button.
func (c *Controller) Button(owner string, button uint8, down bool) error {
	return c.as(owner, func() error {
		if down {
			_, err := c.MouseButtonPress(button)
			return err
		}
		return again(func() error { _, err := c.MouseButtonRelease(button); return err })
	})
}

// Click presses a mouse button at the current place, times times.
func (c *Controller) Click(ctx context.Context, owner string, button uint8, times int) error {
	for range times {
		if err := c.Button(owner, button, true); err != nil {
			return errors.Join(err, c.ReleaseAll(owner))
		}
		stopped := pause(ctx, clickTime)
		if err := c.Button(owner, button, false); err != nil {
			return err
		}
		if stopped != nil {
			return stopped
		}
		if err := pause(ctx, clickTime); err != nil {
			return err
		}
	}
	return nil
}

// Drag moves the mouse from the first to the second place with the button held
// down, in small steps as programs expect it.
func (c *Controller) Drag(ctx context.Context, owner string, button uint8, fromX, fromY, toX, toY int) (err error) {
	if err := c.Move(owner, fromX, fromY); err != nil {
		return err
	}
	if err := pause(ctx, dragStep); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.ReleaseAll(owner)) }()
	if err := c.Button(owner, button, true); err != nil {
		return err
	}
	if err := pause(ctx, clickTime); err != nil {
		return err
	}
	for step := 1; step <= dragSteps; step++ {
		if err := c.Move(owner, fromX+(toX-fromX)*step/dragSteps, fromY+(toY-fromY)*step/dragSteps); err != nil {
			return err
		}
		if err := pause(ctx, dragStep); err != nil {
			return err
		}
	}
	return pause(ctx, clickTime)
}

// Scroll turns the mouse wheel, up with positive steps.
func (c *Controller) Scroll(ctx context.Context, owner string, steps int) error {
	c.RecordActivity()
	for steps != 0 {
		wheel := uint8(1)
		if steps < 0 {
			wheel = 0xFF
			steps++
		} else {
			steps--
		}
		if err := c.as(owner, func() error { _, err := c.MouseMoveRelative(0, 0, wheel); return err }); err != nil {
			return err
		}
		if err := pause(ctx, 2*reportGap); err != nil {
			return err
		}
	}
	return nil
}

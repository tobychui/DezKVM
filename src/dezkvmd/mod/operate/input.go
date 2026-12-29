package operate

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmhid"
)

const (
	keyHold    = 60 * time.Millisecond
	betweenRep = 200 * time.Millisecond
	maxRepeat  = 30 // seconds
	maxTimes   = 50
	maxScroll  = 50
	// scrollWait leaves the computer time to see where the mouse is.
	scrollWait = 50 * time.Millisecond
)

// The choices of a Mouse.
var (
	MouseActions = []string{"move", "click", "double_click", "drag", "scroll"}
	MouseButtons = []string{"left", "right", "middle"}
	ScrollWays   = []string{"up", "down"}
)

// withInput gives keyboard and mouse to the program for one action.
func (c *Call) withInput(ctx context.Context, act func(ctx context.Context, keyboard *kvmhid.Controller, owner string) error) error {
	keyboard, err := c.keyboard()
	if err != nil {
		return err
	}
	who := control.Agent{ID: c.Agent.Token.ID, Name: c.Agent.Token.Name, Admin: c.Agent.Owner.Role == auth.RoleAdmin, Script: c.script()}
	turn, done, err := c.Unit.Desk().Turn(who)
	if err != nil {
		return err
	}
	defer done()
	// The action ends when a person takes over or the program hangs up
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(turn, func() { cancel(context.Cause(turn)) })()
	return act(ctx, keyboard, "agent "+who.ID)
}

func (c *Call) keyboard() (*kvmhid.Controller, error) {
	keyboard, err := c.Unit.Keyboard()
	if err != nil {
		return nil, coded{Unavailable, err}
	}
	return keyboard, nil
}

// Mouse is something to do with the mouse.
type Mouse struct {
	Action    string
	X, Y      int
	ToX, ToY  *int   // for drag
	Button    string // left if it is ""
	Direction string // for scroll, down if it is ""
	Amount    int    // for scroll, 3 if it is 0

	// Size returns how large the program thinks that the screen is. Without
	// it, places are pixels of the picture as it is.
	Size func(image.Point) image.Point
}

var buttons = map[string]uint8{"left": kvmhid.ButtonLeft, "right": kvmhid.ButtonRight, "middle": kvmhid.ButtonMiddle}

// place converts a pixel into a position of the mouse.
func place(x, y int, size image.Point) (int, int, error) {
	if !image.Pt(x, y).In(image.Rectangle{Max: size}) {
		return 0, 0, fail(BadInput, "%d, %d is not on the screen, which has %d x %d pixels", x, y, size.X, size.Y)
	}
	const steps = kvmhid.MaxPosition + 1
	return (2*x + 1) * steps / (2 * size.X), (2*y + 1) * steps / (2 * size.Y), nil
}

// Mouse moves the mouse and clicks, drags or scrolls there.
func (c *Call) Mouse(ctx context.Context, in Mouse) error {
	c.Action = "Used the mouse"
	if in.Button == "" {
		in.Button = "left"
	}
	if in.Direction == "" {
		in.Direction = "down"
	}
	if err := errors.Join(oneOf("action", in.Action, MouseActions...), oneOf("button", in.Button, MouseButtons...), oneOf("direction", in.Direction, ScrollWays...)); err != nil {
		return err
	}
	size, err := c.screenSize(ctx)
	if err != nil {
		return err
	}
	if in.Size != nil {
		size = in.Size(size)
	}
	x, y, err := place(in.X, in.Y, size)
	if err != nil {
		return err
	}
	button := buttons[in.Button]

	act := func(context.Context, *kvmhid.Controller, string) error { return nil }
	switch in.Action {
	case "move":
		c.Action = fmt.Sprintf("Moved the mouse to %d, %d", in.X, in.Y)
	case "click", "double_click":
		times, what := 1, "Clicked"
		if in.Action == "double_click" {
			times, what = 2, "Double-clicked"
		}
		c.Action = fmt.Sprintf("%s at %d, %d", what, in.X, in.Y)
		if in.Button != "left" {
			c.Action += " with the " + in.Button + " button"
		}
		act = func(ctx context.Context, k *kvmhid.Controller, owner string) error {
			return k.Click(ctx, owner, button, times)
		}
	case "drag":
		if in.ToX == nil || in.ToY == nil {
			return fail(BadInput, "drag needs to_x and to_y")
		}
		toX, toY, err := place(*in.ToX, *in.ToY, size)
		if err != nil {
			return err
		}
		c.Action = fmt.Sprintf("Dragged the mouse from %d, %d to %d, %d", in.X, in.Y, *in.ToX, *in.ToY)
		act = func(ctx context.Context, k *kvmhid.Controller, owner string) error {
			return k.Drag(ctx, owner, button, x, y, toX, toY)
		}
	case "scroll":
		steps := in.Amount
		if steps == 0 {
			steps = 3
		}
		if steps < 0 || steps > maxScroll {
			return fail(BadInput, "amount can be 1 to %d", maxScroll)
		}
		c.Action = fmt.Sprintf("Scrolled %s by %d", in.Direction, steps)
		if in.Direction == "down" {
			steps = -steps
		}
		act = func(ctx context.Context, k *kvmhid.Controller, owner string) error {
			if err := pause(ctx, scrollWait); err != nil {
				return err
			}
			return k.Scroll(ctx, owner, steps)
		}
	}
	return c.withInput(ctx, func(ctx context.Context, k *kvmhid.Controller, owner string) error {
		if err := k.Move(owner, x, y); err != nil {
			return err
		}
		return act(ctx, k, owner)
	})
}

func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// Type types a text of at most that many characters.
func (c *Call) Type(ctx context.Context, text string, most int) error {
	length := len([]rune(text))
	c.Action = fmt.Sprintf("Typed %d characters", length) // never the text, it may be a password
	if length == 0 {
		return fail(BadInput, "there is no text")
	}
	if length > most {
		return fail(BadInput, "the text has %d characters, at most %d can be typed at once. For more, put it into a file on the USB drive, or type it in parts", length, most)
	}
	keyboard, err := c.keyboard()
	if err != nil {
		return err
	}
	layout := keyboard.Layout()
	strokes, missing := layout.Strokes(text)
	if missing != "" {
		c.Problem = "the keyboard does not have all of its characters"
		return fail(BadInput, "nothing was typed, because the keyboard layout %s has no key for %s", layout.Name, strings.Join(strings.Split(missing, ""), " "))
	}
	return c.withInput(ctx, func(ctx context.Context, k *kvmhid.Controller, owner string) error {
		typed, err := k.Type(ctx, owner, strokes, nil)
		if err != nil {
			c.Action = fmt.Sprintf("Typed %d of %d characters", typed, length)
			return fmt.Errorf("only the first %d of %d characters were typed: %w", typed, length, err)
		}
		return nil
	})
}

// Press presses a key or a combination, a number of times (1 if it is 0) or
// again and again for some seconds.
func (c *Call) Press(ctx context.Context, combination string, times int, seconds float64) error {
	c.Action = "Pressed keys"
	keyboard, err := c.keyboard()
	if err != nil {
		return err
	}
	keys, err := keyboard.Layout().ParseCombination(combination)
	if err != nil {
		return coded{BadInput, err}
	}
	if times < 0 || times > maxTimes || !(seconds >= 0 && seconds <= maxRepeat) {
		return fail(BadInput, "times can be 1 to %d and repeat_seconds up to %d", maxTimes, maxRepeat)
	}
	c.Action = "Pressed " + combination
	if plain := len(keys.Keys) == 1 && len([]rune(combination)) == 1; plain {
		c.Action = "Pressed a key" // could be part of a password
	}
	times = max(times, 1)
	until := time.Now()
	switch {
	case seconds > 0:
		until = until.Add(time.Duration(seconds * float64(time.Second)))
		times = 0
		c.Action += fmt.Sprintf(" again and again for %g seconds", seconds)
	case times > 1:
		c.Action += fmt.Sprintf(" %d times", times)
	}
	return c.withInput(ctx, func(ctx context.Context, k *kvmhid.Controller, owner string) error {
		var last error
		worked := false
		for n := 0; n < times || time.Now().Before(until); n++ {
			if n > 0 {
				if err := pause(ctx, betweenRep); err != nil {
					return err
				}
			}
			last = k.Press(ctx, owner, keys, keyHold)
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			worked = worked || last == nil
			if last != nil && times > 0 {
				return last
			}
			// While a computer restarts, its keyboard is away for some seconds
		}
		if !worked {
			return last
		}
		return nil
	})
}

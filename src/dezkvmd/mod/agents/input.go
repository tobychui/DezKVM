package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

const (
	// maxText keeps typing below the time that agents wait for a tool.
	maxText = 1500

	// After an action the screen gets this long to react and to settle.
	reactTime  = 300 * time.Millisecond
	settleTime = 500 * time.Millisecond
	settleMax  = 3 * time.Second
)

var inputTools = []tool{
	define(auth.Input, mcp.Tool{Name: "mouse", Title: "Use the mouse",
		Description: "Moves the mouse to x, y and clicks, drags or scrolls there. Places are pixels of the full screenshot."},
		options{"action": operate.MouseActions, "button": operate.MouseButtons, "direction": operate.ScrollWays}, mouse),
	define(auth.Input, mcp.Tool{Name: "type_text", Title: "Type a text",
		Description: fmt.Sprintf("Types a text on the keyboard, at most %d characters. A line break presses Enter. Click into the right field first.", maxText)}, nil, typeText),
	define(auth.Input, mcp.Tool{Name: "press_keys", Title: "Press keys",
		Description: "Presses one key or a combination, such as Enter, F2, Win+R, Ctrl+C or Ctrl+Alt+Delete. With repeat_seconds it presses it again and again, to catch the moment when a computer looks for a BIOS key."}, nil, pressKeys),
}

type wantsPicture struct {
	Screenshot bool `json:"screenshot,omitempty" jsonschema:"also return a new picture of the screen, taken when it has settled"`
}

// after answers an action, with a picture if the agent wants one.
func (c *call) after(ctx context.Context, err error, in wantsPicture) (*mcp.CallToolResult, error) {
	if err != nil || !in.Screenshot {
		return c.done(err)
	}
	action := c.Action // for the log, taking the picture is a part of it
	defer func() { c.Action = action }()
	select {
	case <-time.After(reactTime):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	screen, _, err := c.WaitUntilStill(ctx, settleTime, settleMax)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return say("%s. No picture: %v", action, err), nil
	}
	return c.show(screen, "%s.", action)
}

type mouseInput struct {
	onPort
	Action    string `json:"action" jsonschema:"what to do"`
	X         int    `json:"x" jsonschema:"where, in pixels from the left edge of the full screenshot"`
	Y         int    `json:"y" jsonschema:"where, in pixels from the top edge"`
	ToX       *int   `json:"to_x,omitempty" jsonschema:"for drag: where to let go"`
	ToY       *int   `json:"to_y,omitempty" jsonschema:"for drag: where to let go"`
	Button    string `json:"button,omitempty" jsonschema:"for click, double_click and drag, left if left out"`
	Direction string `json:"direction,omitempty" jsonschema:"for scroll, down if left out"`
	Amount    int    `json:"amount,omitempty" jsonschema:"for scroll: steps of the wheel, 3 if left out"`
	wantsPicture
}

func mouse(ctx context.Context, c *call, in mouseInput) (*mcp.CallToolResult, error) {
	err := c.Mouse(ctx, operate.Mouse{Action: in.Action, X: in.X, Y: in.Y, ToX: in.ToX, ToY: in.ToY,
		Button: in.Button, Direction: in.Direction, Amount: in.Amount, Size: fit})
	return c.after(ctx, err, in.wantsPicture)
}

type typeInput struct {
	onPort
	Text string `json:"text" jsonschema:"what to type"`
	wantsPicture
}

func typeText(ctx context.Context, c *call, in typeInput) (*mcp.CallToolResult, error) {
	return c.after(ctx, c.Type(ctx, in.Text, maxText), in.wantsPicture)
}

type keysInput struct {
	onPort
	Keys          string  `json:"keys" jsonschema:"the keys, joined with +"`
	Times         int     `json:"times,omitempty" jsonschema:"how often to press them, 1 if left out"`
	RepeatSeconds float64 `json:"repeat_seconds,omitempty" jsonschema:"press them again and again for this long, up to 30 seconds"`
	wantsPicture
}

func pressKeys(ctx context.Context, c *call, in keysInput) (*mcp.CallToolResult, error) {
	return c.after(ctx, c.Press(ctx, in.Keys, in.Times, in.RepeatSeconds), in.wantsPicture)
}

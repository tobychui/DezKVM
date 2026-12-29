package agents

import (
	"context"
	"fmt"
	"image"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

const longestWait = 30 * time.Second

var seeTools = []tool{
	define(auth.See, mcp.Tool{Name: "list_ports", Title: "List the computers",
		Description: "Lists the ports of the KVM, each with one computer: its name, whether it sends a picture, its power light, where its USB drive is connected, what is not connected at all (not_connected), and what you may do there.",
		Annotations: readOnly()}, nil, listPorts),
	define(auth.See, mcp.Tool{Name: "screenshot", Title: "Look at the screen",
		Description: "Shows the screen of a computer, at most 1280 x 720 pixels large. With x, y, width and height it shows only that part, in full detail, for reading small text.",
		Annotations: readOnly()}, nil, screenshot),
	define(auth.See, mcp.Tool{Name: "wait_for_change", Title: "Wait for the screen",
		Description: "Waits until the screen differs from the last picture you got (until: change), or until nothing has moved on it for 2 seconds (until: still). Then it shows the screen.",
		Annotations: readOnly()}, options{"until": {"change", "still"}}, waitForChange),
	define(auth.See, mcp.Tool{Name: "job_status", Title: "Check copies and image writes",
		Description: "Tells how far copies and image writes are, the newest first.",
		Annotations: readOnly()}, nil, jobStatus),
	define(auth.See, mcp.Tool{Name: "list_images", Title: "List the disk images",
		Description: "Lists the disk images in the library of the KVM, which write_image can write to a USB drive.",
		Annotations: readOnly()}, nil, listImages),
}

func listPorts(_ context.Context, c *call, _ struct{}) (*mcp.CallToolResult, error) {
	type entry struct {
		operate.PortState
		May []auth.Permission `json:"you_may"`
	}
	list := []entry{}
	for _, p := range c.Ports() {
		list = append(list, entry{c.StateOf(p), operate.Allowed(c.Agent, p.ID)})
	}
	c.Action = "Listed the ports"
	return sayJSON(map[string]any{"ports": list}), nil
}

// show sends the whole screen with a text.
func (c *call) show(screen *operate.Screen, format string, v ...any) (*mcp.CallToolResult, error) {
	img, err := screen.Image()
	if err != nil {
		return nil, err
	}
	c.Saw(screen)
	text := fmt.Sprintf(format, v...)
	if text != "" {
		text += " "
	}
	size := fit(img.Bounds().Size())
	text += fmt.Sprintf("Screen of %s, %d x %d pixels.", c.Port.Name, size.X, size.Y)
	if c.Port.Picture == "none" {
		text += " The computer seems to send no picture: it is off or asleep, or the cable is not connected. A key press may wake it."
	}
	return withPicture(img, text)
}

func withPicture(img image.Image, text string) (*mcp.CallToolResult, error) {
	raw, err := encode(img)
	if err != nil {
		return nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Text: text},
		&mcp.ImageContent{Data: raw, MIMEType: "image/jpeg"},
	}}, nil
}

type screenshotInput struct {
	onPort
	X      int `json:"x,omitempty" jsonschema:"left edge of the part, in pixels of the full screenshot"`
	Y      int `json:"y,omitempty" jsonschema:"top edge of the part"`
	Width  int `json:"width,omitempty" jsonschema:"width of the part, leave out for the whole screen"`
	Height int `json:"height,omitempty" jsonschema:"height of the part, leave out for the whole screen"`
}

func screenshot(ctx context.Context, c *call, in screenshotInput) (*mcp.CallToolResult, error) {
	screen, err := c.Screen(ctx)
	if err != nil {
		return nil, err
	}
	if in.Width == 0 && in.Height == 0 {
		return c.show(screen, "")
	}
	img, err := screen.Image()
	if err != nil {
		return nil, err
	}
	if img, err = cut(img, image.Rect(in.X, in.Y, in.X+max(in.Width, 0), in.Y+max(in.Height, 0))); err != nil {
		return nil, err
	}
	return withPicture(img, fmt.Sprintf("The part of the screen from %d, %d with %d x %d pixels of the full screenshot, in more detail. For the mouse, use pixels of the full screenshot.", in.X, in.Y, in.Width, in.Height))
}

type waitInput struct {
	onPort
	Until   string  `json:"until,omitempty" jsonschema:"what to wait for, change if left out"`
	Seconds float64 `json:"seconds,omitempty" jsonschema:"how long to wait at most, up to 30, which is also the default"`
}

func waitForChange(ctx context.Context, c *call, in waitInput) (*mcp.CallToolResult, error) {
	limit := longestWait
	if in.Seconds > 0 && in.Seconds < limit.Seconds() {
		limit = time.Duration(in.Seconds * float64(time.Second))
	}
	start := time.Now()
	if in.Until == "still" {
		screen, still, err := c.WaitUntilStill(ctx, operate.StillAfter, limit)
		switch {
		case err != nil:
			return nil, err
		case !still:
			return c.show(screen, "Something still moves after %.0f seconds.", limit.Seconds())
		}
		return c.show(screen, "Nothing moved for %.0f seconds.", operate.StillAfter.Seconds())
	}
	screen, changed, err := c.WaitForChange(ctx, limit)
	switch {
	case err != nil:
		return nil, err
	case !changed:
		return c.show(screen, "Nothing changed for %.0f seconds.", limit.Seconds())
	}
	return c.show(screen, "The screen changed (after %.1f seconds of waiting).", time.Since(start).Seconds())
}

func jobStatus(_ context.Context, c *call, _ struct{}) (*mcp.CallToolResult, error) {
	c.Action = "Checked the copies and image writes"
	list := c.Jobs()
	list = list[:min(len(list), 10)]
	for n := range list {
		list[n] = forAgent(list[n])
	}
	return sayJSON(map[string]any{"jobs": list}), nil
}

func listImages(_ context.Context, c *call, _ struct{}) (*mcp.CallToolResult, error) {
	c.Action = "Listed the disk images"
	images, err := c.Host.Images()
	if err != nil {
		return nil, err
	}
	return sayJSON(map[string]any{"images": images}), nil
}

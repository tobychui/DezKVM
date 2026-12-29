package agents

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

var powerTools = []tool{
	define(auth.Power, mcp.Tool{Name: "power", Title: "Press the power or reset button",
		Description: "Presses a button on the front of the computer. press: a short press on the power button, which switches the computer on or asks it to shut down. hold: holds the power button for 6 seconds, which switches it off at once. reset: restarts it at once. A person may have to allow it first, which can take up to 45 seconds.",
		Annotations: destructive()}, options{"action": operate.PowerActions}, power),
	define(auth.Power, mcp.Tool{Name: "write_image", Title: "Write a disk image to the USB drive",
		Description: "Erases the USB drive of a port and starts writing a disk image from list_images to it, for example to install a system. An image of Windows becomes a drive that starts Windows Setup on computers with UEFI. The drive must be connected to the KVM. A person may have to allow it first, which can take up to 45 seconds. job_status tells the progress.",
		Annotations: destructive()}, nil, writeImage),
}

type powerInput struct {
	onPort
	Action string `json:"action" jsonschema:"which button"`
}

func power(ctx context.Context, c *call, in powerInput) (*mcp.CallToolResult, error) {
	return c.done(c.Power(ctx, in.Action))
}

type imageInput struct {
	onPort
	Image string `json:"image" jsonschema:"name of the disk image, from list_images"`
}

func writeImage(ctx context.Context, c *call, in imageInput) (*mcp.CallToolResult, error) {
	return started(c.WriteImage(ctx, in.Image))
}

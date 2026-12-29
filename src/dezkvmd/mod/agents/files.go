package agents

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

const (
	maxFile    = 64 << 10
	maxEntries = 500
)

var fileTools = []tool{
	define(auth.Files, mcp.Tool{Name: "list_files", Title: "List files on the USB drive",
		Description: "Lists a folder on the USB drive of a port. The drive must be connected to the KVM, see switch_drive.",
		Annotations: readOnly()}, nil, listFiles),
	define(auth.Files, mcp.Tool{Name: "read_file", Title: "Read a text file",
		Description: "Reads a text file of up to 64 KB from the USB drive of a port.",
		Annotations: readOnly()}, nil, readFile),
	define(auth.Files, mcp.Tool{Name: "write_file", Title: "Write a text file",
		Description: "Writes a text file of up to 64 KB to the USB drive of a port. Folders are made as needed.",
		Annotations: destructive()}, nil, writeFile),
	define(auth.Files, mcp.Tool{Name: "copy_files", Title: "Copy files between drives",
		Description: "Starts copying files and folders from the USB drive of one port to that of another one. Both must be connected to the KVM. job_status tells the progress.",
		Annotations: destructive()}, options{"existing": operate.ExistingFiles}, copyFiles),
	define(auth.Files, mcp.Tool{Name: "switch_drive", Title: "Connect the USB drive to the other side",
		Description: "Connects the USB drive of a port to the KVM, where the file tools can use it, or to the computer, which then sees it as a USB stick. Eject it on the computer before you take it away."},
		options{"to": operate.DriveSides}, switchDrive),
}

type pathInput struct {
	onPort
	Path string `json:"path" jsonschema:"path on the USB drive, such as /logs/setup.txt"`
}

type folderInput struct {
	onPort
	Path string `json:"path,omitempty" jsonschema:"folder on the USB drive, the top one if left out"`
}

func listFiles(_ context.Context, c *call, in folderInput) (*mcp.CallToolResult, error) {
	name, list, more, err := c.ListFiles(in.Path, maxEntries)
	if err != nil {
		return nil, err
	}
	answer := map[string]any{"path": name, "entries": list}
	if more {
		answer["note"] = fmt.Sprintf("only the first %d entries", maxEntries)
	}
	return sayJSON(answer), nil
}

func readFile(_ context.Context, c *call, in pathInput) (*mcp.CallToolResult, error) {
	file, info, err := c.OpenFile(in.Path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info.Size() > maxFile {
		return nil, fmt.Errorf("%s has %d bytes, only text files up to %d can be read", path.Base(in.Path), info.Size(), maxFile)
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxFile))
	if err != nil {
		return nil, errors.New("the file cannot be read, the USB drive may be broken")
	}
	text, ok := textOf(raw)
	if !ok {
		return nil, fmt.Errorf("%s is not a text file", path.Base(in.Path))
	}
	return say("%s", text), nil
}

// textOf also reads UTF-16, which PowerShell of Windows writes with >.
func textOf(raw []byte) (string, bool) {
	var order binary.ByteOrder
	switch {
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		order = binary.LittleEndian
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		order = binary.BigEndian
	default:
		text := strings.TrimPrefix(string(raw), "\uFEFF")
		return text, utf8.ValidString(text) && !strings.Contains(text, "\x00")
	}
	units := []uint16{}
	for raw = raw[2:]; len(raw) >= 2; raw = raw[2:] {
		units = append(units, order.Uint16(raw))
	}
	return string(utf16.Decode(units)), true
}

type writeInput struct {
	pathInput
	Text    string `json:"text" jsonschema:"the whole content of the file"`
	Replace bool   `json:"replace,omitempty" jsonschema:"replace the file if it exists"`
}

func writeFile(_ context.Context, c *call, in writeInput) (*mcp.CallToolResult, error) {
	if len(in.Text) > maxFile {
		return nil, fmt.Errorf("the text has %d bytes, at most %d can be written", len(in.Text), maxFile)
	}
	return c.done(c.WriteFile(in.Path, []byte(in.Text), in.Replace))
}

type copyInput struct {
	From     string   `json:"from_port" jsonschema:"name or ID of the port to copy from"`
	Paths    []string `json:"paths" jsonschema:"files and folders on its USB drive"`
	To       string   `json:"to_port" jsonschema:"name or ID of the port to copy to"`
	Folder   string   `json:"to_folder,omitempty" jsonschema:"folder on the other USB drive, the top one if left out"`
	Existing string   `json:"existing,omitempty" jsonschema:"what to do with files that exist there: skip them, replace them, or keep both. skip if left out"`
	HandOver bool     `json:"hand_over,omitempty" jsonschema:"connect the other USB drive to its computer when the copy is complete"`
}

func (in copyInput) portName() string { return in.From }

func copyFiles(_ context.Context, c *call, in copyInput) (*mcp.CallToolResult, error) {
	if in.From == "" || in.To == "" {
		return nil, errors.New("copy_files needs from_port and to_port")
	}
	return started(c.CopyFiles(operate.Copy{To: in.To, Paths: in.Paths, Folder: in.Folder, Existing: in.Existing, HandOver: in.HandOver}))
}

type switchInput struct {
	onPort
	To string `json:"to" jsonschema:"where to connect it"`
}

func switchDrive(_ context.Context, c *call, in switchInput) (*mcp.CallToolResult, error) {
	if err := c.SwitchDrive(in.To); err != nil {
		return nil, err
	}
	return say("%s. It may take some seconds until it shows up.", c.Action), nil
}

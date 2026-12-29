package roothelper

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"

	"golang.org/x/sys/unix"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm/storage"
)

// client asks the helper that listens on the socket.
type client struct{ socket string }

func (c client) Mount(disk, id string) (string, error) {
	folder, _, err := c.ask(request{Do: "mount", Disk: disk, ID: id}, "")
	return folder, err
}

func (c client) Unmount(disk string) error { return c.just(request{Do: "unmount", Disk: disk}) }
func (c client) Forget(id string) error    { return c.just(request{Do: "forget", ID: id}) }
func (c client) Rescan(disk string) error  { return c.just(request{Do: "rescan", Disk: disk}) }
func (c client) Power(action string) error { return c.just(request{Do: "power", Action: action}) }

func (c client) Format(disk, partTable string, parts []storage.PartitionSpec) error {
	return c.just(request{Do: "format", Disk: disk, PartTable: partTable, Parts: parts})
}

func (c client) OpenDisk(disk string) (*os.File, error) {
	_, file, err := c.ask(request{Do: "open", Disk: disk}, disk)
	return file, err
}

func (c client) KernelLog() (*os.File, error) {
	_, file, err := c.ask(request{Do: "log"}, "/dev/kmsg")
	return file, err
}

func (c client) just(req request) error {
	_, _, err := c.ask(req, "")
	return err
}

// ask sends the request and waits for the answer. file is the name of the
// file that has to come with it, "" for none.
func (c client) ask(req request, file string) (string, *os.File, error) {
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: c.socket, Net: "unix"})
	if err != nil {
		return "", nil, fmt.Errorf("%w (%v)", ErrNotRunning, err)
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return "", nil, err
	}
	raw, opened, err := readAnswer(conn, file)
	if err != nil {
		return "", nil, err
	}
	var ans answer
	if err = json.Unmarshal(raw, &ans); err != nil {
		err = errors.New("the helper stopped before it was done")
	} else if ans.Error != "" {
		err = errors.New(ans.Error)
	} else if file != "" && opened == nil {
		err = errors.New("the helper sent no file")
	}
	if err != nil && opened != nil {
		opened.Close()
		opened = nil
	}
	return ans.Folder, opened, err
}

func readAnswer(conn *net.UnixConn, name string) (raw []byte, file *os.File, err error) {
	buf, rights := make([]byte, 4096), make([]byte, unix.CmsgSpace(4))
	for {
		n, oobn, _, _, err := conn.ReadMsgUnix(buf, rights)
		raw = append(raw, buf[:max(n, 0)]...)
		if oobn > 0 {
			messages, _ := unix.ParseSocketControlMessage(rights[:oobn])
			for _, m := range messages {
				fds, _ := unix.ParseUnixRights(&m)
				for _, fd := range fds {
					if file != nil || name == "" {
						unix.Close(fd)
						continue
					}
					unix.CloseOnExec(fd)
					file = os.NewFile(uintptr(fd), name)
				}
			}
		}
		if errors.Is(err, io.EOF) || err == nil && n == 0 {
			return raw, file, nil
		}
		if err != nil {
			if file != nil {
				file.Close()
			}
			return nil, nil, err
		}
	}
}

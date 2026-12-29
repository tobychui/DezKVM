package roothelper

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm/storage"
)

// Every request has a connection of its own: one JSON object there, one back.
// An opened file comes along with the answer.
type request struct {
	Do        string                  `json:"do"`
	Disk      string                  `json:"disk,omitempty"`
	ID        string                  `json:"id,omitempty"`
	PartTable string                  `json:"part_table,omitempty"`
	Parts     []storage.PartitionSpec `json:"parts,omitempty"`
	Action    string                  `json:"action,omitempty"`
}

type answer struct {
	Folder string `json:"folder,omitempty"`
	Error  string `json:"error,omitempty"`
}

const (
	maxRequest     = 16 << 10
	requestTimeout = 5 * time.Second // for reading it, not for the work
)

type server struct {
	work Helper
	uid  uint32 // the only user besides root who gets an answer
}

// Serve runs the helper until the process is told to stop.
func Serve(mountFolder string) error {
	if os.Geteuid() != 0 {
		return errors.New("the helper has to run as root")
	}
	account, err := user.Lookup(User)
	if err != nil {
		return fmt.Errorf("the user %s is missing, install dezkvmd with install_service.sh: %w", User, err)
	}
	uid, err1 := strconv.ParseUint(account.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(account.Gid, 10, 32)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(Socket), 0755); err != nil {
		return err
	}
	listener, err := listen(Socket, int(gid))
	if err != nil {
		return err
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		listener.Close()
	}()
	ready()
	log.Printf("Helper of dezkvmd ready for the user %s\n", User)
	s := &server{uid: uint32(uid), work: &here{
		folder: mountFolder, allowed: inPortUnit, owner: storage.Owner{UID: int(uid), GID: int(gid)},
	}}
	return s.serve(listener)
}

// ready tells systemd that the web part can start now (Type=notify).
func ready() {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		log.Printf("Helper: systemd cannot be told: %v\n", err)
		return
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("READY=1"))
}

// listen opens the socket for root and one group.
func listen(path string, gid int) (*net.UnixListener, error) {
	_ = os.Remove(path) // left behind by a helper that was killed
	old := unix.Umask(0177)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	unix.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(os.Chown(path, 0, gid), os.Chmod(path, 0660)); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

func (s *server) serve(listener *net.UnixListener) error {
	for {
		conn, err := listener.AcceptUnix()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			if err := s.handle(conn); err != nil {
				log.Printf("Helper: %v\n", err)
			}
		}()
	}
}

func (s *server) handle(conn *net.UnixConn) error {
	uid, err := peerOf(conn)
	if err != nil {
		return err
	}
	if uid != 0 && uid != s.uid {
		return fmt.Errorf("refused a request of the user %d", uid)
	}
	conn.SetReadDeadline(time.Now().Add(requestTimeout))
	var req request
	if err := json.NewDecoder(io.LimitReader(conn, maxRequest)).Decode(&req); err != nil {
		return fmt.Errorf("a request cannot be read: %w", err)
	}
	folder, file, err := s.do(req)
	ans := answer{Folder: folder}
	if err != nil {
		log.Printf("Helper: %s %s%s: %v\n", req.Do, req.Disk, req.Action, err)
		ans.Error = err.Error()
	} else if req.Do != "log" {
		log.Printf("Helper: %s %s%s\n", req.Do, req.Disk, req.Action)
	}
	raw, err := json.Marshal(ans)
	if err != nil {
		return err
	}
	var rights []byte
	if file != nil {
		defer file.Close()
		rights = unix.UnixRights(int(file.Fd()))
	}
	_, _, err = conn.WriteMsgUnix(raw, rights, nil)
	return err
}

func (s *server) do(req request) (folder string, file *os.File, err error) {
	switch req.Do {
	case "mount":
		folder, err = s.work.Mount(req.Disk, req.ID)
	case "unmount":
		err = s.work.Unmount(req.Disk)
	case "forget":
		err = s.work.Forget(req.ID)
	case "format":
		err = s.work.Format(req.Disk, req.PartTable, req.Parts)
	case "open":
		file, err = s.work.OpenDisk(req.Disk)
	case "rescan":
		err = s.work.Rescan(req.Disk)
	case "power":
		err = s.work.Power(req.Action)
	case "log":
		file, err = s.work.KernelLog()
	default:
		err = fmt.Errorf("unknown request %q", req.Do)
	}
	return folder, file, err
}

// peerOf returns the user at the other end, as the kernel knows it.
func peerOf(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return cred.Uid, nil
}

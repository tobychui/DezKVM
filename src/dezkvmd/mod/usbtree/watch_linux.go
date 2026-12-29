package usbtree

import (
	"bytes"
	"context"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// A plugged unit reports its devices one after the other
	quietTime   = 300 * time.Millisecond
	longestWait = 1500 * time.Millisecond
)

// Watch calls changed soon after the kernel reported a USB device coming or
// going, once for a burst of messages. It returns when ctx ends, or with an
// error if the kernel messages cannot be received.
func Watch(ctx context.Context, changed func()) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.NETLINK_KOBJECT_UEVENT)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Groups: 1}); err != nil {
		return err
	}
	// Wake up regularly to see ctx ending and quiet periods passing
	timeout := unix.NsecToTimeval(int64(100 * time.Millisecond))
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &timeout); err != nil {
		return err
	}

	buf := make([]byte, 64<<10)
	var first, last time.Time
	for ctx.Err() == nil {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		now := time.Now()
		switch {
		case err == unix.EAGAIN || err == unix.EINTR:
		case err == unix.ENOBUFS:
			last = now // messages were lost: look at everything again
		case err != nil:
			return err
		case concerns(buf[:n]):
			last = now
		}
		if last.IsZero() {
			continue
		}
		if first.IsZero() {
			first = last
		}
		if now.Sub(last) >= quietTime || now.Sub(first) >= longestWait {
			first, last = time.Time{}, time.Time{}
			changed()
		}
	}
	return nil
}

var (
	watchedActions    = [][]byte{[]byte("add@"), []byte("remove@"), []byte("bind@"), []byte("unbind@")}
	watchedSubsystems = map[string]bool{"usb": true, "tty": true, "video4linux": true, "sound": true, "block": true}
)

func concerns(message []byte) bool {
	for _, action := range watchedActions {
		if !bytes.HasPrefix(message, action) {
			continue
		}
		for _, field := range bytes.Split(message, []byte{0}) {
			if name, ok := strings.CutPrefix(string(field), "SUBSYSTEM="); ok {
				return watchedSubsystems[name]
			}
		}
	}
	return false
}

// WatchKernelLog calls trouble with the USB position of every device that the
// kernel has problems with, starting with the messages from now on. f is
// /dev/kmsg, opened without blocking.
func WatchKernelLog(ctx context.Context, f *os.File, trouble func(path string)) {
	fd := int(f.Fd())
	if _, err := unix.Seek(fd, 0, unix.SEEK_END); err != nil {
		return
	}
	buf := make([]byte, 8<<10)
	for ctx.Err() == nil {
		n, err := unix.Read(fd, buf)
		if err == unix.EAGAIN {
			fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
			unix.Poll(fds, 500)
			continue
		}
		if err == unix.EPIPE || err == unix.EINTR {
			continue // older messages were overwritten, go on with the next
		}
		if err != nil || n <= 0 {
			return
		}
		// "level,sequence,time,flags;text\n KEY=value..."
		_, text, _ := strings.Cut(string(buf[:n]), ";")
		text, _, _ = strings.Cut(text, "\n")
		if path := ParseKernelMessage(text); path != "" {
			trouble(path)
		}
	}
}

package usbcapture

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A browser whose computer fell asleep does not close its connection, it just
// takes nothing more. HTTP/2 has its own limit, see newHTTPServer.
func TestStreamEndsWithoutBrowser(t *testing.T) {
	before := watcherTime
	watcherTime = 300 * time.Millisecond
	defer func() { watcherTime = before }()

	i := &Instance{Config: &Config{VideoConfig: &VideoConfig{}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i.ServeVideoStream(w, r, "a")
	}))
	defer srv.Close()
	show := func(d time.Duration) {
		picture := []byte("\xff\xd8" + strings.Repeat("x", 200_000) + "\xff\xd9")
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			i.pictures.Show(picture)
		}
	}
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}

	// The capture card may be away for longer than that
	reading := make(chan int64)
	go func() {
		_ = conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
		n, _ := io.Copy(io.Discard, conn)
		reading <- n
	}()
	show(200 * time.Millisecond)
	time.Sleep(500 * time.Millisecond)
	_, sent := i.Sent("a")
	show(300 * time.Millisecond)
	if _, now := i.Sent("a"); now <= sent || !i.Watched() {
		t.Fatalf("the stream did not go on after a pause: %d and %d pictures", sent, now)
	}
	if n := <-reading; n < 1_000_000 {
		t.Fatalf("only %d bytes arrived", n)
	}

	// From here on nobody reads. The buffers of the network take some pictures
	// before it is noticed.
	for start := time.Now(); i.Watched(); show(50 * time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("the stream goes on though nobody takes the pictures")
		}
	}
}

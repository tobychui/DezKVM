package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// sleepyConn is the connection of a computer that falls asleep: it stays open,
// but takes nothing more.
type sleepyConn struct {
	net.Conn
	asleep *sync.RWMutex // locked while it sleeps
}

func (c sleepyConn) Read(p []byte) (int, error) {
	c.asleep.RLock()
	defer c.asleep.RUnlock()
	return c.Conn.Read(p)
}

// Over HTTP/2 a browser says how much it takes ahead. The stream stops either
// there or, if that is a lot, when the network takes no more.
func TestStreamEndsWithoutBrowser(t *testing.T) {
	for name, ahead := range map[string]int{"little ahead": 1 << 20, "a lot ahead": 256 << 20} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testSleepyBrowser(t, ahead)
		})
	}
}

func testSleepyBrowser(t *testing.T, ahead int) {
	ended := make(chan struct{})
	config := newHTTPServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(ended)
		connection := http.NewResponseController(w)
		for piece := make([]byte, 100_000); ; { // as mod/usbcapture sends the video
			_ = connection.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
			if _, err := w.Write(piece); err != nil {
				return
			}
		}
	}))
	if config.HTTP2 == nil || config.HTTP2.WriteByteTimeout == 0 {
		t.Fatal("no time limit for a browser that is gone")
	}
	config.HTTP2.WriteByteTimeout = 300 * time.Millisecond
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = config
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	var asleep sync.RWMutex
	client := srv.Client()
	transport := client.Transport.(*http.Transport)
	transport.HTTP2 = &http.HTTP2Config{MaxReceiveBufferPerStream: ahead, MaxReceiveBufferPerConnection: ahead}
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		return sleepyConn{conn, &asleep}, err
	}
	answer, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	if answer.ProtoMajor != 2 {
		t.Fatalf("the test uses %s", answer.Proto)
	}
	go func() { _, _ = io.Copy(io.Discard, answer.Body) }()
	select {
	case <-ended:
		t.Fatal("the stream ended though the browser takes it")
	case <-time.After(900 * time.Millisecond):
	}

	awake := make(chan struct{})
	defer close(awake)
	go func() {
		asleep.Lock()
		defer asleep.Unlock()
		<-awake
	}()
	select {
	case <-ended:
	case <-time.After(20 * time.Second): // TLS alone needs 5 s to say goodbye
		t.Fatal("the stream goes on though nobody takes it")
	}
}

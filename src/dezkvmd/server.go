package main

/*
	server.go - the web server, which can move to another port while running

	One port takes both HTTPS and plain HTTP. HTTPS is always there, so the
	page stays reachable whatever is set for the reverse proxy.
*/

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

const (
	// oldPortTime is how long requests on the old port may take to finish.
	oldPortTime = 5 * time.Second
	// firstByteTime and headerTime end connections that say nothing. There is
	// no limit for whole requests: streams and uploads may take hours.
	firstByteTime = 10 * time.Second
	headerTime    = 10 * time.Second
	idleTime      = 2 * time.Minute
	maxHeaderSize = 64 << 10
	// goneTime is how long a browser may take nothing of what is sent to it.
	goneTime = 20 * time.Second
)

type server struct {
	handler http.Handler
	tls     *tls.Config
	failed  chan error // receives the error that ended the current listener

	mu      sync.Mutex
	current *listening
	port    int
}

// listening is what serves one port.
type listening struct {
	split         *splitListener
	secure, plain *http.Server
}

func newServer(handler http.Handler, certificate *certificate) *server {
	return &server{
		handler: handler,
		tls:     &tls.Config{GetCertificate: certificate.get, MinVersion: tls.VersionTLS12},
		failed:  make(chan error, 2),
	}
}

func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ErrorLog:          quietServerLog(),
		ReadHeaderTimeout: headerTime,
		IdleTimeout:       idleTime,
		MaxHeaderBytes:    maxHeaderSize,
		// Over HTTP/2 all requests of a browser share one connection. When
		// nothing gets through it any more, the time limit that a stream has
		// for itself cannot end the stream.
		HTTP2: &http.HTTP2Config{WriteByteTimeout: goneTime},
	}
}

// listen serves on the port. If the server runs already, it moves there: the
// old port is only given up once the new one works.
func (s *server) listen(port int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil && s.port == port {
		return nil
	}
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("port %d is used by another program", port)
		}
		return fmt.Errorf("port %d cannot be used: %w", port, err)
	}
	next := &listening{
		split:  splitTLS(listener),
		secure: newHTTPServer(s.handler),
		plain:  newHTTPServer(plainHTTP(s.handler)),
	}
	next.secure.TLSConfig = s.tls.Clone()
	previous := s.current
	s.current, s.port = next, port
	go func() { s.watch(next.secure.ServeTLS(next.split.secure, "", "")) }()
	go func() { s.watch(next.plain.Serve(next.split.plain)) }()
	if previous != nil {
		log.Printf("Listening on port %d now\n", port)
		// Streams that are still open go on until the browser leaves
		go previous.shutdown()
	}
	return nil
}

func (s *server) watch(err error) {
	if !errors.Is(err, http.ErrServerClosed) {
		s.failed <- err
	}
}

func (l *listening) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), oldPortTime)
	defer cancel()
	l.split.Close()
	go func() { _ = l.plain.Shutdown(ctx) }()
	_ = l.secure.Shutdown(ctx)
}

// keepPort stores the port that is in use, after another one did not work.
func (s *server) keepPort() {
	s.mu.Lock()
	port := s.port
	s.mu.Unlock()
	if _, err := settingsStore.UpdateHost(func(h *settings.Host) { h.Port = port }); err != nil {
		log.Printf("Saving the port failed: %v\n", err)
	}
}

/* ---- HTTPS and HTTP on one port ---- */

// splitListener sorts the connections of a port by their first byte.
type splitListener struct {
	net.Listener
	secure, plain *half
}

// half is the listener for one kind of connection.
type half struct {
	of     *splitListener
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func splitTLS(listener net.Listener) *splitListener {
	s := &splitListener{Listener: listener}
	s.secure = &half{of: s, conns: make(chan net.Conn), closed: make(chan struct{})}
	s.plain = &half{of: s, conns: make(chan net.Conn), closed: make(chan struct{})}
	go s.accept()
	return s
}

func (s *splitListener) accept() {
	for {
		conn, err := s.Listener.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			// Such as too many open files, which gets better by itself
			log.Printf("Accepting a connection failed: %v\n", err)
			time.Sleep(time.Second)
			continue
		}
		go s.sort(conn)
	}
}

func (s *splitListener) sort(conn net.Conn) {
	first := make([]byte, 1)
	_ = conn.SetReadDeadline(time.Now().Add(firstByteTime))
	if _, err := conn.Read(first); err != nil {
		conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	to := s.plain
	if first[0] == 0x16 { // the start of a TLS handshake
		to = s.secure
	}
	select {
	case to.conns <- &sortedConn{Conn: conn, first: first}:
	case <-to.closed:
		conn.Close()
	}
}

func (h *half) Accept() (net.Conn, error) {
	select {
	case conn := <-h.conns:
		return conn, nil
	case <-h.closed:
		return nil, net.ErrClosed
	}
}

func (h *half) Close() error {
	h.once.Do(func() { close(h.closed) })
	return nil
}

func (h *half) Addr() net.Addr { return h.of.Listener.Addr() }

// sortedConn gives back the byte that was read to sort it.
type sortedConn struct {
	net.Conn
	first []byte
}

func (c *sortedConn) Read(p []byte) (int, error) {
	if len(c.first) > 0 && len(p) > 0 {
		n := copy(p, c.first)
		c.first = c.first[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

/* ---- Log ---- */

// quietServerLog drops the message that every browser causes with a
// self-signed certificate.
func quietServerLog() *log.Logger {
	return log.New(serverLogFilter{}, "", 0)
}

type serverLogFilter struct{}

func (serverLogFilter) Write(line []byte) (int, error) {
	if !strings.Contains(string(line), "TLS handshake error") {
		log.Print(string(line))
	}
	return len(line), nil
}

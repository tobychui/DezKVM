package automation

/*
	automation - the REST API for scripts, at /api/automation/v1

	Scripts do the same things as AI agents (mod/operate), but get answers that
	are easy for programs: full pictures, files of any size, and errors with a
	code. They use API keys, which are access tokens of their own kind.

	The reference for people is API.md, the one for programs openapi.json in
	this folder. Tests compare both with the routes here, so everything new has
	to be described there.
*/

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/control"
	"imuslab.com/dezkvm/dezkvmd/mod/db"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

const (
	// Prefix is where the API is.
	Prefix = "/api/automation/v1"

	// maxBody is for JSON, files are not limited.
	maxBody = 256 << 10
	// quietTime is how long a script may send or take nothing of a file.
	quietTime = 60 * time.Second
	// busyWait is what scripts are told when somebody else uses the port.
	busyWait = "5" // seconds
)

// Options are what the server works with.
type Options struct {
	Operator *operate.Operator
	Hub      *events.Hub
	DB       *db.DB        // for the webhooks
	HostName func() string // of this KVM
	Log      func(format string, v ...any)
}

// Server answers scripts.
type Server struct {
	Options
	Webhooks *Webhooks
	feed     *feed
	mux      *http.ServeMux
}

//go:embed API.md openapi.json dezkvm.py
var files embed.FS

// open are the files that everybody may read. There is nothing secret in them,
// and they are linked in the page.
var open = map[string]string{"/API.md": "text/plain; charset=utf-8", "/openapi.json": "application/json", "/dezkvm.py": "text/x-python; charset=utf-8"}

// PinOf returns the public key of a certificate in the form that curl and the
// Python library take, so scripts can trust a certificate that nobody signed.
// It stays the same when dezkvmd renews its own one.
func PinOf(c *x509.Certificate) string {
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return "sha256//" + base64.StdEncoding.EncodeToString(sum[:])
}

type route struct {
	pattern string // method and path. With {port} the call is about that port
	need    auth.Permission
	// action is for the activity log if the call fails before it has said
	// what it does. Calls without it only write down what they did.
	action string
	run    func(*request) error
}

var routes = slices.Concat(portRoutes, fileRoutes, jobRoutes, eventRoutes)

// New returns the server.
func New(o Options) (*Server, error) {
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}
	s := &Server{Options: o, mux: http.NewServeMux()}
	s.feed = newFeed(o.Operator, o.Hub)
	var err error
	if s.Webhooks, err = openWebhooks(o, s.feed); err != nil {
		s.feed.close()
		return nil, err
	}
	for _, route := range routes {
		method, path, _ := strings.Cut(route.pattern, " ")
		s.mux.HandleFunc(method+" "+Prefix+path, func(w http.ResponseWriter, r *http.Request) { s.serve(w, r, route) })
	}
	return s, nil
}

// Close ends the webhooks.
func (s *Server) Close() {
	s.Webhooks.close()
	s.feed.close()
}

type agentKey struct{}

// ServeHTTP checks the API key.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path := strings.TrimPrefix(r.URL.Path, Prefix)
	if kind := open[path]; kind != "" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		w.Header().Set("Content-Type", kind)
		content, _ := files.ReadFile(path[1:])
		_, _ = w.Write(content)
		return
	}
	agent := s.Operator.Auth.AgentOf(r)
	switch {
	case agent == nil:
		w.Header().Set("WWW-Authenticate", `Bearer realm="DezKVM"`)
		refuse(w, http.StatusUnauthorized, "unauthorized", "the API key is missing or not valid any more. Send it as “Authorization: Bearer <key>”. Keys are made on the page “API keys” of DezKVM")
		return
	case agent.Token.Kind != auth.ScriptToken:
		refuse(w, http.StatusForbidden, string(operate.NotAllowed), "this is the access token of an AI agent. Scripts need a key from the page “API keys” of DezKVM")
		return
	}
	handler, pattern := s.mux.Handler(r)
	if pattern == "" {
		s.noRoute(w, r, handler)
		return
	}
	ctx, end := s.Operator.Begin(context.WithValue(r.Context(), agentKey{}, agent), agent)
	defer end()
	s.mux.ServeHTTP(w, r.WithContext(ctx))
}

// noRoute answers in JSON what the mux would say in words.
func (s *Server) noRoute(w http.ResponseWriter, r *http.Request, handler http.Handler) {
	said := &statusOnly{header: w.Header()}
	handler.ServeHTTP(said, r)
	message := "there is nothing at " + r.URL.Path + ", see " + Prefix + "/openapi.json"
	if said.status == http.StatusMethodNotAllowed {
		message = r.Method + " does not work here, use " + w.Header().Get("Allow")
	}
	refuse(w, said.status, string(operate.NotFound), message)
}

type statusOnly struct {
	header http.Header
	status int
}

func (s *statusOnly) Header() http.Header         { return s.header }
func (s *statusOnly) WriteHeader(status int)      { s.status = status }
func (s *statusOnly) Write(p []byte) (int, error) { return len(p), nil }

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	out := json.NewEncoder(w)
	out.SetEscapeHTML(false) // people read it in a terminal, no browser shows it as a page
	_ = out.Encode(v)
}

type problem struct {
	Error    string `json:"error"` // for people
	Code     string `json:"code"`  // for programs
	Received *int64 `json:"received_bytes,omitempty"`
}

func refuse(w http.ResponseWriter, status int, code, message string) {
	answer(w, status, problem{Error: message, Code: code})
}

/* ---- One request ---- */

// request is what a route works with.
type request struct {
	*operate.Call
	server   *Server
	ctx      context.Context
	w        http.ResponseWriter
	r        *http.Request
	query    url.Values  // what nobody has asked for yet
	wrong    error       // the first parameter that makes no sense
	received *int64      // of an upload, for errors
	stopped  atomic.Bool // nothing more is read
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request, route route) {
	ctx := r.Context()
	agent := ctx.Value(agentKey{}).(*auth.Agent)
	var port *string
	if name := r.PathValue("port"); name != "" {
		port = &name
	}
	rq := &request{server: s, ctx: ctx, w: w, r: r, query: r.URL.Query()}
	err := s.Operator.Do(ctx, agent, route.need, port, route.action, func(c *operate.Call) error {
		rq.Call = c
		return route.run(rq)
	})
	if err != nil {
		s.fail(rq, err)
	}
}

var statusOf = map[operate.Code]int{
	operate.BadInput: http.StatusBadRequest, operate.NotAllowed: http.StatusForbidden, operate.NotFound: http.StatusNotFound,
	operate.Exists: http.StatusConflict, operate.Paused: http.StatusConflict, operate.Busy: http.StatusConflict,
	operate.DriveAway: http.StatusConflict, operate.WrongPart: http.StatusConflict, operate.NotConnected: http.StatusConflict,
	operate.Unavailable: http.StatusServiceUnavailable, operate.Failed: http.StatusInternalServerError,
}

func (s *Server) fail(rq *request, err error) {
	code := s.Operator.CodeOf(err)
	status, message := statusOf[code], err.Error()
	var paused control.PausedError
	switch {
	case context.Cause(rq.ctx) == operate.ErrRemoved:
		status, code, message = http.StatusUnauthorized, "unauthorized", "the API key was removed"
	case context.Cause(rq.ctx) == operate.ErrChanged:
		status, code, message = http.StatusForbidden, operate.NotAllowed, "what this API key may do was changed"
	case errors.As(err, &paused):
		message = fmt.Sprintf("%s took over this computer at %s. It goes on when a person lets agents and scripts continue on this port in DezKVM",
			paused.By, paused.Since.Local().Format("15:04"))
	case code == operate.Busy:
		rq.w.Header().Set("Retry-After", busyWait)
	}
	answer(rq.w, status, problem{message, string(code), rq.received})
}

func bad(format string, v ...any) error { return operate.Wrong(format, v...) }

// read takes the JSON of the request.
func (rq *request) read(into any) error {
	if err := rq.parameters(); err != nil {
		return err
	}
	raw, err := rq.small(maxBody)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return bad("the body has to be JSON as described: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	if decoder.More() {
		return bad("there is something behind the JSON of the body")
	}
	return nil
}

// small reads all of a request that is not a file for a drive.
func (rq *request) small(most int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body{rq}, most+1))
	switch {
	case err != nil:
		return nil, bad("the request was cut off")
	case int64(len(raw)) > most:
		return nil, bad("the request may have at most %d KB", most>>10)
	}
	return raw, nil
}

func (rq *request) reply(status int, v any) error {
	answer(rq.w, status, v)
	return nil
}

// done answers with the sentence that is in the activity log.
func (rq *request) done(err error) error {
	if err != nil {
		return err
	}
	return rq.reply(http.StatusOK, map[string]string{"done": rq.Action})
}

/* ---- Parameters of the address ---- */

func (rq *request) text(name, otherwise string) string {
	if !rq.query.Has(name) {
		return otherwise
	}
	value := rq.query.Get(name)
	rq.query.Del(name)
	return value
}

func (rq *request) number(name string, otherwise float64) float64 {
	text := rq.text(name, "")
	if text == "" {
		return otherwise
	}
	value, err := strconv.ParseFloat(text, 64)
	if (err != nil || value != value) && rq.wrong == nil {
		rq.wrong = bad("%s has to be a number", name)
	}
	return value
}

func (rq *request) whole(name string, otherwise int64) int64 {
	text := rq.text(name, "")
	if text == "" {
		return otherwise
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil && rq.wrong == nil {
		rq.wrong = bad("%s has to be a whole number", name)
	}
	return value
}

func (rq *request) flag(name string) bool {
	switch rq.text(name, "false") {
	case "true", "1", "":
		return true
	case "false", "0":
		return false
	}
	if rq.wrong == nil {
		rq.wrong = bad("%s can be true or false", name)
	}
	return false
}

// seconds is a time to wait.
func (rq *request) seconds(name string, otherwise float64) time.Duration {
	value := rq.number(name, otherwise)
	if !(value >= 0 && value <= operate.LongestWait.Seconds()) && rq.wrong == nil {
		rq.wrong = bad("%s can be 0 to %g. Ask again to wait longer", name, operate.LongestWait.Seconds())
	}
	return time.Duration(value * float64(time.Second))
}

// parameters reports what is wrong with the parameters. All have to be read
// before, what is left is a mistake.
func (rq *request) parameters() error {
	for name := range rq.query {
		return bad("there is no parameter %q", name)
	}
	return rq.wrong
}

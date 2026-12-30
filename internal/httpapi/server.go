// Package httpapi serves the core's operations over HTTP. Its routes come from the operation list.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/reference"
)

const (
	maxInput  = 1 << 20
	heartbeat = 15 * time.Second
	// RunHeader carries the run ID of the client that holds the jig.
	RunHeader = "Jig-Run"
)

// Tokens checks a token and returns its name.
type Tokens interface {
	Check(token string) (name string, ok bool, err error)
}

// Config configures the API.
type Config struct {
	Core      *core.Core
	Tokens    Tokens
	Log       *slog.Logger
	Heartbeat time.Duration // on streams, so that a proxy does not close them; default 15 s
}

type server struct {
	Config
	mux *http.ServeMux
}

type clientKey struct{}

// New returns the API's handler. The token check is in front of every path.
func New(cfg Config) http.Handler {
	if cfg.Heartbeat == 0 {
		cfg.Heartbeat = heartbeat
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	s := &server{Config: cfg, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /v1/ops", s.listOperations)
	s.mux.HandleFunc("GET /v1/reference", s.reference)
	s.mux.HandleFunc("POST /v1/ops/{name}", s.operate)
	s.mux.HandleFunc("PUT /v1/bundles", s.upload)
	s.mux.HandleFunc("GET /v1/runs/{id}/record", s.runRecord)
	s.mux.HandleFunc("/", unknownPath)
	return http.HandlerFunc(s.authenticate)
}

// NewServer returns an HTTP server for the API. It has no write limit, because streams stay open.
func NewServer(h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:                      h,
		ReadHeaderTimeout:            10 * time.Second,
		IdleTimeout:                  2 * time.Minute,
		DisableGeneralOptionsHandler: true, // "OPTIONS *" needs a token too
		ErrorLog:                     slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

func (s *server) authenticate(w http.ResponseWriter, r *http.Request) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	var name string
	ok := false
	if strings.EqualFold(scheme, "Bearer") && token != "" {
		var err error
		if name, ok, err = s.Tokens.Check(token); err != nil {
			s.Log.Error("cannot read the tokens; refusing everyone", "error", err)
			w.Header().Set("Connection", "close")
			reply(w, core.Failed(core.TokensUnreadable))
			return
		}
	}
	if !ok {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		s.Log.Warn("refused a request without a valid token", "from", host)
		w.Header().Set("Connection", "close") // do not read a body nobody will use
		reply(w, core.Failed(core.Unauthorized))
		return
	}
	if r.URL.Path != path.Clean(r.URL.Path) { // the mux would answer with a redirect
		unknownPath(w, r)
		return
	}
	ctx, cancel := context.WithCancelCause(context.WithValue(r.Context(), clientKey{}, name))
	defer cancel(nil)
	go s.watchToken(ctx, token, cancel)
	s.mux.ServeHTTP(w, r.WithContext(ctx))
}

// watchToken ends a request that is still running when its token is revoked, such as a stream.
func (s *server) watchToken(ctx context.Context, token string, cancel context.CancelCauseFunc) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if _, ok, err := s.Tokens.Check(token); err == nil && !ok {
			cancel(core.Unauthorized)
			return
		}
	}
}

func unknownPath(w http.ResponseWriter, _ *http.Request) {
	reply(w, core.Failed(core.NotFound("unknown_path", "The jig has no such path or method. GET /v1/ops lists what it offers.")))
}

func client(r *http.Request) string {
	name, _ := r.Context().Value(clientKey{}).(string)
	return name
}

func (s *server) listOperations(w http.ResponseWriter, _ *http.Request) {
	reply(w, core.Result{OK: true, Observed: map[string]any{"operations": s.Core.Operations()}})
}

// reference is the operation reference, as markdown.
func (s *server) reference(w http.ResponseWriter, _ *http.Request) {
	reply(w, core.Result{OK: true, Observed: map[string]any{"markdown": reference.Markdown(s.Core.Operations())}})
}

func (s *server) operate(w http.ResponseWriter, r *http.Request) {
	input, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxInput))
	if err != nil {
		reply(w, core.Failed(bodyError(err, maxInput)))
		return
	}
	out := &stream{w: w}
	stop := func() {}
	if s.Core.Streams(r.PathValue("name")) {
		stop = out.beat(s.Heartbeat)
	}
	res := s.Core.Do(r.Context(), core.Request{
		Operation: r.PathValue("name"), Input: input, Client: client(r), RunID: r.Header.Get(RunHeader),
	}, out.write)
	stop()
	switch {
	case !out.started && (!res.OK || res.Observed != nil):
		reply(w, res)
	case !res.OK:
		_ = out.fail(res)
	case !out.started:
		_ = out.start()
	}
}

// runRecord sends the record of an ended run. It is not an operation, because its answer is an archive.
func (s *server) runRecord(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	write, err := s.Core.RunRecord(id)
	if err != nil {
		reply(w, core.Failed(err))
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.tar.gz"`)
	if err := write(&guarded{r.Context(), w}); err != nil {
		s.Log.Warn("a run record was not sent completely", "run", id, "error", err)
		panic(http.ErrAbortHandler) // break the connection, so that the client notices
	}
}

// guarded stops writing when the request is over, such as when its token is revoked.
type guarded struct {
	ctx context.Context
	w   io.Writer
}

func (g *guarded) Write(b []byte) (int, error) {
	if g.ctx.Err() != nil {
		return 0, context.Cause(g.ctx)
	}
	return g.w.Write(b)
}

// upload takes a bundle. It is not an operation in the list, because its input is an archive.
func (s *server) upload(w http.ResponseWriter, r *http.Request) {
	limit := s.Core.UploadLimit()
	if r.ContentLength > limit {
		w.Header().Set("Connection", "close")
		reply(w, s.Core.Refused("bundle.upload", client(r), r.Header.Get(RunHeader), core.TooLarge(limit)))
		return
	}
	body := &patient{ctx: r.Context(), r: http.MaxBytesReader(w, r.Body, limit), conn: http.NewResponseController(w)}
	res := s.Core.Upload(r.Context(), client(r), r.Header.Get(RunHeader), func() io.Reader { return body })
	_ = body.conn.SetReadDeadline(time.Time{})
	if !res.OK {
		w.Header().Set("Connection", "close") // do not read the rest
	}
	reply(w, res)
}

const uploadStall = 30 * time.Second

// patient reads a body as long as something keeps arriving.
type patient struct {
	ctx  context.Context
	r    io.Reader
	conn *http.ResponseController
}

func (p *patient) Read(b []byte) (int, error) {
	_ = p.conn.SetReadDeadline(time.Now().Add(uploadStall))
	n, err := p.r.Read(b)
	if p.ctx.Err() != nil { // the token was revoked, or the client is gone
		return 0, context.Cause(p.ctx)
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = core.Fail("upload_stalled", "The upload stopped arriving.")
	}
	return n, err
}

func bodyError(err error, limit int64) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return core.TooLarge(limit)
	}
	return core.BadInput("The request body could not be read: %v", err)
}

// stream writes one JSON object per line.
type stream struct {
	mu      sync.Mutex
	w       http.ResponseWriter
	started bool
}

func (s *stream) write(r core.Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.line(r)
}

// fail ends a started stream with an error. The status that the answer can no longer have is in the line.
func (s *stream) fail(r core.Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.line(struct {
		core.Result
		Status int `json:"status"`
	}{r, status(r)})
}

func (s *stream) start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.header()
}

func (s *stream) header() error {
	if !s.started {
		s.started = true
		s.w.Header().Set("Content-Type", "application/x-ndjson")
		s.w.Header().Set("Cache-Control", "no-store")
		s.w.Header().Set("X-Accel-Buffering", "no")
		s.w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(s.w).Flush()
}

func (s *stream) line(v any) error {
	if err := s.header(); err != nil {
		return err
	}
	if err := json.NewEncoder(s.w).Encode(v); err != nil {
		return err
	}
	return http.NewResponseController(s.w).Flush()
}

// beat sends a heartbeat line at every interval, also before the first observation: it shows the client and
// any proxy that the jig still listens.
func (s *stream) beat(every time.Duration) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				s.mu.Lock()
				_ = s.line(map[string]bool{"heartbeat": true})
				s.mu.Unlock()
			}
		}
	})
	return func() { close(done); wg.Wait() }
}

func status(r core.Result) int {
	if r.OK {
		return http.StatusOK
	}
	switch r.Error.Class {
	case core.ClassUnauthorized:
		return http.StatusUnauthorized
	case core.ClassInput:
		return http.StatusBadRequest
	case core.ClassNotFound:
		return http.StatusNotFound
	case core.ClassTooLarge:
		return http.StatusRequestEntityTooLarge
	case core.ClassConflict:
		return http.StatusConflict
	case core.ClassInternal:
		return http.StatusInternalServerError
	default:
		return http.StatusServiceUnavailable
	}
}

func reply(w http.ResponseWriter, r core.Result) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status(r))
	_ = json.NewEncoder(w).Encode(r)
}

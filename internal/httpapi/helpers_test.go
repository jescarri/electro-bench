package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/auth"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/httpapi"
)

type jig struct {
	t      *testing.T
	url    string
	token  string
	run    string // sent as Jig-Run when set
	tokens auth.Store
	log    *syncBuffer
	stop   func() // stops the service, as systemd would
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// startJig runs the real service code with the given drivers.
func startJig(t *testing.T, opts core.Options, drivers ...core.Driver) *jig {
	t.Helper()
	log := &syncBuffer{}
	if opts.DataDir == "" {
		opts.DataDir = t.TempDir()
	}
	opts.Log = slog.New(slog.NewTextHandler(log, nil))
	c, err := core.New(opts, drivers...)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	tokens := auth.Store{Path: filepath.Join(t.TempDir(), "tokens.json")}
	token, err := tokens.Create("agent")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = httpapi.NewServer(httpapi.New(httpapi.Config{Core: c, Tokens: tokens, Log: opts.Log, Heartbeat: 50 * time.Millisecond}), opts.Log)
	srv.Start()
	stop := func() { c.Close(); srv.Close() }
	t.Cleanup(stop)
	return &jig{t: t, stop: stop, url: srv.URL, token: token, tokens: tokens, log: log}
}

type reply struct {
	status int
	body   string
	OK     bool            `json:"ok"`
	Raw    json.RawMessage `json:"observed"`
	Error  struct {
		Code      string
		Reason    string
		Retryable *bool
		Details   map[string]any
	}
	At  string
	Run string
}

func (r reply) observed(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Raw, &m); err != nil {
		t.Fatalf("no observation in %s: %v", r.body, err)
	}
	return m
}

func (j *jig) do(method, path, body string) reply {
	j.t.Helper()
	req, err := http.NewRequest(method, j.url+path, strings.NewReader(body))
	if err != nil {
		j.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+j.token)
	if j.run != "" {
		req.Header.Set("Jig-Run", j.run)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		j.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		j.t.Fatal(err)
	}
	r := reply{status: resp.StatusCode, body: string(b)}
	if err := json.Unmarshal(b, &r); err != nil {
		j.t.Fatalf("%s %s: not JSON: %s", method, path, b)
	}
	return r
}

func (j *jig) op(name, input string) reply {
	j.t.Helper()
	return j.do("POST", "/v1/ops/"+name, input)
}

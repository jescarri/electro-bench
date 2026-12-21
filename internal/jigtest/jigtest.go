// Package jigtest runs the real service with fake drivers or devices, for tests at the HTTP API.
package jigtest

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/auth"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/httpapi"
)

// Jig is a client of a running service.
type Jig struct {
	T     testing.TB
	URL   string
	Token string
	Run   string // sent as Jig-Run when set
	Stop  func() // stops the service

	DataDir string
}

// Start runs the service. It stops when the test ends.
func Start(t testing.TB, opts core.Options, drivers ...core.Driver) *Jig {
	t.Helper()
	if opts.DataDir == "" {
		opts.DataDir = t.TempDir()
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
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
	srv := httptest.NewServer(httpapi.New(httpapi.Config{Core: c, Tokens: tokens, Log: opts.Log}))
	stop := func() { c.Close(); srv.Close() }
	t.Cleanup(stop)
	return &Jig{T: t, URL: srv.URL, Token: token, Stop: stop, DataDir: opts.DataDir}
}

// Reply is an answer of the jig.
type Reply struct {
	Status   int
	Body     string
	OK       bool            `json:"ok"`
	Observed json.RawMessage `json:"observed"`
	Error    struct {
		Code, Reason string
		Details      map[string]any
	} `json:"error"`
	Run string `json:"run"`
}

// Do sends a request.
func (j *Jig) Do(method, path string, body io.Reader) Reply {
	j.T.Helper()
	req, err := http.NewRequest(method, j.URL+path, body)
	if err != nil {
		j.T.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+j.Token)
	if j.Run != "" {
		req.Header.Set("Jig-Run", j.Run)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		j.T.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		j.T.Fatal(err)
	}
	r := Reply{Status: resp.StatusCode, Body: string(b)}
	if err := json.Unmarshal(b, &r); err != nil {
		j.T.Fatalf("%s %s: not JSON: %s", method, path, b)
	}
	return r
}

// Op runs an operation with a JSON input.
func (j *Jig) Op(name, input string) Reply {
	j.T.Helper()
	return j.Do(http.MethodPost, "/v1/ops/"+name, strings.NewReader(input))
}

// Observe runs an operation that must succeed, and decodes its observation.
func (j *Jig) Observe(name, input string, into any) {
	j.T.Helper()
	r := j.Op(name, input)
	if !r.OK {
		j.T.Fatalf("%s %s: %d %s", name, input, r.Status, r.Body)
	}
	if into != nil {
		if err := json.Unmarshal(r.Observed, into); err != nil {
			j.T.Fatalf("%s: %v in %s", name, err, r.Body)
		}
	}
}

// Take returns a client that holds the jig.
func (j *Jig) Take() *Jig {
	j.T.Helper()
	var took struct{ Run string }
	j.Observe("hold.take", "", &took)
	c := *j
	c.Run = took.Run
	return &c
}

// Eventually waits up to 5 seconds for something to become true.
func Eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("still not after 5 s: %s", what)
}

// Stream runs a stream operation and returns its lines. stop must be called.
func (j *Jig) Stream(name, input string) (lines <-chan string, stop func()) {
	j.T.Helper()
	req, err := http.NewRequest(http.MethodPost, j.URL+"/v1/ops/"+name, strings.NewReader(input))
	if err != nil {
		j.T.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+j.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		j.T.Fatal(err)
	}
	ch := make(chan string, 1000)
	go func() {
		defer close(ch)
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			ch <- sc.Text()
		}
	}()
	return ch, func() { _ = resp.Body.Close() }
}

package wifi

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/listen"
)

// Tokens checks the token that a browser sends as its proxy password.
type Tokens interface {
	Check(token string) (name string, ok bool, err error)
}

// proxy is the web proxy: a browser on the agent's machine reaches the board's pages through it, with the run ID as
// user name and the token as password. It reaches only what Destination allows.
type proxy struct {
	d       *Driver
	log     *slog.Logger
	srv     *http.Server
	ready   chan struct{} // closed once it listens, or gave up
	addr    string
	err     error
	reverse *httputil.ReverseProxy
}

// startProxy listens on the proxy's address, waiting for the interface if needed.
func (d *Driver) startProxy(ctx context.Context) {
	p := &proxy{d: d, log: d.opts.Log, ready: make(chan struct{})}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           d.dial(10 * time.Second),
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConnsPerHost:   4,
	}
	p.reverse = &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.User = nil
			r.Out.Host = r.In.Host
			r.Out.Header.Del("Proxy-Authorization")
			r.Out.Header.Del("Proxy-Connection")
		},
		ErrorHandler: p.failed,
		ErrorLog:     slog.NewLogLogger(p.log.Handler(), slog.LevelWarn),
	}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second,
		ErrorLog: slog.NewLogLogger(p.log.Handler(), slog.LevelWarn)}
	d.proxy = p
	go func() {
		l, err := listen.Listen(ctx, d.opts.ProxyListen, p.log)
		if err == nil {
			p.addr = l.Addr().String()
		}
		p.err = err
		close(p.ready)
		if err != nil {
			if ctx.Err() == nil {
				p.log.Error("the web proxy does not listen", "listen", d.opts.ProxyListen, "error", err)
			}
			return
		}
		p.log.Info("the web proxy is ready", "listen", p.addr)
		if err := p.srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			p.log.Error("the web proxy stopped", "error", err)
		}
	}()
}

// ProxyAddr waits until the web proxy listens and returns its address.
func (d *Driver) ProxyAddr() (string, error) {
	if d.proxy == nil {
		return "", errors.New("the web proxy is not configured")
	}
	<-d.proxy.ready
	return d.proxy.addr, d.proxy.err
}

func (p *proxy) stop() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.srv.Shutdown(ctx); err != nil {
		_ = p.srv.Close()
	}
}

// login reads the run ID and the token from the proxy login. A wrong token gets the same answer as none.
func (p *proxy) login(w http.ResponseWriter, r *http.Request) (client, runID string, ok bool) {
	user, token, found := "", "", false
	if scheme, value, cut := strings.Cut(r.Header.Get("Proxy-Authorization"), " "); cut && strings.EqualFold(scheme, "basic") {
		if b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value)); err == nil {
			user, token, found = strings.Cut(string(b), ":")
		}
	}
	if found && token != "" {
		name, valid, err := p.d.opts.Tokens.Check(token)
		if err != nil {
			p.log.Error("cannot read the tokens; refusing the proxy request", "error", err)
			p.refuse(w, core.TokensUnreadable)
			return "", "", false
		}
		if valid {
			return name, user, true
		}
	}
	w.Header().Set("Proxy-Authenticate", `Basic realm="jig"`)
	http.Error(w, "A valid token is required: the run ID as user name and the token as password.", http.StatusProxyAuthRequired)
	return "", "", false
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	client, runID, ok := p.login(w, r)
	if !ok {
		return
	}
	runCtx, done, err := p.d.core.Use(client, runID)
	if err != nil {
		var e *core.Error
		errors.As(err, &e)
		p.refuse(w, e)
		return
	}
	if r.Method == http.MethodConnect {
		done() // a tunnel renews the hold while it carries data, not while it is idle
		p.tunnel(w, r, runCtx, client, runID)
		return
	}
	defer done()
	if !r.URL.IsAbs() || r.URL.Scheme != "http" {
		http.Error(w, "This is the jig's web proxy: use it as the browser's HTTP proxy, for http:// addresses.", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(runCtx, cancel)()
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w}
	ctx, _ = p.d.attempt(ctx)
	p.reverse.ServeHTTP(sw, r.WithContext(ctx))
	u := *r.URL
	u.User = nil
	p.d.event("proxy_request", map[string]any{"method": r.Method, "url": u.String(), "status": sw.status, "elapsed_ms": time.Since(start).Milliseconds()})
}

// refuse answers a request the jig will not or, with a jig error, cannot pass on.
func (p *proxy) refuse(w http.ResponseWriter, e *core.Error) {
	w.Header().Set("Jig-Error", e.Code)
	status := http.StatusForbidden
	switch e.Class {
	case core.ClassJig:
		status = http.StatusServiceUnavailable
	case core.ClassInput:
		status = http.StatusBadRequest
	}
	http.Error(w, e.Reason, status)
}

// failed answers a request that could not reach the board.
func (p *proxy) failed(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil && refusal(err) == nil {
		return // the browser went away, or the run ended
	}
	jig, reason := r.Context().Value(attemptKey{}).(*attempt).fault(err)
	if jig != nil {
		p.refuse(w, jig)
		return
	}
	w.Header().Set("Jig-Error", "board_no_answer")
	http.Error(w, "The device did not answer: "+reason, http.StatusBadGateway)
}

// tunnel passes a CONNECT through, as browsers do for WebSockets and HTTPS.
func (p *proxy) tunnel(w http.ResponseWriter, r *http.Request, runCtx context.Context, client, runID string) {
	ctx, _ := p.d.attempt(r.Context())
	r = r.WithContext(ctx)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	board, err := p.d.dialChecked(ctx, r.Host, 10*time.Second)
	cancel()
	if err != nil {
		p.failed(w, r, err)
		p.d.event("proxy_tunnel", map[string]any{"to": r.Host, "error": err.Error()})
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = board.Close()
		http.Error(w, "The proxy cannot open a tunnel here.", http.StatusInternalServerError)
		return
	}
	browser, buf, err := hj.Hijack()
	if err != nil {
		_ = board.Close()
		return
	}
	if _, err := browser.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		_ = board.Close()
		_ = browser.Close()
		return
	}
	p.d.event("proxy_tunnel", map[string]any{"to": r.Host, "open": true})
	var once sync.Once
	closeBoth := func() { once.Do(func() { _ = board.Close(); _ = browser.Close() }) }
	defer context.AfterFunc(runCtx, closeBoth)()

	// Traffic renews the hold; when the run is gone, the tunnel closes.
	renew := func() {
		if _, done, err := p.d.core.Use(client, runID); err == nil {
			done()
		} else {
			closeBoth()
		}
	}
	var sent, received atomic.Int64
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		n, _ := io.Copy(board, &renewing{r: buf.Reader, renew: renew})
		sent.Store(n)
		closeBoth()
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(browser, &renewing{r: board, renew: renew})
		received.Store(n)
		closeBoth()
	}()
	wg.Wait()
	p.d.event("proxy_tunnel", map[string]any{"to": r.Host, "open": false, "bytes_sent": sent.Load(), "bytes_received": received.Load()})
}

type renewing struct {
	r     io.Reader
	renew func()
}

func (r *renewing) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.renew()
	}
	return n, err
}

// statusWriter remembers the status of a response, and passes on what a WebSocket upgrade needs.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := s.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("no hijacker")
	}
	if s.status == 0 {
		s.status = http.StatusSwitchingProtocols
	}
	return hj.Hijack()
}

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

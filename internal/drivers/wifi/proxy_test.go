package wifi_test

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/wifi"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// tokens accepts the token of the jig under test, as the agent.
type tokens struct{ token *string }

func (t tokens) Check(token string) (string, bool, error) { return "agent", token == *t.token, nil }

type proxied struct {
	*jigtest.Jig
	proxy string // address of the web proxy
	log   *logBuffer
}

// startProxied runs the service with the web proxy on localhost and an access point on 127.0.0.0/24.
func startProxied(t *testing.T, f *fakes, idle time.Duration) *proxied {
	t.Helper()
	return startProxiedWith(t, f, idle, nil)
}

func startProxiedWith(t *testing.T, f *fakes, idle time.Duration, change func(*wifi.Options)) *proxied {
	t.Helper()
	var token string
	opts := f.options()
	loopbackWiFi(&opts)
	opts.ProxyListen = "127.0.0.1:0"
	opts.Tokens = tokens{&token}
	if change != nil {
		change(&opts)
	}
	log := &logBuffer{}
	opts.Log = slog.New(slog.NewTextHandler(log, nil))
	d := wifi.New(opts)
	j := jigtest.Start(t, core.Options{Log: opts.Log, IdleTimeout: idle}, d)
	token = j.Token
	addr, err := d.ProxyAddr()
	if err != nil {
		t.Fatal(err)
	}
	j = j.Take()
	j.Observe("wifi.ap-start", apInput, nil)
	return &proxied{Jig: j, proxy: addr, log: log}
}

// client is a browser that uses the proxy with a login.
func (p *proxied) client(user, password string) *http.Client {
	u := &url.URL{Scheme: "http", Host: p.proxy, User: url.UserPassword(user, password)}
	return &http.Client{
		Transport:     &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       5 * time.Second,
	}
}

func (p *proxied) get(c *http.Client, target string) (int, string, http.Header) {
	p.T.Helper()
	resp, err := c.Get(target)
	if err != nil {
		p.T.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

// connect opens a tunnel through the proxy with the agent's login, and returns it with the proxy's answer.
func (p *proxied) connect(to string) (net.Conn, *bufio.Reader, int) {
	p.T.Helper()
	conn, err := net.Dial("tcp", p.proxy)
	if err != nil {
		p.T.Fatal(err)
	}
	login := base64.StdEncoding.EncodeToString([]byte(p.Run + ":" + p.Token))
	_, _ = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", to, to, login)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		p.T.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
	}
	return conn, br, resp.StatusCode
}

func TestADestinationOnTheEthernetNetworkIsRefused(t *testing.T) {
	f := newFakes(t)
	p := startProxied(t, f, 0)
	outside := serve(t, "127.0.1.5", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "outside") })
	status, _, h := p.get(p.client(p.Run, p.Token), outside.URL)
	if status != http.StatusForbidden || h.Get("Jig-Error") != "destination_not_allowed" {
		t.Fatalf("got %d %v", status, h)
	}
	if _, _, status := p.connect(strings.TrimPrefix(outside.URL, "http://")); status != http.StatusForbidden {
		t.Fatalf("CONNECT: %d", status)
	}
	if outside.hits.Load() != 0 {
		t.Fatal("the request arrived")
	}
}

func TestHostileDestinationsAreRefused(t *testing.T) {
	f := newFakes(t)
	p := startProxied(t, f, 0)
	pi := serve(t, "127.0.0.1", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "the Pi") })
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(pi.URL, "http://"))
	c := p.client(p.Run, p.Token)
	for _, target := range []string{
		pi.URL,
		"http://localhost:" + port,
		"http://" + p.proxy + "/", // the proxy itself
		"http://127.0.0.255:" + port,
		"http://[::1]:" + port,
	} {
		if status, body, h := p.get(c, target); status != http.StatusForbidden || h.Get("Jig-Error") != "destination_not_allowed" {
			t.Errorf("%s: %d %s", target, status, body)
		}
	}
	for _, to := range []string{"localhost:" + port, "127.0.0.1:" + port, p.proxy} {
		if _, _, status := p.connect(to); status != http.StatusForbidden {
			t.Errorf("CONNECT %s: %d", to, status)
		}
	}
	if pi.hits.Load() != 0 {
		t.Fatalf("%d requests reached the Pi", pi.hits.Load())
	}
}

func TestOnlyTheHoldersLoginIsAccepted(t *testing.T) {
	f := newFakes(t)
	p := startProxied(t, f, 0)
	b := serve(t, "127.0.0.2", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "page") })
	for _, c := range []struct {
		name, user, password string
		status               int
	}{
		{"no login", "", "", http.StatusProxyAuthRequired},
		{"wrong token", p.Run, "wrong", http.StatusProxyAuthRequired},
		{"another run", "20260101T000000-00000000", p.Token, http.StatusForbidden},
		{"the holder", p.Run, p.Token, http.StatusOK},
	} {
		cl := p.client(c.user, c.password)
		if c.user == "" {
			cl = &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: p.proxy})}}
		}
		status, _, h := p.get(cl, b.URL)
		if status != c.status {
			t.Fatalf("%s: %d", c.name, status)
		}
		if status == http.StatusProxyAuthRequired && h.Get("Proxy-Authenticate") != `Basic realm="jig"` {
			t.Fatalf("%s: no challenge: %v", c.name, h)
		}
	}
	p.Observe("hold.release", "", nil)
	if status, _, _ := p.get(p.client(p.Run, p.Token), b.URL); status != http.StatusForbidden {
		t.Fatalf("after the run: %d", status)
	}
}

func TestPagesAndFormsWorkThroughTheProxyWithoutTheLogin(t *testing.T) {
	f := newFakes(t)
	p := startProxied(t, f, 0)
	seen := make(chan http.Header, 10)
	b := serve(t, "127.0.0.2", func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			_, _ = io.WriteString(w, "saved "+r.PostForm.Get("value"))
			return
		}
		_, _ = io.WriteString(w, "<form method=post>")
	})
	c := p.client(p.Run, p.Token)
	if status, body, _ := p.get(c, b.URL+"/"); status != 200 || body != "<form method=post>" {
		t.Fatalf("%d %s", status, body)
	}
	resp, err := c.PostForm(b.URL+"/setting", url.Values{"value": {"green"}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "saved green" {
		t.Fatalf("%s", body)
	}
	for range 2 {
		h := <-seen
		for k, v := range h {
			if strings.HasPrefix(k, "Proxy-") || strings.Contains(strings.Join(v, " "), p.Token) {
				t.Fatalf("the board got the login: %s: %v", k, v)
			}
		}
	}
	events := timeline(p.Jig)
	n := 0
	for _, e := range events {
		if e.Type == "proxy_request" {
			n++
			if e.Data["url"] != b.URL+"/" && e.Data["url"] != b.URL+"/setting" {
				t.Fatalf("%+v", e)
			}
		}
	}
	text, _ := json.Marshal(events)
	if n != 2 || strings.Contains(string(text), p.Token) || strings.Contains(p.log.String(), p.Token) {
		t.Fatalf("%d proxy events, or the token is on the timeline or in the log: %s", n, text)
	}
}

// echo is a board that switches to a WebSocket-like protocol and sends back every line.
func echo(w http.ResponseWriter, r *http.Request) {
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	if r.Header.Get("Upgrade") != "" {
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n")
	} else {
		_, _ = rw.WriteString("HTTP/1.1 200 OK\r\n\r\n")
	}
	_ = rw.Flush()
	for {
		line, err := rw.ReadString('\n')
		if err != nil {
			return
		}
		_, _ = rw.WriteString("echo " + line)
		_ = rw.Flush()
	}
}

func TestTunnelsAndUpgradesCarryDataAndCloseWhenTheRunEnds(t *testing.T) {
	f := newFakes(t)
	p := startProxied(t, f, 0)
	b := serve(t, "127.0.0.2", echo)
	host := strings.TrimPrefix(b.URL, "http://")

	// A tunnel, as Chromium opens for a WebSocket.
	tunnel, tr, status := p.connect(host)
	if status != http.StatusOK {
		t.Fatalf("CONNECT: %d", status)
	}
	_, _ = fmt.Fprintf(tunnel, "GET / HTTP/1.1\r\nHost: %s\r\n\r\n", host)
	if resp, err := http.ReadResponse(tr, nil); err != nil || resp.StatusCode != 200 {
		t.Fatalf("%v %v", resp, err)
	}
	_, _ = io.WriteString(tunnel, "hello\n")
	if line, _ := tr.ReadString('\n'); line != "echo hello\n" {
		t.Fatalf("tunnel: %q", line)
	}

	// An upgrade in a plain proxy request.
	up, err := net.Dial("tcp", p.proxy)
	if err != nil {
		t.Fatal(err)
	}
	login := base64.StdEncoding.EncodeToString([]byte(p.Run + ":" + p.Token))
	_, _ = fmt.Fprintf(up, "GET %s/ws HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: echo\r\nProxy-Authorization: Basic %s\r\n\r\n", b.URL, host, login)
	ur := bufio.NewReader(up)
	if resp, err := http.ReadResponse(ur, nil); err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("%v %v", resp, err)
	}
	_, _ = io.WriteString(up, "again\n")
	if line, _ := ur.ReadString('\n'); line != "echo again\n" {
		t.Fatalf("upgrade: %q", line)
	}

	p.Observe("hold.release", "", nil)
	for name, r := range map[string]*bufio.Reader{"tunnel": tr, "upgrade": ur} {
		done := make(chan error, 1)
		go func() { _, err := r.ReadString('\n'); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("the %s still carries data", name)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("the %s is still open after the run", name)
		}
	}
	var record struct{ Events []event }
	p.Observe("run.timeline", fmt.Sprintf(`{"run":%q}`, p.Run), &record)
	opened, closed := false, false
	for _, e := range record.Events {
		if e.Type == "proxy_tunnel" && e.Data["open"] == true {
			opened = true
		}
		if e.Type == "proxy_tunnel" && e.Data["open"] == false {
			closed = true
		}
	}
	if !opened || !closed {
		t.Fatalf("the tunnel is not on the timeline: %+v", record.Events)
	}
}

func TestProxyTrafficRenewsTheHold(t *testing.T) {
	f := newFakes(t)
	p := startProxied(t, f, 400*time.Millisecond)
	b := serve(t, "127.0.0.2", echo)
	tunnel, tr, status := p.connect(strings.TrimPrefix(b.URL, "http://"))
	if status != http.StatusOK {
		t.Fatalf("CONNECT: %d", status)
	}
	_, _ = fmt.Fprintf(tunnel, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	if _, err := http.ReadResponse(tr, nil); err != nil {
		t.Fatal(err)
	}
	// Traffic for three times the idle time keeps the hold.
	for end := time.Now().Add(1200 * time.Millisecond); time.Now().Before(end); time.Sleep(150 * time.Millisecond) {
		_, _ = io.WriteString(tunnel, "ping\n")
		if _, err := tr.ReadString('\n'); err != nil {
			t.Fatalf("the tunnel closed while in use: %v", err)
		}
	}
	var s struct{ Held bool }
	other := *p.Jig
	other.Run = "" // asks without renewing the hold
	other.Observe("hold.status", "", &s)
	if !s.Held {
		t.Fatalf("the hold expired while the proxy was in use: %+v", s)
	}
	// Idle, it expires, and the tunnel closes.
	_ = tunnel.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := tr.ReadString('\n'); err == nil || strings.Contains(err.Error(), "timeout") {
		t.Fatalf("the tunnel is still open after the hold expired: %v", err)
	}
}

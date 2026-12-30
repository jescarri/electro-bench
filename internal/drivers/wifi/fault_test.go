package wifi_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/drivers/wifi"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// device takes connections on the test WiFi, and lets answer do what it wants with each.
func device(t *testing.T, answer func(*net.TCPConn)) (address string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.7:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				answer(c.(*net.TCPConn))
			}()
		}
	}()
	return l.Addr().String()
}

// request reads a request, so that closing the connection afterwards is an orderly end.
func request(c *net.TCPConn) { _, _ = http.ReadRequest(bufio.NewReader(c)) }

func says(text string) func(*net.TCPConn) {
	return func(c *net.TCPConn) { request(c); _, _ = io.WriteString(c, text) }
}

// failing makes every connection fail as the kernel does.
func failing(errno syscall.Errno) func(*wifi.Options) {
	return func(o *wifi.Options) {
		o.Connect = func(_ context.Context, _ *net.Dialer, _ string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp4", Err: os.NewSyscallError("connect", errno)}
		}
	}
}

func httpInput(url string) string { return fmt.Sprintf(`{"url":%q,"timeout_ms":300}`, url) }

func TestWhatTheDeviceDidIsAnObservation(t *testing.T) {
	for name, c := range map[string]struct {
		scheme string
		answer func(*net.TCPConn)
		change func(*wifi.Options)
		reason string
	}{
		"refused":         {"http", nil, failing(syscall.ECONNREFUSED), "refused"},
		"no route":        {"http", nil, failing(syscall.EHOSTUNREACH), "no route"},
		"no answer":       {"http", nil, failing(syscall.ETIMEDOUT), "timeout"},
		"reset":           {"http", func(c *net.TCPConn) { request(c); _ = c.SetLinger(0) }, nil, "reset"},
		"closed":          {"http", request, nil, "closed"},
		"silent":          {"http", func(*net.TCPConn) { time.Sleep(time.Second) }, nil, "timeout"},
		"no TLS":          {"https", func(c *net.TCPConn) { _, _ = io.WriteString(c, "HTTP/1.1 400 Bad\r\n\r\n") }, nil, "TLS"},
		"closed in TLS":   {"https", func(c *net.TCPConn) { _, _ = c.Read(make([]byte, 2000)) }, nil, "closed"},
		"not HTTP":        {"http", says("hello there\r\n\r\n"), nil, "not a valid HTTP answer"},
		"a broken header": {"http", says("HTTP/1.1 200 OK\r\nno colon\r\n\r\n"), nil, "not a valid HTTP answer"},
	} {
		t.Run(name, func(t *testing.T) {
			j, _ := startJig(t, newFakes(t), func(o *wifi.Options) {
				loopbackWiFi(o)
				if c.change != nil {
					c.change(o)
				}
			})
			j.Observe("wifi.ap-start", apInput, nil)
			address := "127.0.0.7:80"
			if c.answer != nil {
				address = device(t, c.answer)
			}
			var a answer
			j.Observe("wifi.http", httpInput(c.scheme+"://"+address+"/"), &a)
			if a.Answered || !strings.Contains(a.Reason, c.reason) {
				t.Errorf("%+v", a)
			}
		})
	}
}

func TestAFaultOfTheJigIsAJigError(t *testing.T) {
	lookup := func(f func(ctx context.Context) ([]netip.Addr, error)) func(*wifi.Options) {
		return func(o *wifi.Options) {
			o.Lookup = func(ctx context.Context, _ string) ([]netip.Addr, error) { return f(ctx) }
		}
	}
	for name, c := range map[string]struct {
		change func(*wifi.Options)
		host   string
	}{
		"no such interface": {func(o *wifi.Options) { o.Bind = "nosuch0" }, "127.0.0.7"},
		"no network":        {failing(syscall.ENETUNREACH), "127.0.0.7"},
		"network down":      {failing(syscall.ENETDOWN), "127.0.0.7"},
		"no address":        {failing(syscall.EADDRNOTAVAIL), "127.0.0.7"},
		"too many files":    {failing(syscall.EMFILE), "127.0.0.7"},
		"not permitted":     {failing(syscall.EPERM), "127.0.0.7"},
		"something else": {func(o *wifi.Options) {
			o.Connect = func(context.Context, *net.Dialer, string) (net.Conn, error) { return nil, errors.New("odd") }
		}, "127.0.0.7"},
		"a failed lookup": {lookup(func(context.Context) ([]netip.Addr, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "board.local", IsNotFound: true}
		}), "board.local"},
		"a slow lookup":       {lookup(func(ctx context.Context) ([]netip.Addr, error) { <-ctx.Done(); return nil, ctx.Err() }), "board.local"},
		"a lookup that hangs": {lookup(func(context.Context) ([]netip.Addr, error) { time.Sleep(time.Second); return nil, errors.New("late") }), "board.local"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakes(t)
			j, _ := startJig(t, f, func(o *wifi.Options) { loopbackWiFi(o); c.change(o) })
			j.Observe("wifi.ap-start", apInput, nil)
			r := j.Op("wifi.http", httpInput("http://"+c.host+"/"))
			if r.OK || r.Status != http.StatusServiceUnavailable || r.Error.Code == "internal" {
				t.Errorf("%d %s", r.Status, r.Body)
			}
			if strings.Contains(name, "lookup") && !strings.Contains(r.Error.Reason, "look up") {
				t.Errorf("the reason is %s", r.Error.Reason)
			}
		})
	}
}

func TestWiFiGoingOffDuringARequestIsAJigError(t *testing.T) {
	for _, again := range []bool{false, true} {
		for _, part := range []string{"", "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhalf"} {
			j, _ := startJig(t, newFakes(t), loopbackWiFi)
			j.Observe("wifi.ap-start", apInput, nil)
			asked, end := make(chan struct{}), make(chan struct{})
			address := device(t, func(c *net.TCPConn) { says(part)(c); close(asked); <-end })
			got := make(chan jigtest.Reply, 1)
			go func() { got <- j.Op("wifi.http", fmt.Sprintf(`{"url":"http://%s/"}`, address)) }()
			<-asked
			j.Observe("wifi.off", "", nil)
			if again {
				j.Observe("wifi.ap-start", apInput, nil)
			}
			close(end)
			if r := <-got; r.OK || r.Status != http.StatusServiceUnavailable || !strings.Contains(r.Error.Reason, "WiFi") {
				t.Errorf("on again %v, after %q: %d %s", again, part, r.Status, r.Body)
			}
		}
	}
}

func TestARequestThatCannotBeSentIsInvalidInput(t *testing.T) {
	j, _ := startJig(t, newFakes(t), loopbackWiFi)
	j.Observe("wifi.ap-start", apInput, nil)
	address := device(t, says("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"))
	for _, more := range []string{
		`"headers":{"bad name":"x"}`, `"headers":{"":"x"}`, `"headers":{"X-A":"line\nend-value"}`, `"secret_headers":{"X-A":"line\r\nend-value"}`,
		`"headers":{"Host":"a b"}`, `"headers":{"Host":"a/b"}`, `"headers":{"Host":"[::1"}`, `"headers":{"Host":"a:b:c"}`,
		`"headers":{"Host":"a:b:80"}`, `"headers":{"Host":"a]"}`, `"headers":{"Host":":80"}`, `"headers":{"Host":"a:70000"}`, `"secret_headers":{"Host":"::1"}`, `"method":"GE T"`,
	} {
		r := j.Op("wifi.http", fmt.Sprintf(`{"url":"http://%s/",%s}`, address, more))
		if r.Status != http.StatusBadRequest || r.Error.Code != "invalid_input" || strings.Contains(r.Body, "end-value") {
			t.Errorf("%s: %d %s", more, r.Status, r.Body)
		}
	}
	for _, url := range []string{"http://127.0.0.7:65536/", "http://127.0.0.7:99999999999999999999/"} {
		if r := j.Op("wifi.http", httpInput(url)); r.Status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", url, r.Status, r.Body)
		}
	}
}

func TestARedirectThatCannotBeFollowedIsAnAnswer(t *testing.T) {
	j, _ := startJig(t, newFakes(t), loopbackWiFi)
	j.Observe("wifi.ap-start", apInput, nil)
	var hits atomic.Int32
	b := serve(t, "127.0.0.2", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("X-Hit", fmt.Sprint(hits.Load()))
		w.Header().Set("Location", r.URL.Query().Get("to"))
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	for to, reason := range map[string]string{
		"":                        "", // a loop is below; no Location is an ordinary answer
		"/?to=/":                  "",
		"ftp://127.0.0.2/":        "redirect",
		"http://127.0.0.2:70000/": "redirect",
		"http://[::1/":            "redirect",
		"http:///nowhere":         "redirect",
	} {
		var a answer
		j.Observe("wifi.http", httpInput(b.URL+"/?to="+to), &a)
		if !a.Answered || a.Status != http.StatusTemporaryRedirect || len(a.Headers["X-Hit"]) != 1 || !strings.Contains(a.Reason, reason) {
			t.Errorf("to %q: %+v", to, a)
		}
	}
	loop := serve(t, "127.0.0.2", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", http.StatusFound) })
	var a answer
	j.Observe("wifi.http", httpInput(loop.URL), &a)
	if !a.Answered || a.Status != http.StatusFound || !strings.Contains(a.Reason, "10 redirects") || a.URL != loop.URL+"/" {
		t.Errorf("a loop: %+v", a)
	}
	// What goes wrong behind a redirect is told as without one.
	gone := serve(t, "127.0.0.2", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.3:1/", http.StatusFound)
	})
	a = answer{}
	j.Observe("wifi.http", httpInput(gone.URL), &a)
	if a.Answered || !strings.Contains(a.Reason, "refused") {
		t.Errorf("to a closed port: %+v", a)
	}
}

func TestTheProxySeparatesTheSameCases(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*wifi.Options)
		answer func(*net.TCPConn)
		host   string
		status int
		code   string
	}{
		"refused":      {failing(syscall.ECONNREFUSED), nil, "127.0.0.7", http.StatusBadGateway, "board_no_answer"},
		"not HTTP":     {nil, says("hello there\r\n\r\n"), "", http.StatusBadGateway, "board_no_answer"},
		"closed":       {nil, request, "", http.StatusBadGateway, "board_no_answer"},
		"no interface": {func(o *wifi.Options) { o.Bind = "nosuch0" }, nil, "127.0.0.7", http.StatusServiceUnavailable, "wifi_request_failed"},
		"network down": {failing(syscall.ENETDOWN), nil, "127.0.0.7", http.StatusServiceUnavailable, "wifi_request_failed"},
		"failed lookup": {func(o *wifi.Options) {
			o.Lookup = func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no DNS") }
		}, nil, "board.local", http.StatusServiceUnavailable, "wifi_lookup_failed"},
		"port": {nil, nil, "127.0.0.7:70000", http.StatusBadRequest, "invalid_input"},
	} {
		t.Run(name, func(t *testing.T) {
			p := startProxiedWith(t, newFakes(t), 0, c.change)
			host := c.host
			if c.answer != nil {
				host = device(t, c.answer)
			}
			status, body, h := p.get(p.client(p.Run, p.Token), "http://"+host+"/")
			if status != c.status || h.Get("Jig-Error") != c.code {
				t.Errorf("%d %v %s", status, h, body)
			}
			if c.answer != nil {
				return // a tunnel does not look at what is in it
			}
			if !strings.Contains(host, ":") {
				host += ":80"
			}
			if _, _, status := p.connect(host); status != c.status {
				t.Errorf("CONNECT: %d", status)
			}
		})
	}
}

func TestTheProxySaysWhenTheWiFiWentOff(t *testing.T) {
	p := startProxied(t, newFakes(t), 0)
	asked, end := make(chan struct{}), make(chan struct{})
	address := device(t, func(c *net.TCPConn) { request(c); close(asked); <-end })
	go func() {
		<-asked
		p.Op("wifi.off", "")
		p.Op("wifi.ap-start", apInput)
		close(end)
	}()
	if status, body, h := p.get(p.client(p.Run, p.Token), "http://"+address+"/"); status != http.StatusServiceUnavailable || h.Get("Jig-Error") == "" {
		t.Errorf("%d %s", status, body)
	}
}

func TestATunnelWithoutAPortIsInvalid(t *testing.T) {
	p := startProxiedWith(t, newFakes(t), 0, nil)
	if _, _, status := p.connect("127.0.0.7:"); status != http.StatusBadRequest {
		t.Errorf("%d", status)
	}
}

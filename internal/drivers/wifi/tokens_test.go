package wifi_test

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/wifi"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

type brokenTokens struct{}

func (brokenTokens) Check(string) (string, bool, error) {
	return "", false, errors.New("open /var/lib/jig/tokens.json: permission denied")
}

func TestTheProxySaysThatTheTokensCannotBeRead(t *testing.T) {
	opts := newFakes(t).options()
	loopbackWiFi(&opts)
	opts.ProxyListen, opts.Tokens = "127.0.0.1:0", brokenTokens{}
	log := &logBuffer{}
	opts.Log = slog.New(slog.NewTextHandler(log, nil))
	d := wifi.New(opts)
	j := jigtest.Start(t, core.Options{Log: opts.Log}, d)
	addr, err := d.ProxyAddr()
	if err != nil {
		t.Fatal(err)
	}
	p := &proxied{Jig: j, proxy: addr, log: log}
	p.Run = "20260101T000000-00000000"
	status, body, h := p.get(p.client(p.Run, "a-token"), "http://192.168.4.1/")
	if status != http.StatusServiceUnavailable || h.Get("Jig-Error") != "tokens_unreadable" || h.Get("Proxy-Authenticate") != "" {
		t.Errorf("with a token: %d %v", status, h)
	}
	if strings.Contains(body, "tokens.json") {
		t.Errorf("the answer names the file: %s", body)
	}
	if !strings.Contains(log.String(), "tokens.json") {
		t.Error("the service log does not name the file")
	}
	if _, _, status := p.connect("192.168.4.1:443"); status != http.StatusServiceUnavailable {
		t.Errorf("CONNECT: %d", status)
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, _ = io.Copy(io.Discard, resp.Body); resp.StatusCode != http.StatusProxyAuthRequired {
		t.Errorf("without a token: %d", resp.StatusCode)
	}
}

package httpapi_test

import (
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/core"
)

// A client without a valid token learns nothing: every path gives the same answer.
func TestMissingAndWrongTokensGetTheSameRefusalEverywhere(t *testing.T) {
	jig := startJig(t, core.Options{})
	var want string
	for _, path := range []string{"/v1/ops", "/v1/ops/health", "/v1/ops/nope", "/", "/docs", "//v1/../x", "/v1/runs/a/record", "/v1/bundles"} {
		for _, method := range []string{"GET", "POST", "PUT", "OPTIONS"} {
			for _, authz := range []string{"", "Bearer wrong", "Basic d3Jvbmc6d3Jvbmc=", "Bearer "} {
				req, err := http.NewRequest(method, jig.url+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				if authz != "" {
					req.Header.Set("Authorization", authz)
				}
				resp, err := http.DefaultTransport.RoundTrip(req)
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusUnauthorized {
					t.Fatalf("%s %s with %q: status %d, want 401", method, path, authz, resp.StatusCode)
				}
				if want == "" {
					want = string(body)
				}
				if string(body) != want {
					t.Fatalf("%s %s with %q: body %s, want %s", method, path, authz, body, want)
				}
			}
		}
	}
	const exact = `{"ok":false,"error":{"code":"unauthorized","reason":"A valid token is required.","retryable":false}}` + "\n"
	if want != exact {
		t.Fatalf("refusal is %s, want %s", want, exact)
	}

	conn, err := net.Dial("tcp", strings.TrimPrefix(jig.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = conn.Write([]byte("OPTIONS * HTTP/1.1\r\nHost: jig\r\nConnection: close\r\n\r\n"))
	if b, _ := io.ReadAll(conn); !strings.HasPrefix(string(b), "HTTP/1.1 401 ") {
		t.Fatalf("OPTIONS *: %s", b)
	}
}

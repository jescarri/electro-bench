package wifi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jescarri/electro-bench/internal/core"
)

const bodyLimit = 1 << 20

type httpIn struct {
	URL        string            `json:"url" jsonschema:"http:// or https:// address of a device on the test WiFi, such as http://192.168.4.1/"`
	Method     string            `json:"method,omitempty" jsonschema:"default GET"`
	Headers    map[string]string `json:"headers,omitempty" jig:"headers"`
	Secret     map[string]string `json:"secret_headers,omitempty" jig:"secret" jsonschema:"more headers, whose values are treated as secrets"`
	Body       string            `json:"body,omitempty" jsonschema:"text to send"`
	BodyBase64 string            `json:"body_base64,omitempty" jsonschema:"bytes to send, instead of body"`
	TimeoutMS  int               `json:"timeout_ms,omitempty" jsonschema:"up to 60000; default 10000"`
	NoRedirect bool              `json:"no_redirect,omitempty" jsonschema:"return a redirect instead of following it; followed redirects are checked like the first address"`
}

type httpOut struct {
	Answered   bool                `json:"answered" jsonschema:"false when the device did not answer; reason says how it failed"`
	Reason     string              `json:"reason,omitempty"`
	Status     int                 `json:"status,omitempty"`
	Headers    map[string][]string `json:"headers,omitempty" jig:"headers"`
	Body       string              `json:"body,omitempty" jsonschema:"the body, when it is text"`
	BodyBase64 string              `json:"body_base64,omitempty" jsonschema:"the body, when it is not text"`
	Truncated  bool                `json:"truncated,omitempty" jsonschema:"the body was longer than 1 MB"`
	URL        string              `json:"url,omitempty" jsonschema:"the last address, after redirects"`
	ElapsedMS  int64               `json:"elapsed_ms"`
}

func (in *httpIn) check() (*url.URL, []byte, error) {
	if in.Method == "" {
		in.Method = http.MethodGet
	}
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 10000
	}
	if in.TimeoutMS < 1 || in.TimeoutMS > 60000 {
		return nil, nil, core.BadInput("timeout_ms must be 1 to 60000.")
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, nil, core.BadInput("url must be an http:// or https:// address, not %q.", in.URL)
	}
	seen := map[string]bool{}
	for _, headers := range []map[string]string{in.Headers, in.Secret} {
		for name := range headers {
			if key := strings.ToLower(name); seen[key] {
				return nil, nil, core.BadInput("The header %q is given twice; upper and lower case do not matter.", http.CanonicalHeaderKey(name))
			} else {
				seen[key] = true
			}
		}
	}
	body := []byte(in.Body)
	if in.BodyBase64 != "" {
		if in.Body != "" {
			return nil, nil, core.BadInput("Give body or body_base64, not both.")
		}
		if body, err = base64.StdEncoding.DecodeString(in.BodyBase64); err != nil {
			return nil, nil, core.BadInput("body_base64: %v", err)
		}
	}
	return u, body, nil
}

func (d *Driver) request(ctx context.Context, _ *core.Call, in httpIn) (httpOut, error) {
	u, body, err := in.check()
	if err != nil {
		return httpOut{}, err
	}
	timeout := time.Duration(in.TimeoutMS) * time.Millisecond
	req, err := http.NewRequestWithContext(ctx, in.Method, u.String(), bytes.NewReader(body))
	if err != nil {
		return httpOut{}, core.BadInput("%v", err)
	}
	for _, headers := range []map[string]string{in.Headers, in.Secret} {
		for k, v := range headers {
			if strings.EqualFold(k, "Host") {
				req.Host = v
			} else {
				req.Header.Set(k, v)
			}
		}
	}
	// Before anything is sent, so that WiFi being off is a jig error and not a device that does not answer.
	if host := u.Hostname(); net.ParseIP(host) != nil {
		if e := d.Destination(mustAddr(host)); e != nil {
			return httpOut{}, e
		}
	} else if e := d.Destination(mustAddr("0.0.0.0")); e != nil && e.Code == "wifi_mode" {
		return httpOut{}, e
	}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         d.dial(timeout),
			TLSClientConfig:     &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // boards have self-made certificates
			TLSHandshakeTimeout: timeout,
			DisableKeepAlives:   true,
		},
	}
	if in.NoRedirect {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		if e := refusal(err); e != nil {
			return httpOut{}, e
		}
		if ctx.Err() != nil {
			return httpOut{}, ctx.Err()
		}
		return httpOut{Answered: false, Reason: describe(err), ElapsedMS: elapsed}, nil
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit+1))
	out := httpOut{Answered: true, Status: resp.StatusCode, Headers: resp.Header, URL: resp.Request.URL.String(), ElapsedMS: time.Since(start).Milliseconds()}
	if err != nil {
		out.Reason = "the body ended early: " + describe(err)
	}
	if len(data) > bodyLimit {
		data, out.Truncated = data[:bodyLimit], true
	}
	if utf8.Valid(data) {
		out.Body = string(data)
	} else {
		out.BodyBase64 = base64.StdEncoding.EncodeToString(data)
	}
	return out, nil
}

// describe says briefly why a device did not answer.
func describe(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return "timeout: no answer in time"
	case strings.Contains(err.Error(), "connection refused"):
		return "connection refused: nothing listens on that port"
	case strings.Contains(err.Error(), "no route to host") || strings.Contains(err.Error(), "host is unreachable"):
		return "no route to host: no device has that address"
	case strings.Contains(err.Error(), "no such host"):
		return "the name does not resolve"
	}
	return fmt.Sprintf("%v", err)
}

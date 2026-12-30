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
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jescarri/electro-bench/internal/core"
)

const bodyLimit = 1 << 20

type httpIn struct {
	URL        string            `json:"url" jsonschema:"http:// or https:// address of a device on the test WiFi, such as http://192.168.4.1/"`
	Method     string            `json:"method,omitempty" jsonschema:"default GET"`
	Headers    map[string]string `json:"headers,omitempty" jig:"headers" jsonschema:"headers to send. A login or a key belongs in secret_headers"`
	Secret     map[string]string `json:"secret_headers,omitempty" jig:"secret" jsonschema:"more headers, whose values are treated as secrets. A redirect to another device does not take them along"`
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

// OnTimeline implements core.TimelineForm: in an encoded body nobody recognises a secret, so it is hidden before.
func (o httpOut) OnTimeline(secrets []string) any {
	if data, err := base64.StdEncoding.DecodeString(o.BodyBase64); err == nil && len(data) > 0 {
		o.BodyBase64 = base64.StdEncoding.EncodeToString(core.Hide(data, secrets))
	}
	return o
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
	if err := checkPort(u.Port()); err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	for _, headers := range []map[string]string{in.Headers, in.Secret} {
		for name, value := range headers {
			if key := strings.ToLower(name); seen[key] {
				return nil, nil, core.BadInput("The header %q is given twice; upper and lower case do not matter.", http.CanonicalHeaderKey(name))
			} else {
				seen[key] = true
			}
			if err := checkHeader(name, value); err != nil {
				return nil, nil, err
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

// hops passes on each request of a chain of redirects, and keeps the last answer until the next request is under way.
type hops struct {
	next http.RoundTripper
	last *http.Response
}

func (h *hops) RoundTrip(req *http.Request) (*http.Response, error) {
	if h.last != nil {
		if u := req.URL; (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || checkPort(u.Port()) != nil {
			return nil, fmt.Errorf("%s is not an address that the jig can ask", u.Redacted())
		}
	}
	h.last = nil
	resp, err := h.next.RoundTrip(req)
	h.last = resp
	return resp, err
}

// cause is an error of the HTTP client without the address that it puts in front.
func cause(err error) string {
	var u *url.Error
	if errors.As(err, &u) {
		err = u.Err
	}
	return err.Error()
}

func (d *Driver) request(ctx context.Context, _ *core.Call, in httpIn) (httpOut, error) {
	u, body, err := in.check()
	if err != nil {
		return httpOut{}, err
	}
	timeout := time.Duration(in.TimeoutMS) * time.Millisecond
	ctx, try := d.attempt(ctx)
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
	hops := &hops{next: &http.Transport{
		Proxy:               nil,
		DialContext:         d.dial(timeout),
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // boards have self-made certificates
		TLSHandshakeTimeout: timeout,
		DisableKeepAlives:   true,
	}}
	client := &http.Client{Timeout: timeout, Transport: hops, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if next.URL.Hostname() != u.Hostname() {
			for name := range in.Secret {
				next.Header.Del(name)
				if strings.EqualFold(name, "Host") {
					next.Host = "" // the one in the address
				}
			}
		}
		return nil
	}}
	if in.NoRedirect {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		if last := hops.last; last != nil { // the device answered, with a redirect that cannot be followed
			return httpOut{Answered: true, Reason: "the redirect was not followed: " + cause(err), Status: last.StatusCode, Headers: last.Header,
				URL: last.Request.URL.String(), ElapsedMS: elapsed}, nil
		}
		if ctx.Err() != nil && refusal(err) == nil {
			return httpOut{}, ctx.Err()
		}
		jig, reason := try.fault(err)
		if jig != nil {
			return httpOut{}, jig
		}
		return httpOut{Answered: false, Reason: reason, ElapsedMS: elapsed}, nil
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit+1))
	out := httpOut{Answered: true, Status: resp.StatusCode, Headers: resp.Header, URL: resp.Request.URL.String(), ElapsedMS: time.Since(start).Milliseconds()}
	if err != nil {
		if ctx.Err() != nil {
			return httpOut{}, ctx.Err()
		}
		jig, reason := try.fault(err)
		if jig != nil {
			return httpOut{}, jig
		}
		out.Reason = "the body ended early: " + reason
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

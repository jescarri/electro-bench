package wifi

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/jescarri/electro-bench/internal/core"
)

// attempt is one request to a device, for wifi.http and the web proxy. It tells afterwards whose fault an error is.
type attempt struct {
	d       *Driver
	ap      *accessPoint // the WiFi before the request
	station *station
	looking atomic.Bool // the Pi looks up the device's name
}

type attemptKey struct{}

// attempt begins a request. dialChecked finds the attempt in the context.
func (d *Driver) attempt(ctx context.Context) (context.Context, *attempt) {
	d.mu.Lock()
	a := &attempt{d: d, ap: d.ap, station: d.station}
	d.mu.Unlock()
	return context.WithValue(ctx, attemptKey{}, a), a
}

// errLookup is a name that the Pi could not look up, and errDial a connection that did not come about.
type (
	errLookup struct{ error }
	errDial   struct{ error }
)

func (e errLookup) Unwrap() error { return e.error }
func (e errDial) Unwrap() error   { return e.error }

// byDevice are the kernel's errors that tell something about the device or the link to it.
var byDevice = []syscall.Errno{syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.EPIPE, syscall.EHOSTUNREACH, syscall.ETIMEDOUT}

// fault says whose fault an error is: a jig error when the jig could not do its part, or else the reason that the device gave
// no answer. Only a listed cause is the device's. Without an error of the kernel, an error after the connection was made
// is a TLS failure or an answer that is not HTTP, so the device's too.
func (a *attempt) fault(err error) (jig *core.Error, device string) {
	if e := refusal(err); e != nil {
		return e, ""
	}
	a.d.mu.Lock()
	changed := a.d.ap != a.ap || a.d.station != a.station
	a.d.mu.Unlock()
	if changed {
		return core.Fail("wifi_changed", "The WiFi went off during the request, so the jig cannot tell what the device did."), ""
	}
	var timeout net.Error
	late := errors.As(err, &timeout) && timeout.Timeout()
	var lookup errLookup
	if errors.As(err, &lookup) || (late && a.looking.Load()) {
		why := "it took too long"
		if !late {
			why = err.Error()
		}
		return core.Fail("wifi_lookup_failed", "The Pi could not look up the device's name: %s. Use its address instead.", why), ""
	}
	var errno syscall.Errno
	var dial errDial
	switch {
	case errors.As(err, &errno):
		if !slices.Contains(byDevice, errno) {
			return core.Fail("wifi_request_failed", "The jig could not send the request: %v", errno), ""
		}
	case late, errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
	case errors.As(err, &dial):
		return core.Fail("wifi_request_failed", "The jig could not connect: %v", dial.error), ""
	}
	return nil, describe(err)
}

// describe says briefly why a device did not answer.
func describe(err error) string {
	var ne net.Error
	text := err.Error()
	switch {
	case errors.As(err, &ne) && ne.Timeout(), errors.Is(err, syscall.ETIMEDOUT):
		return "timeout: no answer in time"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused: nothing listens on that port"
	case errors.Is(err, syscall.EHOSTUNREACH):
		return "no route to host: no device has that address"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "connection reset: the device broke the connection off"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed: the device ended it before its answer was complete"
	case strings.Contains(text, "HTTP response to HTTPS client"):
		return "TLS failure: the device answers in plain HTTP on that port"
	case strings.Contains(text, "tls: "), strings.Contains(text, "x509: "):
		return "TLS failure: " + text
	}
	return "not a valid HTTP answer: " + text
}

// checkPort refuses a port that no connection can have. A name for a port is not known to a URL.
func checkPort(port string) error {
	if port == "" {
		return nil
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return core.BadInput("%s is not a port: use 1 to 65535.", port)
	}
	return nil
}

// What a header may hold: RFC 9110, sections 5.1, 5.5 and 7.2.
var (
	headerName  = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
	headerValue = regexp.MustCompile(`^(?s:[^\x00-\x08\x0a-\x1f\x7f])*$`)
	hostValue   = regexp.MustCompile(`^[A-Za-z0-9!$%&'()*+,;=:._~\[\]-]*$`)
)

// validHost says whether a value is a host with or without a port, or empty.
func validHost(value string) bool {
	if value == "" {
		return true
	}
	if !hostValue.MatchString(value) || (!strings.HasPrefix(value, "[") && (strings.Count(value, ":") > 1 || strings.ContainsAny(value, "[]"))) {
		return false
	}
	u, err := url.Parse("http://" + value + "/")
	return err == nil && u.Hostname() != "" && checkPort(u.Port()) == nil
}

// checkHeader refuses a header that cannot be sent. It does not repeat the value, which may be a secret.
func checkHeader(name, value string) error {
	if !headerName.MatchString(name) {
		return core.BadInput("%q is not a valid header name.", name)
	}
	if !headerValue.MatchString(value) || (strings.EqualFold(name, "Host") && !validHost(value)) {
		return core.BadInput("The value of the header %s cannot be sent.", http.CanonicalHeaderKey(name))
	}
	return nil
}

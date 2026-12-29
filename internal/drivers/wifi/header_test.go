package wifi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/jigtest"
)

// echoing starts an access point and a device on it that repeats what it got.
func echoing(t *testing.T) (j *jigtest.Jig, log *logBuffer, url string) {
	t.Helper()
	j, log = startJig(t, newFakes(t), loopbackWiFi)
	j.Observe("wifi.ap-start", apInput, nil)
	b := serve(t, "127.0.0.9", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "sid=cookie-from-device")
		w.Header().Add("set-cookie", "two=second-from-device")
		w.Header().Set("Authorization", "Bearer from-device")
		w.Header().Set("X-Plain", "plain-from-device")
		_, _ = io.WriteString(w, r.Host+" "+r.Header.Get("X-Key")+" "+r.Header.Get("Authorization")+" "+r.Header.Get("X-Plain"))
	})
	return j, log, b.URL
}

type headerAnswer struct {
	Status  int
	Body    string
	Headers map[string][]string
}

func records(j *jigtest.Jig, log *logBuffer) string {
	b, _ := json.Marshal(timeline(j))
	return string(b) + log.String()
}

func TestSecretHeadersAreSentAndHidden(t *testing.T) {
	j, log, url := echoing(t)
	var a headerAnswer
	j.Observe("wifi.http", `{"url":"`+url+`","headers":{"X-Plain":"plain-value"},"secret_headers":{"X-Key":"key-value-1","Host":"secret-host"}}`, &a)
	if a.Body != "secret-host key-value-1  plain-value" {
		t.Fatalf("the device got %q", a.Body)
	}
	text := records(j, log)
	for _, s := range []string{"key-value-1", "secret-host"} {
		if strings.Contains(text, s) {
			t.Errorf("%s is in the record or the log", s)
		}
	}
	for _, s := range []string{"X-Key", "X-Plain", "plain-value"} {
		if !strings.Contains(text, s) {
			t.Errorf("%s is missing in the record", s)
		}
	}
}

func TestAHeaderGivenTwiceIsInvalidInput(t *testing.T) {
	j, _, url := echoing(t)
	for _, headers := range []string{
		`"headers":{"X-Key":"one-value"},"secret_headers":{"x-key":"two-value"}`,
		`"headers":{"X-Key":"one-value","x-key":"two-value"}`,
		`"secret_headers":{"X-Key":"one-value","X-KEY":"two-value"}`,
		`"headers":{"host":"one-value"},"secret_headers":{"Host":"two-value"}`,
	} {
		r := j.Op("wifi.http", `{"url":"`+url+`",`+headers+`}`)
		if r.Status != http.StatusBadRequest || r.Error.Code != "invalid_input" || strings.Contains(r.Body, "-value") ||
			!strings.Contains(r.Error.Reason, "twice") {
			t.Errorf("%s: %d %s", headers, r.Status, r.Body)
		}
	}
}

func TestLoginHeadersAreAlwaysHidden(t *testing.T) {
	for _, name := range []string{"Authorization", "authorization", "Proxy-Authorization", "Cookie", "SET-COOKIE"} {
		for _, field := range []string{"headers", "secret_headers"} {
			t.Run(field+" "+name, func(t *testing.T) {
				j, log, url := echoing(t)
				var a headerAnswer
				j.Observe("wifi.http", `{"url":"`+url+`","`+field+`":{"`+name+`":"Bearer credential-1"}}`, &a)
				if got := a.Headers; strings.Join(got["Set-Cookie"], "|") != "sid=cookie-from-device|two=second-from-device" ||
					got["Authorization"][0] != "Bearer from-device" {
					t.Errorf("the caller got %v", got)
				}
				// Another operation repeats the credential, without its scheme.
				j.Op("wifi.http", `{"url":"`+url+`","headers":{"X-Plain":"credential-1"}}`)
				text := records(j, log)
				for _, s := range []string{"Bearer credential-1", "cookie-from-device", "second-from-device", "Bearer from-device"} {
					if strings.Contains(text, s) {
						t.Errorf("%s is in the record or the log", s)
					}
				}
				if alone := strings.Contains(text, "credential-1"); alone && strings.HasSuffix(strings.ToLower(name), "authorization") {
					t.Error("the credential without its scheme is in the record or the log")
				}
				if !strings.Contains(text, "plain-from-device") || !strings.Contains(text, "Set-Cookie") {
					t.Error("the record lacks the other headers, or the names")
				}
			})
		}
	}
}

func TestAShortSecretHeaderIsNamedInAWarning(t *testing.T) {
	j, _, url := echoing(t)
	r := j.Op("wifi.http", `{"url":"`+url+`","headers":{"Authorization":"Bearer ab"},"secret_headers":{"X-Key":"abc","X-Long":"abcdef","X-None":""}}`)
	var a struct{ Warnings []string }
	if err := json.Unmarshal([]byte(r.Body), &a); err != nil || !r.OK {
		t.Fatal(r.Body)
	}
	if all := strings.Join(a.Warnings, "\n"); len(a.Warnings) != 2 || !strings.Contains(all, "secret_headers.X-Key") || !strings.Contains(all, "headers.Authorization") {
		t.Fatalf("%q", a.Warnings)
	}
}

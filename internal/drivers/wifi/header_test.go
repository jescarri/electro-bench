package wifi_test

import (
	"encoding/base64"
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

func TestASecretInABinaryAnswerIsHidden(t *testing.T) {
	j, log := startJig(t, newFakes(t), loopbackWiFi)
	j.Observe("wifi.ap-start", apInput, nil)
	b := serve(t, "127.0.0.9", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "\xff\xfe"+r.Header.Get("X-Key")+" and more")
	})
	var a struct {
		Body []byte `json:"body_base64"`
	}
	j.Observe("wifi.http", `{"url":"`+b.URL+`","secret_headers":{"X-Key":"key-value-1"}}`, &a)
	if string(a.Body) != "\xff\xfekey-value-1 and more" {
		t.Errorf("the caller got %q", a.Body)
	}
	found := false
	for _, e := range timeline(j) {
		observed, _ := e.Data["observed"].(map[string]any)
		text, ok := observed["body_base64"].(string)
		if !ok {
			continue
		}
		found = true
		if raw, err := base64.StdEncoding.DecodeString(text); err != nil || strings.Contains(string(raw), "key-value-1") || !strings.Contains(string(raw), "and more") {
			t.Errorf("the timeline has %q, %v", raw, err)
		}
	}
	if !found {
		t.Errorf("no body on the timeline: %s", records(j, log))
	}
}

func TestARedirectToAnotherDeviceDoesNotCarrySecrets(t *testing.T) {
	j, _ := startJig(t, newFakes(t), loopbackWiFi)
	j.Observe("wifi.ap-start", apInput, nil)
	tell := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Header.Get("X-Key")+"|"+r.Header.Get("X-Plain"))
	}
	other := serve(t, "127.0.0.10", tell)
	named := serve(t, "127.0.0.10", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, r.Host) })
	first := serve(t, "127.0.0.9", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/other":
			http.Redirect(w, r, other.URL, http.StatusFound)
		case "/named": // without a scheme, Go keeps the Host of the first request
			w.Header().Set("Location", strings.TrimPrefix(named.URL, "http:"))
			w.WriteHeader(http.StatusFound)
		case "/same":
			http.Redirect(w, r, "/", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			tell(w, r)
		}
	})
	for path, want := range map[string]string{"/other": "|plain", "/same": "key-value-1|plain"} {
		var a headerAnswer
		j.Observe("wifi.http", `{"url":"`+first.URL+path+`","headers":{"X-Plain":"plain"},"secret_headers":{"x-key":"key-value-1"}}`, &a)
		if a.Body != want {
			t.Errorf("%s: the device got %q, want %q", path, a.Body, want)
		}
	}
	var a headerAnswer
	j.Observe("wifi.http", `{"url":"`+first.URL+`/named","secret_headers":{"host":"private-name"}}`, &a)
	if want := strings.TrimPrefix(named.URL, "http://"); a.Body != want {
		t.Errorf("the other device got the Host %q, want %q", a.Body, want)
	}
	if r := j.Op("wifi.http", `{"url":"`+first.URL+`/loop"}`); !strings.Contains(r.Body, "redirect") {
		t.Errorf("a loop: %s", r.Body)
	}
}

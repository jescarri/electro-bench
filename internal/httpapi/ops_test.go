package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/core"
)

type lampIn struct {
	Level    int    `json:"level" jsonschema:"brightness from 0 to 10"`
	Password string `json:"password,omitempty" jig:"secret"`
	Color    string `json:"color,omitempty" enum:"red,green"`
}

type lampOut struct {
	Level int `json:"level"`
}

// lamp is a fake driver.
type lamp struct {
	err  error
	safe func(context.Context) error
}

func (lamp) Name() string { return "lamp" }

func (l lamp) Safe(ctx context.Context) error {
	if l.safe == nil {
		return nil
	}
	return l.safe(ctx)
}

func (lamp) Health(context.Context) core.Health {
	return core.Health{Reason: "the bulb is missing"}
}

func (l lamp) Operations() []core.Operation {
	return []core.Operation{
		core.Op("lamp.set", "Set the lamp.", func(_ context.Context, _ *core.Call, in lampIn) (lampOut, error) {
			if in.Level == 99 {
				panic("boom")
			}
			return lampOut{in.Level}, l.err
		}, core.Hold),
	}
}

func TestAnOperationDefinedOnceIsListedAndCallable(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{})
	list := jig.do("GET", "/v1/ops", "")
	var got struct {
		Operations []struct {
			Name, Description string
			Input             struct {
				Required   []string
				Properties map[string]struct {
					Type, Description string
					WriteOnly         bool
				}
			}
		}
	}
	if err := json.Unmarshal(list.Raw, &got); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, op := range got.Operations {
		if op.Name != "lamp.set" {
			continue
		}
		found = true
		if op.Description != "Set the lamp." || op.Input.Properties["level"].Description != "brightness from 0 to 10" ||
			!op.Input.Properties["password"].WriteOnly || strings.Join(op.Input.Required, ",") != "level" {
			t.Fatalf("listed as %+v", op)
		}
	}
	if !found {
		t.Fatalf("lamp.set is not in %s", list.body)
	}
	r := jig.take().op("lamp.set", `{"level":4}`)
	if r.status != http.StatusOK || !r.OK || r.observed(t)["level"] != 4.0 || r.At == "" {
		t.Fatalf("got %d %s", r.status, r.body)
	}
}

func TestEveryFailureIsAJigErrorWithCodeReasonAndRetryable(t *testing.T) {
	cases := []struct {
		name, method, path, body string
		err                      error
		status                   int
		code                     string
		retryable                bool
	}{
		{name: "missing field", body: `{}`, status: 400, code: "invalid_input"},
		{name: "wrong type", body: `{"level":"high"}`, status: 400, code: "invalid_input"},
		{name: "unknown field", body: `{"level":1,"lvl":2}`, status: 400, code: "invalid_input"},
		{name: "not in the enum", body: `{"level":1,"color":"blue"}`, status: 400, code: "invalid_input"},
		{name: "not JSON", body: `level=1`, status: 400, code: "invalid_input"},
		{name: "null", body: `null`, status: 400, code: "invalid_input"},
		{name: "unknown operation", path: "/v1/ops/lamp.eat", body: `{}`, status: 404, code: "unknown_operation"},
		{name: "unknown path", path: "/v2", body: `{}`, status: 404, code: "unknown_path"},
		{name: "wrong method", method: "DELETE", status: 404, code: "unknown_path"},
		{name: "body too large", body: `{"level":` + strings.Repeat(" ", 2<<20) + `1}`, status: 413, code: "too_large"},
		{name: "jig error", body: `{"level":1}`, err: core.Fail("lamp_unplugged", "no lamp"), status: 503, code: "lamp_unplugged", retryable: true},
		{name: "refusal", body: `{"level":1}`, err: core.Refuse("wrong_mode", false, "dark"), status: 409, code: "wrong_mode"},
		{name: "unexpected error", body: `{"level":1}`, err: errors.New("odd"), status: 500, code: "internal"},
		{name: "panic", body: `{"level":99}`, status: 500, code: "internal"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			jig := startJig(t, core.Options{}, lamp{err: c.err}).take()
			if c.path == "" {
				c.path = "/v1/ops/lamp.set"
			}
			if c.method == "" {
				c.method = "POST"
			}
			r := jig.do(c.method, c.path, c.body)
			if r.status != c.status || r.OK || r.Raw != nil || r.Error.Code != c.code || r.Error.Reason == "" ||
				r.Error.Retryable == nil || *r.Error.Retryable != c.retryable {
				t.Fatalf("got %d %.300s", r.status, r.body)
			}
		})
	}
}

func TestHealthReportsEachPartAndWhyItIsNotUsable(t *testing.T) {
	r := startJig(t, core.Options{}, lamp{}).op("health", "")
	if !r.OK || !strings.Contains(r.body, `{"name":"lamp","usable":false,"reason":"the bulb is missing"}`) {
		t.Fatal(r.body)
	}
}

func TestASecretFieldNeverReachesTheLog(t *testing.T) {
	const secret = "hunter2-hunter2"
	jig := startJig(t, core.Options{}, lamp{err: errors.New("lampd: bad key " + secret)}).take()
	jig.op("lamp.set", `{"level":1,"password":"`+secret+`"}`)
	jig.op("lamp.set", `{"level":"x","password":"`+secret+`"}`) // refused input
	jig.op("lamp.set", `{"level":1,"pasword":"`+secret+`"}`)    // misspelled field
	jig.op("lamp.set", `{"level":1,"password":"`+secret)        // not JSON
	log := jig.log.String()
	if strings.Contains(log, secret) || strings.Contains(log, jig.token) {
		t.Fatalf("secret in the log:\n%s", log)
	}
	if !strings.Contains(log, "lamp.set") {
		t.Fatal("the operation is not logged at all")
	}
}

func TestARevokedTokenStopsWorkingWithoutARestart(t *testing.T) {
	jig := startJig(t, core.Options{})
	if r := jig.op("health", ""); r.status != 200 {
		t.Fatal(r.body)
	}
	if err := jig.tokens.Revoke("agent"); err != nil {
		t.Fatal(err)
	}
	if r := jig.op("health", ""); r.status != 401 {
		t.Fatalf("got %d after revoking", r.status)
	}
}

func TestTwoDriversCannotDefineTheSameOperation(t *testing.T) {
	if _, err := core.New(core.Options{}, lamp{}, lamp{}); err == nil {
		t.Fatal("accepted a duplicate operation")
	}
}

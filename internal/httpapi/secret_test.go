package httpapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/core"
)

// warnings are the warnings in an answer.
func (r reply) warnings(t *testing.T) []string {
	t.Helper()
	var a struct{ Warnings []string }
	if err := json.Unmarshal([]byte(r.body), &a); err != nil {
		t.Fatal(err)
	}
	return a.Warnings
}

func TestAShortSecretWorksWithAWarning(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{}).take()
	for _, c := range []struct {
		secret string
		warned bool
	}{{"", false}, {"a", true}, {"abc", true}, {"é", true}, {"abcd", false}} {
		r := jig.op("lamp.set", fmt.Sprintf(`{"level":1,"password":%q}`, c.secret))
		w := r.warnings(t)
		if !r.OK || (len(w) == 1) != c.warned || len(w) > 1 {
			t.Errorf("a secret of %d bytes: %s", len(c.secret), r.body)
		}
		if len(w) == 1 && (!strings.Contains(w[0], "password") || !strings.Contains(w[0], "not hidden")) {
			t.Errorf("the warning is %q", w[0])
		}
	}
	if s := jig.op("lamp.set", `{"level":1}`); strings.Contains(s.body, "warnings") {
		t.Errorf("without a secret: %s", s.body)
	}
	events := jig.timeline(`{"limit":1000}`)
	for _, e := range events {
		if in, ok := e.Data["input"].(map[string]any); ok && in["password"] != nil && in["password"] != "[secret]" {
			t.Errorf("the field is shown: %+v", e)
		}
	}
}

func TestAFailedOperationWarnsAboutAShortSecretToo(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{err: errors.New("no lamp")}).take()
	r := jig.op("lamp.set", `{"level":1,"password":"abc"}`)
	if w := r.warnings(t); r.OK || len(w) != 1 || !strings.Contains(w[0], "password") {
		t.Fatal(r.body)
	}
	other := *jig
	other.run = ""
	if r := other.op("lamp.set", `{"level":1,"password":"abc"}`); r.OK || len(r.warnings(t)) != 1 {
		t.Fatalf("a refused operation: %s", r.body)
	}
}

func TestSecretsAreHiddenInEverythingTheServiceLogs(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{err: errors.New("bad keys abcdefghijkl, ababab")}).take()
	jig.op("lamp.set", `{"level":1,"password":"abcdefgh"}`)
	jig.op("lamp.set", `{"level":1,"password":"efghijkl"}`)
	jig.op("lamp.set", `{"level":1,"password":"abab"}`)
	jig.op("lamp.set", `{"level":1}`) // knows the secrets of the run too
	log := jig.log.String()
	last := log[strings.LastIndex(log, "operation failed"):]
	if !strings.Contains(last, "bad keys [secret], [secret]") {
		t.Errorf("the log ends with %s", last)
	}
	var reasons []string
	for _, e := range jig.timeline(`{"limit":1000}`) {
		if err, ok := e.Data["error"].(map[string]any); ok {
			reasons = append(reasons, err["reason"].(string))
		}
	}
	if len(reasons) != 4 || reasons[3] != "bad keys [secret], [secret]" {
		t.Errorf("the timeline has %q", reasons)
	}
}

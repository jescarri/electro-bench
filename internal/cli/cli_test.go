package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/auth"
	"github.com/jescarri/electro-bench/internal/cli"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/httpapi"
)

type hornIn struct {
	Volume  int      `json:"volume" jsonschema:"how loud"`
	LongTon bool     `json:"long_tone,omitempty"`
	Notes   []string `json:"notes,omitempty"`
	Outcome string   `json:"outcome,omitempty" jsonschema:"what the fake horn does"`
}

type horn struct{}

func (horn) Name() string                       { return "horn" }
func (horn) Health(context.Context) core.Health { return core.Health{Usable: true} }
func (horn) Operations() []core.Operation {
	return []core.Operation{core.Op("horn.blow-hard", "Blow the horn.",
		func(_ context.Context, _ *core.Call, in hornIn) (hornIn, error) {
			switch in.Outcome {
			case "fail":
				return in, core.Fail("horn_blocked", "a sock is in the horn")
			case "refuse":
				return in, core.Refuse("wrong_mode", false, "the horn is muted")
			}
			return in, nil
		})}
}

// bench is the real service and an environment for the CLI.
type bench struct {
	t   *testing.T
	env map[string]string
}

func start(t *testing.T, drivers ...core.Driver) *bench {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := core.New(core.Options{Log: log}, drivers...)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.Store{Path: filepath.Join(t.TempDir(), "tokens.json")}
	token, err := tokens.Create("agent")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.New(httpapi.Config{Core: c, Tokens: tokens, Log: log}))
	t.Cleanup(srv.Close)
	return &bench{t: t, env: map[string]string{"HOME": t.TempDir(), "JIG_URL": srv.URL, "JIG_TOKEN": token}}
}

func (b *bench) jig(stdin string, args ...string) (exit int, out string) {
	b.t.Helper()
	var stdout bytes.Buffer
	c := &cli.CLI{Stdin: strings.NewReader(stdin), Stdout: &stdout, Getenv: func(k string) string { return b.env[k] }}
	return c.Run(context.Background(), args), stdout.String()
}

func TestAnOperationIsACommandWithFlagsFromItsSchema(t *testing.T) {
	b := start(t, horn{})
	exit, out := b.jig("", "horn", "blow-hard", "--volume", "3", "--long-tone", "--notes", `["a","b"]`)
	var got struct {
		OK       bool
		Observed struct {
			Volume int
			Long   bool `json:"long_tone"`
			Notes  []string
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %s", out)
	}
	if exit != 0 || !got.OK || got.Observed.Volume != 3 || !got.Observed.Long || len(got.Observed.Notes) != 2 {
		t.Fatalf("exit %d, %s", exit, out)
	}
	if exit, out = b.jig(`{"volume":7}`, "horn", "blow-hard", "--input", "-"); exit != 0 || !strings.Contains(out, `"volume":7`) {
		t.Fatalf("--input -: exit %d, %s", exit, out)
	}
	if exit, out = b.jig("", "horn", "blow-hard", "--help"); exit != 0 || !strings.Contains(out, "how loud (required)") {
		t.Fatalf("--help: exit %d, %s", exit, out)
	}
	if exit, out = b.jig("", "help"); exit != 0 || !strings.Contains(out, "jig horn blow-hard") {
		t.Fatalf("help: exit %d, %s", exit, out)
	}
}

func TestExitCodesAndJSONErrors(t *testing.T) {
	notAJig := httptest.NewServer(http.NotFoundHandler())
	defer notAJig.Close()
	cases := []struct {
		name string
		env  map[string]string
		args []string
		exit int
		code string
	}{
		{name: "success", args: []string{"health"}, exit: 0},
		{name: "jig error", args: []string{"horn", "blow-hard", "--volume", "1", "--outcome", "fail"}, exit: 1, code: "horn_blocked"},
		{name: "missing flag", args: []string{"horn", "blow-hard"}, exit: 2, code: "usage"},
		{name: "wrong flag", args: []string{"horn", "blow-hard", "--loud"}, exit: 2, code: "usage"},
		{name: "wrong type", args: []string{"horn", "blow-hard", "--volume", "x"}, exit: 2, code: "usage"},
		{name: "unknown command", args: []string{"horn", "eat"}, exit: 2, code: "usage"},
		{name: "input the jig rejects", args: []string{"horn", "blow-hard", "--input", `{"volume":"x"}`}, exit: 2, code: "invalid_input"},
		{name: "no login", env: map[string]string{"JIG_URL": "", "JIG_TOKEN": ""}, args: []string{"health"}, exit: 2, code: "usage"},
		{name: "nothing listens", env: map[string]string{"JIG_URL": "http://127.0.0.1:1"}, args: []string{"health"}, exit: 3, code: "jig_unreachable"},
		{name: "not a jig", env: map[string]string{"JIG_URL": notAJig.URL}, args: []string{"health"}, exit: 3, code: "jig_unreachable"},
		{name: "wrong token", env: map[string]string{"JIG_TOKEN": "wrong"}, args: []string{"health"}, exit: 4, code: "unauthorized"},
		{name: "refused", args: []string{"horn", "blow-hard", "--volume", "1", "--outcome", "refuse"}, exit: 4, code: "wrong_mode"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := start(t, horn{})
			for k, v := range c.env {
				b.env[k] = v
			}
			exit, out := b.jig("", c.args...)
			var got struct {
				OK    bool
				Error struct{ Code, Reason string }
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("not one JSON value: %q", out)
			}
			if exit != c.exit || got.OK != (c.exit == 0) || got.Error.Code != c.code || (c.code != "" && got.Error.Reason == "") {
				t.Fatalf("exit %d, %s", exit, out)
			}
		})
	}
}

func TestLoginSavesTheTokenOnlyWhenItWorksAndOnlyForThatJig(t *testing.T) {
	b := start(t)
	url, token := b.env["JIG_URL"], b.env["JIG_TOKEN"]
	b.env["JIG_URL"], b.env["JIG_TOKEN"] = "", ""
	if exit, out := b.jig("wrong\n", "login", url); exit != 4 {
		t.Fatalf("exit %d, %s", exit, out)
	}
	if exit, _ := b.jig("", "health"); exit != 2 {
		t.Fatal("a wrong token was saved")
	}
	if exit, out := b.jig(token+"\n", "login", url); exit != 0 || strings.Contains(out, token) {
		t.Fatalf("exit %d, %s", exit, out)
	}
	if exit, out := b.jig("", "health"); exit != 0 {
		t.Fatalf("exit %d, %s", exit, out)
	}
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("the saved token was sent to another address")
	}))
	defer other.Close()
	b.env["JIG_URL"] = other.URL
	if exit, _ := b.jig("", "health"); exit != 2 {
		t.Fatalf("exit %d", exit)
	}
}

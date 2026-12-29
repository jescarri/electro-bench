package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
func (horn) Safe(context.Context) error         { return nil }
func (horn) Operations() []core.Operation {
	return []core.Operation{
		core.StreamOp("horn.listen", "Listen to the horn.", func(ctx context.Context, _ *core.Call, in hornIn, emit func(hornIn) error) error {
			if err := emit(in); err != nil {
				return err
			}
			if in.Outcome == "refuse" {
				return core.Refuse("wrong_mode", false, "the horn is muted")
			}
			<-ctx.Done()
			return ctx.Err()
		}),
		core.Op("horn.blow-hard", "Blow the horn.",
			func(_ context.Context, _ *core.Call, in hornIn) (hornIn, error) {
				switch in.Outcome {
				case "fail":
					return in, core.Fail("horn_blocked", "a sock is in the horn")
				case "refuse":
					return in, core.Refuse("wrong_mode", false, "the horn is muted")
				}
				return in, nil
			}, core.Hold),
		core.JobOp("horn.solo", "Play a solo.", func(_ context.Context, _ *core.Call, in hornIn) (func(context.Context, *core.Job) (hornIn, error), error) {
			return func(_ context.Context, j *core.Job) (hornIn, error) {
				j.Progress("play", 50)
				time.Sleep(50 * time.Millisecond)
				if in.Outcome == "long" {
					time.Sleep(time.Second)
				}
				if in.Outcome == "fail" {
					return in, core.Fail("horn_blocked", "a sock is in the horn")
				}
				return in, nil
			}, nil
		}),
	}
}

// bench is the real service and an environment for the CLI.
type bench struct {
	t   *testing.T
	env map[string]string
}

func start(t *testing.T, drivers ...core.Driver) *bench {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := core.New(core.Options{Log: log, DataDir: t.TempDir()}, drivers...)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	tokens := auth.Store{Path: filepath.Join(t.TempDir(), "tokens.json")}
	token, err := tokens.Create("agent")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.New(httpapi.Config{Core: c, Tokens: tokens, Log: log}))
	t.Cleanup(srv.Close)
	return &bench{t: t, env: map[string]string{"HOME": t.TempDir(), "JIG_URL": srv.URL, "JIG_TOKEN": token}}
}

// take takes the jig, as every client must before it changes something.
func (b *bench) take() *bench {
	b.t.Helper()
	if exit, out := b.jig("", "hold", "take"); exit != 0 {
		b.t.Fatalf("take: exit %d, %s", exit, out)
	}
	return b
}

func (b *bench) jig(stdin string, args ...string) (exit int, out string) {
	b.t.Helper()
	var stdout bytes.Buffer
	c := &cli.CLI{Stdin: strings.NewReader(stdin), Stdout: &stdout, Getenv: func(k string) string { return b.env[k] }}
	return c.Run(context.Background(), args), stdout.String()
}

func TestAnOperationIsACommandWithFlagsFromItsSchema(t *testing.T) {
	b := start(t, horn{}).take()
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
			b := start(t, horn{}).take()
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

func TestTheRunIDIsRememberedAndASecondClientIsRefused(t *testing.T) {
	first := start(t, horn{})
	blow := []string{"horn", "blow-hard", "--volume", "1"}
	if exit, out := first.jig("", blow...); exit != 4 || !strings.Contains(out, "no_hold") {
		t.Fatalf("without the hold: exit %d, %s", exit, out)
	}
	first.take()
	if exit, out := first.jig("", blow...); exit != 0 {
		t.Fatalf("holder: exit %d, %s", exit, out)
	}

	second := &bench{t: t, env: map[string]string{"HOME": t.TempDir(), "JIG_URL": first.env["JIG_URL"], "JIG_TOKEN": first.env["JIG_TOKEN"]}}
	for _, args := range [][]string{blow, {"hold", "take"}, {"hold", "release"}} {
		if exit, out := second.jig("", args...); exit != 4 || !strings.Contains(out, `"holder":"agent"`) {
			t.Fatalf("second client, %v: exit %d, %s", args, exit, out)
		}
	}
	if exit, out := first.jig("", "hold", "take"); exit != 4 || !strings.Contains(out, "held") {
		t.Fatalf("taking twice: exit %d, %s", exit, out)
	}
	if exit, out := first.jig("", blow...); exit != 0 {
		t.Fatalf("the refused take lost the run ID: exit %d, %s", exit, out)
	}
	exit, out := first.jig("", "hold", "release")
	if exit != 0 {
		t.Fatalf("release: exit %d, %s", exit, out)
	}
	var released struct{ Observed struct{ Run string } }
	_ = json.Unmarshal([]byte(out), &released)

	file := filepath.Join(t.TempDir(), "record.tar.gz")
	if exit, out := first.jig("", "run", "record", released.Observed.Run, "-o", file); exit != 0 {
		t.Fatalf("record: exit %d, %s", exit, out)
	}
	if b, err := os.ReadFile(file); err != nil || !bytes.HasPrefix(b, []byte{0x1f, 0x8b}) {
		t.Fatalf("%v, %d bytes", err, len(b))
	}
	if exit, out := first.jig("", "run", "record", "nope", "-o", file); exit != 2 || !strings.Contains(out, "unknown_run") {
		t.Fatalf("unknown run: exit %d, %s", exit, out)
	}
}

func TestWaitForAJobPrintsOnlyItsResult(t *testing.T) {
	b := start(t, horn{}).take()
	exit, out := b.jig("", "horn", "solo", "--volume", "5")
	if exit != 0 || !strings.Contains(out, `"state":"running"`) {
		t.Fatalf("without --wait: exit %d, %s", exit, out)
	}
	var started struct{ Observed struct{ Job string } }
	_ = json.Unmarshal([]byte(out), &started)
	if exit, out = b.jig("", "job", "wait", "--job", started.Observed.Job); exit != 0 || !strings.Contains(out, `"result":{"volume":5}`) {
		t.Fatalf("job wait: exit %d, %s", exit, out)
	}
	exit, out = b.jig("", "horn", "solo", "--volume", "6", "--wait")
	if exit != 0 || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"state":"succeeded"`) || !strings.Contains(out, `"volume":6`) {
		t.Fatalf("--wait: exit %d, %s", exit, out)
	}
	exit, out = b.jig("", "horn", "solo", "--volume", "6", "--outcome", "fail", "--wait")
	if exit != 1 || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"code":"horn_blocked"`) {
		t.Fatalf("a failed job: exit %d, %s", exit, out)
	}
	if exit, out = b.jig("", "horn", "solo", "--volume", "1", "--outcome", "long"); exit != 0 {
		t.Fatalf("exit %d, %s", exit, out)
	}
	if exit, out = b.jig("", "horn", "solo", "--volume", "2"); exit != 4 || !strings.Contains(out, `"code":"job_running"`) {
		t.Fatalf("a second job at the same time: exit %d, %s", exit, out)
	}
}

func TestAStreamThatFailsLateHasTheExitCodeOfItsError(t *testing.T) {
	b := start(t, horn{})
	exit, out := b.jig("", "horn", "listen", "--volume", "1", "--outcome", "refuse")
	if exit != 4 || strings.Count(out, "\n") != 2 || !strings.Contains(out, "wrong_mode") {
		t.Fatalf("exit %d, %s", exit, out)
	}
}

func TestStoppingAStreamIsNoError(t *testing.T) {
	b := start(t, horn{}).take()
	run := func(args ...string) (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		var stdout bytes.Buffer
		c := &cli.CLI{Stdin: strings.NewReader(""), Stdout: &stdout, Getenv: func(k string) string { return b.env[k] }}
		return c.Run(ctx, args), stdout.String()
	}
	if exit, out := run("horn", "listen", "--volume", "1"); exit != 0 || strings.Count(out, "\n") != 1 {
		t.Errorf("exit %d, %s", exit, out)
	}
	if exit, out := run("horn", "solo", "--volume", "1", "--outcome", "long", "--wait"); exit != 130 || !strings.Contains(out, `"code":"interrupted"`) {
		t.Errorf("exit %d, %s", exit, out)
	}
}

func TestASavedLoginIsUsedWithAndWithoutAFinalSlash(t *testing.T) {
	b := start(t, horn{})
	address, token := b.env["JIG_URL"], b.env["JIG_TOKEN"]
	delete(b.env, "JIG_URL")
	delete(b.env, "JIG_TOKEN")
	if exit, out := b.jig(token, "login", address+"/"); exit != 0 {
		t.Fatalf("exit %d, %s", exit, out)
	}
	b.env["JIG_URL"] = address
	if exit, out := b.jig("", "health"); exit != 0 {
		t.Fatalf("exit %d, %s", exit, out)
	}
}

// safe is a driver with fields that hold secrets.
type safe struct{ horn }

type safeIn struct {
	Door    int               `json:"door" jsonschema:"which door"`
	Code    string            `json:"code,omitempty" jig:"secret" jsonschema:"opens it"`
	Labels  map[string]string `json:"labels,omitempty"`
	Tickets map[string]string `json:"secret_tickets,omitempty" jig:"secret" jsonschema:"tickets by name"`
}

func (safe) Name() string { return "safe" }
func (safe) Operations() []core.Operation {
	return []core.Operation{core.Op("safe.open", "Open the safe.", func(context.Context, *core.Call, safeIn) (struct{}, error) { return struct{}{}, nil }, core.Hold)}
}

func TestTheHelpMarksSecretFlagsAndNamesStandardInput(t *testing.T) {
	b := start(t, safe{})
	exit, out := b.jig("", "safe", "open", "--help")
	if exit != 0 {
		t.Fatal(out)
	}
	for l := range strings.Lines(out) {
		secret := strings.Contains(l, "--code ") || strings.Contains(l, "--secret-tickets ")
		if marked := strings.Contains(l, "secret:") && strings.Contains(l, "--input -"); secret != marked && strings.Contains(l, "--") {
			t.Errorf("marked is %v: %s", marked, l)
		}
	}
	if strings.Contains(out, "--input -'") || !strings.Contains(out, "--code string") {
		t.Errorf("the help is garbled:\n%s", out)
	}
	if exit, out := b.take().jig(`{"door":1,"code":"open-sesame"}`, "safe", "open", "--input", "-"); exit != 0 {
		t.Fatal(out)
	}
	if exit, out := b.jig(`{"code":"open-sesame","secret_tickets":{"a":"ticket-one"}}`, "safe", "open", "--input", "-", "--door", "2"); exit != 0 {
		t.Fatal(out)
	}
}

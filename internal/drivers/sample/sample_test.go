package sample_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/auth"
	"github.com/jescarri/electro-bench/internal/cli"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/sample"
	"github.com/jescarri/electro-bench/internal/httpapi"
)

// A new instrument is one package: its operations show up in HTTP and the CLI by themselves.
func TestANewDriverIsUsableThroughHTTPAndTheCLI(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := core.New(core.Options{Log: log, DataDir: t.TempDir()}, &sample.Driver{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tokens := auth.Store{Path: filepath.Join(t.TempDir(), "tokens.json")}
	token, err := tokens.Create("agent")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.New(httpapi.Config{Core: c, Tokens: tokens, Log: log}))
	defer srv.Close()
	env := map[string]string{"HOME": t.TempDir(), "JIG_URL": srv.URL, "JIG_TOKEN": token}

	for _, step := range []struct{ args, want string }{
		{"help", "jig relay set"},
		{"hold take", `{"driver":"relay","safe":true}`},
		{"relay set --on", `"on":true`},
		{"relay get", `"on":true`},
		{"run timeline", `"source":"relay","type":"switched","data":{"on":true}`},
		{"hold release", `{"driver":"relay","safe":true}`},
		{"relay get", `"on":false`}, // the safe state
	} {
		var out bytes.Buffer
		tool := &cli.CLI{Stdin: strings.NewReader(""), Stdout: &out, Getenv: func(k string) string { return env[k] }}
		if exit := tool.Run(context.Background(), strings.Fields(step.args)); exit != 0 || !strings.Contains(out.String(), step.want) {
			t.Fatalf("jig %s: exit %d, want %s in %s", step.args, exit, step.want, out.String())
		}
	}
}

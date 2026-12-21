package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListenOnAnInterfaceNameUsesOnlyThatInterface(t *testing.T) {
	l, err := listen(context.Background(), "lo:0", slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if !strings.HasPrefix(l.Addr().String(), "127.0.0.1:") {
		t.Fatalf("listens on %s", l.Addr())
	}
	for _, bad := range []string{":8080", "8080"} {
		if _, err := listen(context.Background(), bad, slog.Default()); err == nil {
			t.Fatalf("%q would listen everywhere", bad)
		}
	}
}

func TestTokensAreShownOnceAndStoredHashed(t *testing.T) {
	dir := t.TempDir()
	jigd := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(context.Background(), append([]string{"--data", dir}, args...), &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}
	token := strings.TrimSpace(jigd("token", "create", "agent"))
	if len(token) < 40 {
		t.Fatalf("token %q is short", token)
	}
	if list := jigd("token", "list"); !strings.Contains(list, "agent") || strings.Contains(list, token) {
		t.Fatalf("list: %s", list)
	}
	path := filepath.Join(dir, "tokens.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); strings.Contains(string(b), token) || info.Mode().Perm() != 0o600 {
		t.Fatalf("stored with mode %v: %s", info.Mode(), b)
	}
	if err := run(context.Background(), []string{"--data", dir, "token", "create", "agent"}, &bytes.Buffer{}); err == nil {
		t.Fatal("created a second token with the same name")
	}
	jigd("token", "revoke", "agent")
	if list := jigd("token", "list"); list != "" {
		t.Fatalf("after revoking: %s", list)
	}
}

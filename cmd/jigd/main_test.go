package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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

func TestTheServiceMovesToANewAddress(t *testing.T) {
	var mu sync.Mutex
	ips := []net.IP{net.IPv4(127, 0, 0, 1)}
	set := func(list ...net.IP) { mu.Lock(); defer mu.Unlock(); ips = list }
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(free.Addr().String())
	_ = free.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := listenOn(ctx, "eth0", port, slog.Default(), 5*time.Millisecond, func(string) ([]net.IP, error) {
		mu.Lock()
		defer mu.Unlock()
		return ips, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	answers := func(ip string) bool {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, port), time.Second)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	}
	if !answers("127.0.0.1") || answers("127.0.0.2") {
		t.Fatal("it does not start on its first address only")
	}
	set() // the cable is out: nothing changes
	time.Sleep(50 * time.Millisecond)
	if !answers("127.0.0.1") {
		t.Fatal("it stopped listening")
	}
	set(net.IPv4(127, 0, 0, 2))
	for end := time.Now().Add(5 * time.Second); !answers("127.0.0.2") || answers("127.0.0.1"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it did not move")
		}
	}
}

func TestAPortThatIsTakenIsAnErrorAtTheStart(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	_, port, _ := net.SplitHostPort(taken.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := listen(ctx, "lo:"+port, slog.Default()); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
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

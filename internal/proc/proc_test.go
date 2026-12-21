package proc_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/proc"
)

func TestMain(m *testing.M) {
	if file := os.Getenv("PROC_TEST_PARENT"); file != "" { // acts as a service that will be killed
		_ = proc.Run(context.Background(), "/bin/sh", []string{"-c", `echo $$ > "$0"; exec sleep 60`, file}, nil)
		return
	}
	os.Exit(m.Run())
}

func TestArgumentsAreNotReadByAShell(t *testing.T) {
	var got []string
	args := []string{"%s\\n", "$(id)", "; reboot", "a b", "*"}
	if err := proc.Run(context.Background(), "printf", args, func(l string) { got = append(got, l) }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "|") != "$(id)|; reboot|a b|*" {
		t.Fatalf("%q", got)
	}
}

func TestAFailureCarriesTheLastLines(t *testing.T) {
	err := proc.Run(context.Background(), "/bin/sh", []string{"-c", `printf '1%%\r2%%\r'; echo "no chip" >&2; exit 3`}, nil)
	var f *proc.Failed
	if !errors.As(err, &f) || f.Tail != "1% / 2% / no chip" {
		t.Fatalf("%v", err)
	}
	if err := proc.Run(context.Background(), "/no/such/program", nil, nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%v", err)
	}
}

func pid(t *testing.T, file string) int {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		b, _ := os.ReadFile(file)
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			return n
		}
	}
	t.Fatal("the program did not start")
	return 0
}

func gone(t *testing.T, pid int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
		if err != nil || strings.Contains(string(stat), ") Z ") {
			return
		}
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("process %d is still there", pid)
}

func TestCancellingKillsTheProgramAndItsChildren(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- proc.Run(ctx, "/bin/sh", []string{"-c", `sleep 60 & echo $! > "$0"; wait`, file}, nil)
	}()
	child := pid(t, file)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	gone(t, child)
}

func TestTheProgramDiesWithTheService(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pid")
	service := exec.Command(os.Args[0])
	service.Env = append(os.Environ(), "PROC_TEST_PARENT="+file)
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	program := pid(t, file)
	if err := service.Process.Kill(); err != nil { // SIGKILL: no chance to clean up
		t.Fatal(err)
	}
	_ = service.Wait()
	gone(t, program)
}

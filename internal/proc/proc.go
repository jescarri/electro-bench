// Package proc runs outside programs for the drivers. A program gets its arguments as a list, never through
// a shell, and does not outlive the jig.
package proc

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Failed is a program that ended with an error.
type Failed struct {
	Err  error  // why it ended, such as an exit code
	Tail string // the last lines it printed
}

func (f *Failed) Error() string { return f.Err.Error() + ": " + f.Tail }
func (f *Failed) Unwrap() error { return f.Err }

const tailLines = 6

// Run runs a program until it ends and passes on every line it prints. A carriage return ends a line too,
// as in progress bars. Lines come without spaces around them, and empty ones not at all. When ctx ends, the program and everything it started are killed. env adds to the environment.
func Run(ctx context.Context, program string, args []string, line func(string), env ...string) error {
	return run(ctx, program, args, line, strings.TrimSpace, env...)
}

func run(ctx context.Context, program string, args []string, line func(string), clean func(string) string, env ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, program, args...)
	// Its own process group, so that its children can be killed with it. Pdeathsig ends it when the jig is
	// killed; what it started ends with the systemd unit.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = 5 * time.Second
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w

	var tail []string
	read := make(chan struct{})
	go func() {
		defer close(read)
		sc := bufio.NewScanner(r)
		sc.Split(splitLines)
		for sc.Scan() {
			text := clean(sc.Text())
			if text == "" {
				continue
			}
			if tail = append(tail, text); len(tail) > tailLines {
				tail = tail[1:]
			}
			if line != nil {
				line(text)
			}
		}
		_, _ = io.Copy(io.Discard, r) // after a line that is too long
	}()

	done := make(chan error, 1)
	go func() {
		// Pdeathsig fires when the thread that started the program ends, so that thread must wait for it.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		done <- cmd.Run()
	}()
	err := <-done
	_ = w.Close()
	<-read
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) || len(tail) > 0 {
		return &Failed{Err: err, Tail: strings.Join(tail, " / ")}
	}
	return err
}

func splitLines(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

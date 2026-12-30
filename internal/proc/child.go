package proc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Child is an outside program that runs until it is stopped, such as hostapd or mosquitto.
type Child struct {
	Name   string
	cancel context.CancelFunc
	done   chan struct{} // closed when it has ended
	err    error         // why it ended; read after done

	mu    sync.Mutex
	tail  []string
	ready chan struct{} // closed at the first line that ready accepts
	once  sync.Once
}

// Start starts a program like Run, and returns at once. line sees every line it prints, from the goroutine that
// reads them; ready says whether a line means the program is ready. It ends when ctx ends or Stop is called.
func Start(ctx context.Context, name, program string, args []string, line func(string), ready func(string) bool) *Child {
	return start(ctx, name, program, args, line, ready, strings.TrimSpace)
}

// StartExact is Start for a program whose lines matter to the last space.
func StartExact(ctx context.Context, name, program string, args []string, line func(string), ready func(string) bool) *Child {
	return start(ctx, name, program, args, line, ready, func(text string) string { return text })
}

func start(ctx context.Context, name, program string, args []string, line func(string), ready func(string) bool, clean func(string) string) *Child {
	ctx, cancel := context.WithCancel(ctx)
	c := &Child{Name: name, cancel: cancel, done: make(chan struct{}), ready: make(chan struct{})}
	go func() {
		defer close(c.done)
		c.err = run(ctx, program, args, func(text string) {
			c.mu.Lock()
			if c.tail = append(c.tail, text); len(c.tail) > 6 {
				c.tail = c.tail[1:]
			}
			c.mu.Unlock()
			if ready != nil && ready(text) {
				c.once.Do(func() { close(c.ready) })
			}
			if line != nil {
				line(text)
			}
		}, clean)
		if c.err == nil {
			c.err = errors.New("ended")
		}
	}()
	return c
}

// Wait waits until the program is ready. If it ends first, or does not get ready in time, it is stopped and the
// error says why, with what the program printed last.
func (c *Child) Wait(ctx context.Context, limit time.Duration) error {
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case <-c.ready:
		return nil
	case <-c.done:
		return fmt.Errorf("%s ended: %s", c.Name, c.Why())
	case <-t.C:
		c.Stop()
		return fmt.Errorf("%s was not ready after %s: %s", c.Name, limit, c.Why())
	case <-ctx.Done():
		c.Stop()
		return ctx.Err()
	}
}

// Why says how the program ended, or what it printed last.
func (c *Child) Why() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	text := strings.Join(c.tail, " / ")
	select {
	case <-c.done:
		var f *Failed
		if errors.As(c.err, &f) {
			return f.Error()
		}
		if text != "" {
			return c.err.Error() + ": " + text
		}
		return c.err.Error()
	default:
		return text
	}
}

// Stop ends the program and waits for it.
func (c *Child) Stop() {
	if c == nil {
		return
	}
	c.cancel()
	<-c.done
}

// Done is closed when the program has ended.
func (c *Child) Done() <-chan struct{} { return c.done }

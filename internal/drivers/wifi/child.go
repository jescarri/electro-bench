package wifi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jescarri/electro-bench/internal/proc"
)

// child is an outside program that runs as long as a mode: hostapd, dnsmasq or wpa_supplicant.
type child struct {
	name   string
	cancel context.CancelFunc
	done   chan struct{} // closed when it has ended
	err    error         // why it ended; read after done

	mu    sync.Mutex
	tail  []string
	ready chan struct{} // closed at the first line that ready accepts
	once  sync.Once
}

// startChild starts a program. line sees every line it prints, from the goroutine that reads them; ready says
// whether a line means the program is ready.
func startChild(ctx context.Context, name, program string, args []string, line func(string), ready func(string) bool) *child {
	ctx, cancel := context.WithCancel(ctx)
	c := &child{name: name, cancel: cancel, done: make(chan struct{}), ready: make(chan struct{})}
	go func() {
		defer close(c.done)
		c.err = proc.Run(ctx, program, args, func(text string) {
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
		})
		if c.err == nil {
			c.err = errors.New("ended")
		}
	}()
	return c
}

// wait waits until the program is ready. If it ends first, or does not get ready in time, it is stopped and the
// error says why, with what the program printed last.
func (c *child) wait(ctx context.Context, limit time.Duration) error {
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case <-c.ready:
		return nil
	case <-c.done:
		return fmt.Errorf("%s ended: %s", c.name, c.why())
	case <-t.C:
		c.stop()
		return fmt.Errorf("%s was not ready after %s: %s", c.name, limit, c.why())
	case <-ctx.Done():
		c.stop()
		return ctx.Err()
	}
}

// why says how the program ended, or what it printed last.
func (c *child) why() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	text := strings.Join(c.tail, " / ")
	select {
	case <-c.done:
		var f *proc.Failed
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

// stop ends the program and waits for it.
func (c *child) stop() {
	if c == nil {
		return
	}
	c.cancel()
	<-c.done
}

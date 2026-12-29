package ble

import (
	"slices"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// turnLimit is how long a request waits for the ones before it. Only a call that godbus refuses, such as one with wrong arguments,
// never takes its turn; the limit is for those.
const turnLimit = time.Second

// turns handles the requests of a board one by one, in the order in which they arrived: godbus starts each in its own goroutine.
type turns struct {
	mu      sync.Mutex
	queue   []turn
	changed chan struct{} // closed and replaced when the queue gets shorter
}

// turn is one request, known by the D-Bus message that brought it.
type turn struct {
	sender string
	serial uint32
}

func turnOf(m *dbus.Message) turn {
	sender, _ := m.Headers[dbus.FieldSender].Value().(string)
	return turn{sender, m.Serial()}
}

func newTurns() *turns { return &turns{changed: make(chan struct{})} }

// join puts a request that has just arrived at the end of the queue.
func (t *turns) join(m *dbus.Message) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.queue = append(t.queue, turnOf(m))
}

// begin waits until the requests before this one are done. The returned function ends its turn.
func (t *turns) begin(m *dbus.Message) (done func()) {
	me := turnOf(m)
	t.wait(func() int { return slices.Index(t.queue, me) })
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if i := slices.Index(t.queue, me); i >= 0 {
			t.drop(i, i+1)
		}
	}
}

// drain waits until every request that has arrived is done.
func (t *turns) drain() { t.wait(func() int { return len(t.queue) }) }

// wait waits until ahead, called with mu held, says that no request is left to wait for; after the limit, it forgets those.
func (t *turns) wait(ahead func() int) {
	limit := time.NewTimer(turnLimit)
	defer limit.Stop()
	for {
		t.mu.Lock()
		n, more := ahead(), t.changed
		t.mu.Unlock()
		if n <= 0 {
			return
		}
		select {
		case <-more:
		case <-limit.C:
			t.mu.Lock()
			if n = ahead(); n > 0 {
				t.drop(0, n)
			}
			t.mu.Unlock()
			return
		}
	}
}

// drop removes requests from the queue. Called with mu held.
func (t *turns) drop(from, to int) {
	t.queue = slices.Delete(t.queue, from, to)
	close(t.changed)
	t.changed = make(chan struct{})
}

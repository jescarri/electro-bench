package ble

import (
	"slices"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// turnLimit is how long the first request in the queue may take to start. Only a call that godbus refuses, such as one with wrong
// arguments, never starts; the limit is for those.
const turnLimit = time.Second

// turns handles the requests of a board one by one, in the order in which they arrived: godbus starts each in its own goroutine.
type turns struct {
	mu      sync.Mutex
	queue   []turn
	started map[turn]bool // godbus called the handler of these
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

func newTurns() *turns { return &turns{started: map[turn]bool{}, changed: make(chan struct{})} }

// join puts a request that has just arrived at the end of the queue.
func (t *turns) join(m *dbus.Message) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.queue = append(t.queue, turnOf(m))
}

// begin waits until the requests before this one are done. The returned function ends its turn.
func (t *turns) begin(m *dbus.Message) (done func()) {
	me := turnOf(m)
	limit := time.NewTimer(turnLimit)
	defer limit.Stop()
	for {
		t.mu.Lock()
		i, more := slices.Index(t.queue, me), t.changed
		if i < 0 { // not queued, or forgotten
			t.mu.Unlock()
			return func() {}
		}
		t.started[me] = true
		if i == 0 {
			t.mu.Unlock()
			return func() { t.end(me) }
		}
		first := t.queue[0]
		t.mu.Unlock()
		select {
		case <-more:
		case <-limit.C:
			t.giveUp(first)
		}
		limit.Reset(turnLimit) // the next one gets its own time
	}
}

// end ends the turn of a request that began.
func (t *turns) end(me turn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.queue) > 0 && t.queue[0] == me {
		t.shift()
	}
}

// giveUp forgets a request that is still the first and never began.
func (t *turns) giveUp(first turn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started[first] && len(t.queue) > 0 && t.queue[0] == first {
		t.shift()
	}
}

// drain waits until every request that has arrived is done, for turnLimit and a half at most: it holds up everything D-Bus sends.
func (t *turns) drain() {
	limit := time.NewTimer(turnLimit * 3 / 2)
	defer limit.Stop()
	for {
		t.mu.Lock()
		if len(t.queue) == 0 {
			t.mu.Unlock()
			return
		}
		first, more := t.queue[0], t.changed
		t.mu.Unlock()
		select {
		case <-more:
		case <-limit.C:
			t.giveUp(first)
			return
		}
	}
}

// clear forgets the requests that no handler was called for, because godbus refuses them from now on.
func (t *turns) clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.queue = slices.DeleteFunc(t.queue, func(q turn) bool { return !t.started[q] })
	t.wake()
}

// shift removes the first request. Called with mu held.
func (t *turns) shift() {
	delete(t.started, t.queue[0])
	t.queue = t.queue[1:]
	t.wake()
}

// wake tells everyone waiting to look again. Called with mu held.
func (t *turns) wake() {
	close(t.changed)
	t.changed = make(chan struct{})
}

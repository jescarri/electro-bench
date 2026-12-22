package gpio

import (
	"sync"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
)

const (
	keptEdges     = 10_000 // for gpio.wait
	edgesOnRecord = 100    // per second on the timeline, so that a fast signal does not fill the disk
)

// edge is a change on an input line.
type edge struct {
	Line  string    `json:"line"`
	State string    `json:"state" enum:"active,inactive" jsonschema:"what the line changed to"`
	At    core.Time `json:"at" jsonschema:"when the pin changed"`
	Seq   int       `json:"seq"`
}

// edgeLog keeps the edges of all inputs. It has its own lock: closing a line waits for its edge handler, so the
// handler must not need Driver.mu.
type edgeLog struct {
	core *core.Core

	mu      sync.Mutex
	first   int // seq of edges[0]
	edges   []edge
	cursor  map[string]int // by line: where gpio.wait goes on
	start   int            // where it starts for a line without a cursor: the last safe state
	wake    chan struct{}  // closed at the next edge
	second  time.Time      // of the edges counted in shown
	shown   int
	skipped int // edges not on the timeline
}

func (g *edgeLog) init(c *core.Core) {
	g.core, g.cursor, g.wake = c, map[string]int{}, make(chan struct{})
}

func (g *edgeLog) next() int { return g.first + len(g.edges) }

// add records an edge. The kernel's calls for one line come one at a time.
func (g *edgeLog) add(line string, e Edge) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if e.Lost > 0 {
		g.core.Event("gpio", "edges_lost", map[string]any{"line": line, "count": e.Lost, "why": "they came faster than the jig reads"})
	}
	at := core.Time{Time: g.core.Now().Add(-time.Since(e.At))}
	n := edge{Line: line, State: state(e.Active), At: at, Seq: g.next()}
	g.edges = append(g.edges, n)
	if extra := len(g.edges) - keptEdges; extra >= keptEdges/10 {
		g.edges = append([]edge(nil), g.edges[extra:]...)
		g.first += extra
	}
	close(g.wake)
	g.wake = make(chan struct{})
	if time.Since(g.second) >= time.Second {
		g.report()
		g.second, g.shown = time.Now(), 0
	}
	if g.shown >= edgesOnRecord {
		g.skipped++
		return
	}
	g.shown++
	g.core.Event("gpio", "edge", map[string]any{"line": line, "state": n.State, "edge_at": at, "seq": n.Seq})
}

// report says how many edges are missing on the timeline. g.mu is held.
func (g *edgeLog) report() {
	if g.skipped > 0 {
		g.core.Event("gpio", "edges_skipped", map[string]any{"count": g.skipped, "why": "the timeline takes 100 edges a second; gpio.wait sees them all"})
		g.skipped = 0
	}
}

func (g *edgeLog) flush() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.report()
}

// restart makes gpio.wait look only at edges from now on.
func (g *edgeLog) restart() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.report()
	g.start = g.next()
	clear(g.cursor)
}

func (g *edgeLog) position() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.next()
}

// from is where a wait on a line starts.
func (g *edgeLog) from(line string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if at, ok := g.cursor[line]; ok {
		return at
	}
	return g.start
}

// find returns the first edge of a line from seq on; want is a state, or empty for any. Without one it returns where
// to look next, and a channel that closes at the next edge.
func (g *edgeLog) find(line, want string, seq int) (*edge, int, <-chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := max(seq-g.first, 0); i < len(g.edges); i++ {
		if e := g.edges[i]; e.Line == line && (want == "" || e.State == want) {
			g.cursor[line] = e.Seq + 1
			return &e, e.Seq + 1, nil
		}
	}
	return nil, max(seq, g.next()), g.wake
}

func state(active bool) string {
	if active {
		return "active"
	}
	return "inactive"
}

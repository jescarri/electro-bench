// Package gpio is the driver for the lines between the Pi's pins and the board: buttons to press, sensors to
// simulate and outputs to read. Lines are used by the names in the bench config only.
package gpio

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
)

// Options configure the driver. Open can be replaced in tests.
type Options struct {
	Boards []benchconfig.Board
	Open   func(pin int, cfg LineConfig, onEdge func(Edge)) (Line, error)
}

// Driver implements core.Driver.
type Driver struct {
	opts Options
	core *core.Core

	mu    sync.Mutex
	board string // whose lines are open; empty when no board is known and every pin is released
	lines map[string]*line
	held  []Line // the bench config's pins that are not lines of this board: released
	none  bool   // no board is known, and every pin is in held

	stop    chan struct{} // closed to end the watcher
	watched sync.WaitGroup

	log edgeLog
}

// line is an open line. busy, set and hw are guarded by Driver.mu, except that the operation that made it busy uses hw.
type line struct {
	name string
	cfg  benchconfig.Line
	hw   Line
	busy bool
	set  bool // whether an output was last set active
}

func (l *line) output() bool { return l.cfg.Direction == "output" }
func (l *line) idle() bool   { return l.cfg.Idle == "active" }

// New returns the driver for the lines of a bench config.
func New(opts Options) *Driver {
	if opts.Open == nil {
		opts.Open = openPin
	}
	return &Driver{opts: opts, stop: make(chan struct{})}
}

// Name implements core.Driver.
func (*Driver) Name() string { return "gpio" }

// Start implements core.Starter. The safe state that follows opens the lines.
func (d *Driver) Start(_ context.Context, c *core.Core) error {
	d.core = c
	d.log.init(c)
	d.watched.Go(d.watch)
	return nil
}

// watchEvery is how often the driver looks which board is connected.
const watchEvery = 500 * time.Millisecond

// watch releases the pins soon after the board is unplugged or swapped, also when nobody uses a line then: they would
// go on driving the next board, with the wiring of the last one.
func (d *Driver) watch() {
	tick := time.NewTicker(watchEvery)
	defer tick.Stop()
	for {
		select {
		case <-d.stop:
			return
		case <-tick.C:
			d.mu.Lock()
			_ = d.use() // health and the operations report the error
			d.mu.Unlock()
		}
	}
}

// Flush implements core.Flusher.
func (d *Driver) Flush(context.Context) error {
	d.log.flush()
	return nil
}

// Safe sets every line to its idle state. The Pi keeps a pin's level after a crash, so the lines are set and not
// only assumed idle. Without a known board every pin is released: nothing says which wiring is right, and a driven
// pin would feed current into a board without power.
func (d *Driver) Safe(context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	id, why := d.connected()
	if why != nil {
		d.log.restart()
		return d.release()
	}
	if err := d.open(id); err != nil {
		return err
	}
	var errs []error
	for _, l := range d.lines {
		if l.output() {
			if err := l.hw.Set(l.idle()); err != nil {
				errs = append(errs, fmt.Errorf("line %s: %w", l.name, err))
				continue
			}
			l.set = l.idle()
		}
	}
	d.log.restart()
	if err := errors.Join(errs...); err != nil {
		_ = d.closeLines() // so that the next use opens them again
		return err
	}
	return nil
}

// Stop closes the pins. They keep their idle level.
func (d *Driver) Stop() error {
	close(d.stop)
	d.watched.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closeLines()
}

// connected returns the board whose lines count: the connected one.
func (d *Driver) connected() (string, error) {
	b, ok := core.Capability[core.ConnectedBoard](d.core)
	if !ok {
		return "", core.Fail("board_not_connected", "The jig does not know which board is connected.")
	}
	id, _, err := b.ConnectedBoard()
	var e *core.Error
	if errors.As(err, &e) && e.Code == "board_busy" && d.board != "" {
		return d.board, nil // it is being flashed, so it is still the same board
	}
	return id, err
}

// use makes the connected board's lines the open ones; they start idle. When the board is gone, it releases the pins. An
// error that does not say so, such as a port that cannot be read, leaves them alone. d.mu is held.
func (d *Driver) use() error {
	id, err := d.connected()
	if err != nil {
		var e *core.Error
		if errors.As(err, &e) && (e.Code == "board_not_connected" || e.Code == "several_boards") {
			_ = d.release() // tried again at the next look
		}
		return err
	}
	return d.open(id)
}

func (d *Driver) open(id string) error {
	if id == d.board && d.lines != nil {
		return nil
	}
	if err := d.closeLines(); err != nil {
		return failed("the pins", err)
	}
	i := slices.IndexFunc(d.opts.Boards, func(b benchconfig.Board) bool { return b.ID == id })
	if i < 0 {
		return core.Broken("internal", "The bench config has no board %s.", id)
	}
	// Closing a line leaves its pin driven, so the pins that this board does not use are made inputs.
	mine := map[int]bool{}
	for _, cfg := range d.opts.Boards[i].GPIO {
		mine[*cfg.Pin] = true
	}
	if err := d.hold(mine); err != nil {
		return failed("the pins", err)
	}
	lines := map[string]*line{}
	for _, name := range slices.Sorted(maps.Keys(d.opts.Boards[i].GPIO)) {
		cfg := d.opts.Boards[i].GPIO[name]
		l := &line{name: name, cfg: cfg}
		l.set = l.idle()
		hw, err := d.opts.Open(*cfg.Pin, LineConfig{Output: l.output(), OpenDrain: cfg.Drive == "open-drain", Pull: cfg.Pull,
			ActiveLow: cfg.Active == "low", Initial: l.idle()}, func(e Edge) { d.log.add(name, e) })
		if err != nil {
			for _, opened := range lines {
				_ = opened.hw.Close()
			}
			return failed("line "+name, err)
		}
		l.hw = hw
		lines[name] = l
	}
	d.board, d.lines = id, lines
	return nil
}

// release makes an input of every pin in the bench config. d.mu is held.
func (d *Driver) release() error {
	if d.none {
		return nil
	}
	if err := d.closeLines(); err != nil {
		return err
	}
	if err := d.hold(map[int]bool{}); err != nil {
		return err
	}
	d.none = true
	return nil
}

// hold makes an input of every pin in the bench config that is not in seen. d.mu is held.
func (d *Driver) hold(seen map[int]bool) error {
	var errs []error
	for _, b := range d.opts.Boards {
		for name, cfg := range b.GPIO {
			if seen[*cfg.Pin] {
				continue
			}
			seen[*cfg.Pin] = true
			hw, err := d.opts.Open(*cfg.Pin, LineConfig{Pull: "none"}, func(Edge) {})
			if err != nil {
				errs = append(errs, fmt.Errorf("line %s of board %s: %w", name, b.ID, err))
				continue
			}
			d.held = append(d.held, hw)
		}
	}
	return errors.Join(errs...)
}

func (d *Driver) closeLines() error {
	var errs []error
	for _, l := range d.lines {
		errs = append(errs, l.hw.Close())
	}
	for _, hw := range d.held {
		errs = append(errs, hw.Close())
	}
	d.board, d.lines, d.held, d.none = "", nil, nil, false
	return errors.Join(errs...)
}

func failed(what string, err error) *core.Error {
	return core.Fail("gpio_failed", "The Pi's GPIO failed on %s: %v", what, err)
}

// Health implements core.Driver.
func (d *Driver) Health(context.Context) core.Health {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.use(); err != nil {
		var e *core.Error
		if errors.As(err, &e) {
			return core.Health{Reason: e.Reason}
		}
		return core.Health{Reason: err.Error()}
	}
	detail := map[string]any{"board": d.board, "lines": d.names()}
	if len(d.lines) == 0 {
		return core.Health{Reason: "The bench config has no gpio lines for board " + d.board + ".", Detail: detail}
	}
	return core.Health{Usable: true, Detail: detail}
}

func (d *Driver) names() []string {
	names := slices.AppendSeq([]string{}, maps.Keys(d.lines))
	slices.Sort(names)
	return names
}

// find returns a line of the connected board. d.mu is held.
func (d *Driver) find(name string) (*line, error) {
	if err := d.use(); err != nil {
		return nil, err
	}
	l := d.lines[name]
	if l == nil {
		have := "it has none"
		if names := d.names(); len(names) > 0 {
			have = "it has " + strings.Join(names, ", ")
		}
		return nil, core.NotFound("unknown_line", "The bench config has no gpio line %q for board %s; %s.", name, d.board, have)
	}
	return l, nil
}

// take reserves output lines for one operation until the returned function is called.
func (d *Driver) take(names ...string) (map[string]*line, func(), error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	taken := map[string]*line{}
	for _, name := range names {
		l, err := d.find(name)
		if err != nil {
			return nil, nil, err
		}
		if !l.output() {
			return nil, nil, core.Refuse("line_is_input", false, "Line %s is an input in the bench config: the board drives it, so the jig only reads it.", name)
		}
		if l.busy {
			return nil, nil, core.Refuse("line_busy", true, "Line %s is in use by a press or a sequence that still runs.", name)
		}
		taken[name] = l
	}
	for _, l := range taken {
		l.busy = true
	}
	return taken, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, l := range taken {
			l.busy = false
		}
	}, nil
}

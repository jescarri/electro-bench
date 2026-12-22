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

	// follows is held from asking which board is connected until its lines are open, so that an old answer cannot undo a
	// newer one. The answer can take a while, when the port is just opening, so mu is not held meanwhile: a press needs it.
	follows sync.Mutex

	mu         sync.Mutex
	board      string // whose lines are open; empty when no board is known and every pin is released
	lines      map[string]*line
	held       map[int]Line // the bench config's pins that are not lines of this board: released
	unreleased error        // why some of those are not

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
			_ = d.enter() // health and the operations report the error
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
	d.follows.Lock()
	defer d.follows.Unlock()
	id, _ := d.connected()
	d.mu.Lock()
	defer d.mu.Unlock()
	defer d.log.restart()
	if err := d.follow(id); err != nil {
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

// connected returns the board whose lines count, and why it cannot be used now. The ID is empty when no board is known.
func (d *Driver) connected() (string, error) {
	b, ok := core.Capability[core.ConnectedBoard](d.core)
	if !ok {
		return "", core.Fail("board_not_connected", "The jig does not know which board is connected.")
	}
	id, _, err := b.ConnectedBoard()
	var e *core.Error
	if id != "" && errors.As(err, &e) && e.Code == "board_busy" {
		return id, nil // its lines can be used during a flash
	}
	return id, err
}

// enter locks d.mu, also when it returns an error, with the lines of the connected board open.
func (d *Driver) enter() error {
	d.follows.Lock()
	defer d.follows.Unlock()
	id, why := d.connected()
	d.mu.Lock()
	if err := d.follow(id); why == nil {
		return err
	}
	return why // what could not be released is tried again at the next look
}

// follow makes the lines of a board the open ones; they start idle. Without a board it releases every pin. d.mu is held.
func (d *Driver) follow(id string) error {
	if id == "" {
		if d.lines != nil {
			if err := d.closeLines(); err != nil {
				return err
			}
		}
		return d.hold(nil)
	}
	i := slices.IndexFunc(d.opts.Boards, func(b benchconfig.Board) bool { return b.ID == id })
	if i < 0 {
		return core.Broken("internal", "The bench config has no board %s.", id)
	}
	mine := d.opts.Boards[i].GPIO
	var err error
	if id != d.board || d.lines == nil {
		if err = d.closeLines(); err != nil {
			return failed("the pins", err)
		}
		d.log.discard()
		err = d.open(id, mine)
	}
	// Closing a line leaves its pin driven, so the pins that this board does not use are made inputs. A pin of another
	// board that cannot be had must not cost this board its lines.
	d.unreleased = d.hold(mine)
	return err
}

func (d *Driver) open(id string, mine map[string]benchconfig.Line) error {
	lines := map[string]*line{}
	for _, name := range slices.Sorted(maps.Keys(mine)) {
		cfg := mine[name]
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

// hold makes an input of every pin in the bench config that is not one of mine. d.mu is held.
func (d *Driver) hold(mine map[string]benchconfig.Line) error {
	keep := map[int]bool{}
	for _, cfg := range mine {
		keep[*cfg.Pin] = true
	}
	var errs []error
	for _, b := range d.opts.Boards {
		for name, cfg := range b.GPIO {
			if keep[*cfg.Pin] || d.held[*cfg.Pin] != nil {
				continue
			}
			hw, err := d.opts.Open(*cfg.Pin, LineConfig{Pull: "none"}, func(Edge) {})
			if err != nil {
				errs = append(errs, fmt.Errorf("line %s of board %s: %w", name, b.ID, err))
				continue
			}
			if d.held == nil {
				d.held = map[int]Line{}
			}
			d.held[*cfg.Pin] = hw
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
	d.board, d.lines, d.held = "", nil, nil
	return errors.Join(errs...)
}

func failed(what string, err error) *core.Error {
	return core.Fail("gpio_failed", "The Pi's GPIO failed on %s: %v", what, err)
}

// Health implements core.Driver.
func (d *Driver) Health(context.Context) core.Health {
	err := d.enter()
	defer d.mu.Unlock()
	if err != nil {
		var e *core.Error
		if errors.As(err, &e) {
			return core.Health{Reason: e.Reason}
		}
		return core.Health{Reason: err.Error()}
	}
	detail := map[string]any{"board": d.board, "lines": d.names()}
	if d.unreleased != nil {
		detail["not_released"] = d.unreleased.Error()
	}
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

// find returns a line of the connected board. d.mu is held, from enter.
func (d *Driver) find(name string) (*line, error) {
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
	err := d.enter()
	defer d.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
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

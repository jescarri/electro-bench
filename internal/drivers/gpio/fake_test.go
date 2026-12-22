package gpio_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/gpio"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

const bench = `
boards:
  - id: mini
    chip: esp32
    usb: {vendor: "10c4", product: "ea60", serial: "1"}
    gpio:
      button: {pin: 17, direction: output, drive: open-drain, active: low, idle: inactive}
      sensor: {pin: 27, direction: output, drive: push-pull, active: high, idle: inactive}
      status: {pin: 22, direction: input, active: high}
  - id: bare
    chip: esp32
    usb: {vendor: "10c4", product: "ea60", serial: "2"}
    gpio:
      relay: {pin: 17, direction: output, drive: push-pull, active: low, idle: active}
  - id: unwired
    chip: esp32
    usb: {vendor: "10c4", product: "ea60", serial: "3"}
`

// pins is a fake of the Pi's pins. Like the kernel, it keeps an output's level after the program that set it is gone.
type pins struct {
	mu     sync.Mutex
	state  map[int]string // what the Pi does to the pin: "low", "high" or "released"
	board  map[int]string // what the board or a pull makes of a pin the Pi does not drive
	trace  []change
	inputs map[int]func(gpio.Edge)
	low    map[int]bool // the open line is active low
	broken bool
}

type change struct {
	pin   int
	state string
	at    time.Time
}

func newPins() *pins {
	return &pins{state: map[int]string{}, board: map[int]string{}, inputs: map[int]func(gpio.Edge){}, low: map[int]bool{}}
}

func (p *pins) drive(pin int, to string) {
	p.state[pin] = to
	p.trace = append(p.trace, change{pin, to, time.Now()})
}

func (p *pins) at(pin int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state[pin]
}

func (p *pins) changes(pin int) (list []change) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.trace {
		if c.pin == pin {
			list = append(list, c)
		}
	}
	return list
}

type fakeLine struct {
	pins *pins
	pin  int
	cfg  gpio.LineConfig
	shut bool
}

func (p *pins) open(pin int, cfg gpio.LineConfig, onEdge func(gpio.Edge)) (gpio.Line, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.broken {
		return nil, errors.New("no such chip")
	}
	l := &fakeLine{pins: p, pin: pin, cfg: cfg}
	p.low[pin] = cfg.ActiveLow
	if cfg.Output {
		l.set(cfg.Initial)
	} else {
		p.drive(pin, "released")
		p.inputs[pin] = onEdge
	}
	return l, nil
}

func (l *fakeLine) set(active bool) {
	switch high := active != l.cfg.ActiveLow; {
	case !high:
		l.pins.drive(l.pin, "low")
	case l.cfg.OpenDrain:
		l.pins.drive(l.pin, "released")
	default:
		l.pins.drive(l.pin, "high")
	}
}

func (l *fakeLine) Set(active bool) error {
	l.pins.mu.Lock()
	defer l.pins.mu.Unlock()
	if l.shut || !l.cfg.Output || l.pins.broken {
		return errors.New("operation not permitted")
	}
	l.set(active)
	return nil
}

func (l *fakeLine) Get() (bool, error) {
	l.pins.mu.Lock()
	defer l.pins.mu.Unlock()
	if l.shut || l.pins.broken {
		return false, errors.New("bad file descriptor")
	}
	level := l.pins.state[l.pin]
	if level == "released" {
		level = l.pins.board[l.pin]
	}
	return (level == "high") != l.cfg.ActiveLow, nil
}

func (l *fakeLine) Close() error {
	l.pins.mu.Lock()
	defer l.pins.mu.Unlock()
	l.shut = true
	delete(l.pins.inputs, l.pin)
	return nil
}

// boardSets is the board driving a pin.
func (p *pins) boardSets(pin int, level string) {
	p.mu.Lock()
	changed := p.board[pin] != level
	p.board[pin] = level
	f, low := p.inputs[pin], p.low[pin]
	p.mu.Unlock()
	if f != nil && changed {
		f(gpio.Edge{Active: (level == "high") != low, At: time.Now()})
	}
}

// boards stands in for the board driver, which offers core.ConnectedBoard.
type boards struct {
	mu   sync.Mutex
	id   string
	busy bool // the board is being flashed
}

func (*boards) Name() string                       { return "board" }
func (*boards) Health(context.Context) core.Health { return core.Health{Usable: true} }
func (*boards) Safe(context.Context) error         { return nil }
func (*boards) Operations() []core.Operation       { return nil }
func (b *boards) Start(_ context.Context, c *core.Core) error {
	c.Offer(core.ConnectedBoard(b))
	return nil
}

func (b *boards) connect(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.id = id
}

func (b *boards) flashing(is bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy = is
}

func (b *boards) ConnectedBoard() (id, chip string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.busy {
		return "", "", core.Refuse("board_busy", true, "A flash job is using the board.")
	}
	if b.id == "" {
		return "", "", core.Fail("board_not_connected", "No known board is connected.")
	}
	return b.id, "esp32", nil
}

type setup struct {
	*jigtest.Jig
	pins  *pins
	board *boards
}

func start(t *testing.T, p *pins, opts core.Options) setup {
	t.Helper()
	cfg, err := benchconfig.Parse([]byte(bench))
	if err != nil {
		t.Fatal(err)
	}
	b := &boards{id: "mini"}
	j := jigtest.Start(t, opts, b, gpio.New(gpio.Options{Boards: cfg.Boards, Open: p.open}))
	return setup{j, p, b}
}

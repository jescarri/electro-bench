package board_test

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"go.bug.st/serial"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/board"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

const bootLine = "\r\n ets Jan  8 2013,rst cause:2, boot mode:(3,6)\r\n"

// bench is a fake USB bus with boards on it. Each board is a pseudo-terminal. A pseudo-terminal has no modem
// lines, so those are acted out here: when RTS lets go, the board boots and prints its first line.
type bench struct {
	t      *testing.T
	boards []benchconfig.Board

	mu        sync.Mutex
	ports     []board.USBPort
	chips     map[string]*chip // by device
	opens     int
	usbResets int
	stuck     bool // the ports cannot be opened
}

type chip struct {
	far      *os.File // the board's side of the serial line
	dtr, rts bool
	resets   []string
	baud     int
	forgets  bool // the adapter loses the speed it is given while its port opens
	replay   bool // the adapter sends its last packet again and again, until it is reset
}

func usb(path string) benchconfig.USB {
	return benchconfig.USB{Vendor: "10c4", Product: "ea60", Serial: "0001", Path: path}
}

var twoBoards = []benchconfig.Board{
	{ID: "mini", Chip: "esp8266", USB: usb("1-1.1"), Baud: 74880, FlashBaud: 460800},
	{ID: "bare", Chip: "esp32", USB: usb("1-1.2"), Baud: 115200, FlashBaud: 460800},
}

func newBench(t *testing.T) *bench {
	return &bench{t: t, boards: twoBoards, chips: map[string]*chip{}}
}

func (b *bench) options() board.Options {
	return board.Options{Boards: b.boards, Every: 10 * time.Millisecond, Open: b.open, ResetUSB: b.resetUSB, Ports: func() ([]board.USBPort, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		return append([]board.USBPort(nil), b.ports...), nil
	}}
}

func (b *bench) resetUSB(p board.USBPort) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.usbResets++
	b.chips[p.Dev].replay = false
	return nil
}

func (b *bench) start() *jigtest.Jig {
	return jigtest.Start(b.t, core.Options{}, board.New(b.options()))
}

// plug connects a board at a USB path and returns it.
func (b *bench) plug(path string) *chip {
	b.t.Helper()
	far, near, err := pty.Open()
	if err != nil {
		b.t.Fatal(err)
	}
	c := &chip{far: far}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.chips[near.Name()] = c
	b.ports = append(b.ports, board.USBPort{Dev: near.Name(), USB: usb(path)})
	b.t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
	return c
}

func (b *bench) unplug(path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, p := range b.ports {
		if p.Path == path {
			_ = b.chips[p.Dev].far.Close()
			b.ports = append(b.ports[:i:i], b.ports[i+1:]...)
			return
		}
	}
}

func (b *bench) open(dev string, baud int) (board.Port, error) {
	p, err := serial.Open(dev, &serial.Mode{BaudRate: 115200})
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stuck {
		_ = p.Close()
		return nil, syscall.EIO
	}
	b.opens++
	b.chips[dev].baud = baud
	if b.chips[dev].forgets {
		b.chips[dev].baud = 9600
	}
	return &port{Port: p, bench: b, chip: b.chips[dev]}, p.SetReadTimeout(50 * time.Millisecond)
}

// port adds the modem lines and speed that a pseudo-terminal lacks.
type port struct {
	serial.Port
	bench *bench
	chip  *chip
}

func (p *port) SetDTR(on bool) error { return p.lines(on, p.chip.rts) }
func (p *port) SetRTS(on bool) error { return p.lines(p.chip.dtr, on) }

func (p *port) lines(dtr, rts bool) error {
	p.bench.mu.Lock()
	defer p.bench.mu.Unlock()
	inReset := p.chip.rts && !p.chip.dtr
	p.chip.dtr, p.chip.rts = dtr, rts
	if inReset && (!rts || dtr) {
		mode := "firmware"
		if dtr {
			mode = "bootloader"
		}
		p.chip.resets = append(p.chip.resets, mode)
		_, _ = fmt.Fprint(p.chip.far, bootLine)
	}
	return nil
}

func (p *port) SetMode(m *serial.Mode) error {
	p.bench.mu.Lock()
	defer p.bench.mu.Unlock()
	if m.BaudRate == 1234567 {
		return fmt.Errorf("invalid argument")
	}
	p.chip.baud = m.BaudRate
	return nil
}

// Speed acts like a CP2102, which takes any speed but reaches 1000000 baud at most, and others only nearly.
func (p *port) Speed() (int, error) {
	p.bench.mu.Lock()
	defer p.bench.mu.Unlock()
	return min(p.chip.baud+p.chip.baud/200, 1000000), nil
}

func (b *bench) speed(c *chip) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return c.baud
}

func (c *chip) print(t *testing.T, s string) {
	t.Helper()
	if _, err := c.far.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

// Read acts out the replay seen on a CP2102: about 315 KB/s, whatever the speed of the line.
func (p *port) Read(buf []byte) (int, error) {
	p.bench.mu.Lock()
	replay := p.chip.replay
	p.bench.mu.Unlock()
	if !replay {
		return p.Port.Read(buf)
	}
	time.Sleep(time.Millisecond)
	return copy(buf, strings.Repeat("\r\nready\r\n", 35)), nil
}

// stepClock only moves when told.
type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// killStub ends a hanging stub esptool, which then counts as failed.
func (f *flashBench) killStub() {
	f.t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(f.read("hanging")))
	if err != nil {
		f.t.Fatal(err)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		f.t.Fatal(err)
	}
}

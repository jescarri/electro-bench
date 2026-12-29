package board

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"
	"golang.org/x/sys/unix"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
)

// Port is a serial port with the two modem lines that reset a board: RTS pulls EN low, DTR pulls IO0 low.
type Port interface {
	io.ReadWriteCloser
	SetDTR(bool) error
	SetRTS(bool) error
	SetMode(*serial.Mode) error
	Speed() (int, error) // the speed the adapter really uses
}

const readTimeout = 100 * time.Millisecond

// OpenPort opens a serial port with DTR and RTS released, so that the board is not reset.
func OpenPort(dev string, baud int) (Port, error) {
	p, err := serial.Open(dev, &serial.Mode{BaudRate: baud, InitialStatusBits: &serial.ModemOutputBits{}})
	if err != nil {
		return nil, err
	}
	if err := p.SetReadTimeout(readTimeout); err != nil {
		return nil, errors.Join(err, p.Close())
	}
	return &ttyPort{Port: p, dev: dev}, nil
}

type ttyPort struct {
	serial.Port
	dev string
}

// Speed asks the kernel, whose drivers put the real speed back into the port's settings. It asks through the file that
// is open already, because opening the port once more would raise DTR and RTS.
func (p *ttyPort) Speed() (int, error) {
	files, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0, err
	}
	for _, f := range files {
		fd, err := strconv.Atoi(f.Name())
		if err != nil {
			continue
		}
		if to, _ := os.Readlink("/proc/self/fd/" + f.Name()); to != p.dev {
			continue
		}
		t, err := unix.IoctlGetTermios(fd, unix.TCGETS2)
		if err != nil {
			return 0, err
		}
		return int(t.Ospeed), nil
	}
	return 0, fmt.Errorf("%s is not open", p.dev)
}

// connection owns the serial port. It opens it whenever the one known board is plugged in, and lends it to
// the flash job.
type connection struct {
	boards []benchconfig.Board
	ports  func() ([]USBPort, error)
	open   func(dev string, baud int) (Port, error)
	log    *recorder

	resetUSB func(USBPort) error
	event    func(typ string, data map[string]any)
	every    time.Duration // between two looks at the USB devices

	use sync.Mutex // held while someone writes to the port, resets the board or changes the speed

	mu     sync.Mutex
	board  *benchconfig.Board // the connected board
	usb    USBPort            // where it is connected
	port   Port
	reader chan struct{} // closed when the port's reader has ended
	baud   int           // 0 for the board's own speed
	lent   string        // who has the port now, if not the recorder
	why    *core.Error   // why there is no port
	kick   chan struct{} // asks for a look at the USB devices now
	closed bool          // the driver has stopped, so the port stays closed
}

func (c *connection) run(ctx context.Context) {
	tick := time.NewTicker(c.every)
	defer tick.Stop()
	for {
		c.look()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-c.kick:
		}
	}
}

// find returns the one known board that is plugged in.
func (c *connection) find() (*benchconfig.Board, USBPort, *core.Error) {
	ports, err := c.ports()
	if err != nil {
		return nil, USBPort{}, core.Fail("usb_unreadable", "The jig cannot list its USB devices: %v", err)
	}
	var board *benchconfig.Board
	var usb USBPort
	var found, unknown []string
	for _, p := range ports {
		known := false
		for i := range c.boards {
			if matches(c.boards[i].USB, p) {
				known = true
				board, usb = &c.boards[i], p
				found = append(found, fmt.Sprintf("%s on USB path %s", c.boards[i].ID, p.Path))
			}
		}
		if !known {
			unknown = append(unknown, fmt.Sprintf("%s:%s serial %q on USB path %s", p.Vendor, p.Product, p.Serial, p.Path))
		}
	}
	switch {
	case len(found) == 1:
		return board, usb, nil
	case len(found) > 1:
		slices.Sort(found)
		return nil, USBPort{}, core.Fail("several_boards", "Several known boards are connected: %s. Unplug all but one.", strings.Join(found, ", ")).
			With("boards", found)
	case len(unknown) > 0:
		return nil, USBPort{}, core.Fail("board_not_connected", "No known board is connected. Not in the bench config: %s.", strings.Join(unknown, ", "))
	default:
		return nil, USBPort{}, core.Fail("board_not_connected", "No known board is connected.")
	}
}

// look opens or closes the port to match what is plugged in.
func (c *connection) look() {
	board, usb, why := c.find()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if c.port != nil && (why != nil || c.board != board || c.usb.Dev != usb.Dev || isClosed(c.reader)) {
		c.disconnect()
		c.event("disconnected", map[string]any{"board": c.board.ID})
	}
	c.board, c.usb = board, usb
	if why != nil {
		c.setWhy(why)
		return
	}
	if c.lent != "" {
		c.why = core.Refuse("board_busy", true, "%s is using the board.", c.lent)
		return
	}
	if c.port != nil {
		return
	}
	port, err := c.open(usb.Dev, c.speed())
	if err != nil {
		c.setWhy(core.Fail("port_unavailable", "The jig cannot open %s, the serial port of board %s: %v", usb.Dev, board.ID, err))
		return
	}
	first, replay, err := probe(port, c.speed())
	if err != nil {
		_ = port.Close()
		c.setWhy(core.Fail("port_unavailable", "The jig cannot read %s, the serial port of board %s: %v", usb.Dev, board.ID, err))
		return
	}
	if replay {
		_ = port.Close()
		c.event("adapter_reset", map[string]any{"board": board.ID, "why": "the USB adapter replayed old data", "discarded_bytes": len(first)})
		c.setWhy(core.Fail("adapter_reset", "The USB adapter of board %s replayed old data, so the jig is resetting it.", board.ID))
		if err := c.resetUSB(usb); err != nil {
			c.setWhy(core.Fail("port_unavailable", "The USB adapter of board %s replays old data and cannot be reset: %v", board.ID, err))
			return
		}
		c.lookNow()
		return
	}
	if len(first) > 0 {
		c.log.add(board.ID, first)
	}
	c.port, c.why, c.reader = port, nil, make(chan struct{})
	go c.record(port, board.ID, c.reader)
	c.event("connected", map[string]any{"board": board.ID, "baud": c.speed()})
	c.log.signal()
}

const (
	settleTime = 20 * time.Millisecond
	probeTime  = 100 * time.Millisecond
)

// probe reads what the port has right after opening. What comes at once was in the adapter already, partly
// overwritten, so it is dropped: the log starts when the port opens. A CP2102 that received something while its port was
// closed sends that again and again, at USB speed, until the board prints something new. More bytes than the
// line can carry are such a replay, not output of the board.
//
// The speed is set a second time once that is over. A CP2102 that receives something while its port opens can lose the
// first setting without a sign of it, and then everything the board prints is garbage. Seen when the driver was bound
// again while the board printed.
func probe(port Port, baud int) (first []byte, replay bool, err error) {
	limit := 2*baud/10*int(probeTime/time.Millisecond)/1000 + 512
	buf := make([]byte, 4096)
	opened := time.Now()
	total := 0
	settled := false
	for time.Since(opened) < probeTime {
		n, err := port.Read(buf)
		if err != nil {
			return nil, false, err
		}
		if total += n; time.Since(opened) < settleTime {
			continue
		}
		if !settled {
			settled = true
			if err := port.SetMode(&serial.Mode{BaudRate: baud}); err != nil {
				return nil, false, err
			}
			continue // these bytes came at the old speed
		}
		if first = append(first, buf[:n]...); total > limit {
			return first, true, nil
		}
	}
	if !settled { // the board was silent all the time
		err = port.SetMode(&serial.Mode{BaudRate: baud})
	}
	return first, false, err
}

// setWhy keeps the reason why there is no port, and tells who waits for serial output. c.mu is held.
func (c *connection) setWhy(why *core.Error) {
	changed := c.why == nil || c.why.Code != why.Code
	c.why = why
	if changed {
		c.log.signal()
	}
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (c *connection) speed() int {
	if c.baud != 0 {
		return c.baud
	}
	return c.board.Baud
}

// disconnect closes the port and waits for its reader. c.mu is held.
func (c *connection) disconnect() {
	_ = c.port.Close()
	<-c.reader
	c.port = nil
}

// record copies everything the board sends into the log, until the port fails or is closed.
func (c *connection) record(port Port, board string, done chan struct{}) {
	buf := make([]byte, 32<<10)
	for {
		n, err := port.Read(buf)
		if n > 0 {
			c.log.add(board, buf[:n])
		}
		if err != nil {
			close(done)
			c.lookNow()
			return
		}
	}
}

func (c *connection) lookNow() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// state returns the connected board, or why it cannot be used. A board ID, if given, must be the connected one.
func (c *connection) state(id string) (*benchconfig.Board, *core.Error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checked(id)
}

func (c *connection) checked(id string) (*benchconfig.Board, *core.Error) {
	if id != "" && !slices.ContainsFunc(c.boards, func(b benchconfig.Board) bool { return b.ID == id }) {
		return nil, core.NotFound("unknown_board", "The bench config has no board %q.", id)
	}
	if c.port == nil && c.why == nil {
		return nil, core.Fail("board_not_connected", "The jig is still looking for the board.")
	}
	if id != "" && c.board != nil && c.board.ID != id {
		return nil, core.Fail("board_not_connected", "Board %s is not connected; %s is.", id, c.board.ID)
	}
	if c.port != nil && isClosed(c.reader) {
		return nil, core.Fail("board_not_connected", "The connection to board %s was just lost.", c.board.ID)
	}
	if c.why != nil {
		return nil, c.why
	}
	return c.board, nil
}

// with runs f with the port. One caller at a time.
func (c *connection) with(id string, f func(Port, *benchconfig.Board) error) error {
	c.use.Lock()
	defer c.use.Unlock()
	c.mu.Lock()
	board, why := c.checked(id)
	port := c.port
	c.mu.Unlock()
	if why != nil {
		return why
	}
	if err := f(port, board); err != nil {
		var known *core.Error
		if errors.As(err, &known) {
			return err
		}
		c.lookNow()
		return core.Fail("board_not_connected", "The connection to board %s broke: %v", board.ID, err)
	}
	return nil
}

// setBaud changes the speed until the next safe state. 0 stands for the board's own speed.
func (c *connection) setBaud(id string, baud int) (int, error) {
	var set int
	err := c.with(id, func(p Port, b *benchconfig.Board) error {
		set = baud
		if baud == 0 {
			set = b.Baud
		}
		c.mu.Lock()
		before := b.Baud
		if c.baud != 0 {
			before = c.baud
		}
		c.mu.Unlock()
		if err := p.SetMode(&serial.Mode{BaudRate: set}); err != nil {
			return core.Fail("baud_not_possible", "The serial adapter does not accept %d baud: %v", set, err)
		}
		// An adapter takes a speed it cannot reach without an error, and uses the nearest one. 3% off still works.
		if real, err := p.Speed(); err == nil && (real < set-set*3/100 || real > set+set*3/100) {
			_ = p.SetMode(&serial.Mode{BaudRate: before})
			return core.Fail("baud_not_possible", "The serial adapter cannot do %d baud; the nearest is %d.", set, real)
		}
		c.mu.Lock()
		c.baud = baud
		c.mu.Unlock()
		return nil
	})
	return set, err
}

// lend closes the port and gives its name to someone else, such as esptool. giveBack must be called; it
// returns when the recorder has the port again, or why it has not.
func (c *connection) lend(id, to string) (board *benchconfig.Board, dev string, giveBack func() error, err error) {
	c.use.Lock()
	defer c.use.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	board, why := c.checked(id)
	if why != nil {
		return nil, "", nil, why
	}
	c.disconnect()
	c.lent = to
	c.why = core.Refuse("board_busy", true, "%s is using the board.", to)
	return board, c.usb.Dev, c.takeBack, nil
}

// takeBack opens the port again for the recorder. It tries for a few seconds, because a USB adapter may just
// have been plugged in again.
func (c *connection) takeBack() error {
	c.mu.Lock()
	c.lent = "" // c.why stays board_busy until look has the port again
	c.mu.Unlock()
	for try := 0; ; try++ {
		c.look()
		c.mu.Lock()
		closed := c.closed
		c.mu.Unlock()
		if _, why := c.state(""); why == nil {
			return nil
		} else if try == 10 || closed {
			return why
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (c *connection) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.port != nil {
		c.disconnect()
	}
	c.closed = true
	c.why = core.Fail("service_stopping", "The jig's service is stopping.")
}

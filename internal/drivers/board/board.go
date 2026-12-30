// Package board is the driver for the board being tested: its serial log, reset and flash.
package board

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"regexp"
	"regexp/syntax"
	"slices"
	"time"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
)

// Options configure the driver. The functions can be replaced in tests.
type Options struct {
	Boards  []benchconfig.Board
	Ports   func() ([]USBPort, error)
	Open    func(dev string, baud int) (Port, error)
	Esptool string        // path of esptool; default /opt/jig/esptool
	Every   time.Duration // between two looks at the USB devices; default 500 ms

	// ResetUSB resets a USB adapter as if it were plugged in again. The board keeps running.
	ResetUSB func(USBPort) error
}

// Driver implements core.Driver.
type Driver struct {
	opts Options
	core *core.Core
	conn *connection
	log  *recorder
	stop context.CancelFunc
	done chan struct{}
}

// New returns the driver for the boards of a bench config.
func New(opts Options) *Driver {
	if opts.Ports == nil {
		opts.Ports = func() ([]USBPort, error) { return USBPorts("/sys") }
	}
	if opts.Esptool == "" {
		opts.Esptool = "/opt/jig/esptool"
	}
	if opts.Open == nil {
		opts.Open = OpenPort
	}
	if opts.ResetUSB == nil {
		opts.ResetUSB = func(p USBPort) error { return resetUSB("/sys", p) }
	}
	if opts.Every == 0 {
		opts.Every = 500 * time.Millisecond
	}
	return &Driver{opts: opts}
}

// Name implements core.Driver.
func (*Driver) Name() string { return "board" }

// Start begins to record. It does not need a board to be connected.
func (d *Driver) Start(ctx context.Context, c *core.Core) error {
	d.core = c
	d.log = newRecorder(c)
	d.conn = &connection{boards: d.opts.Boards, ports: d.opts.Ports, open: d.opts.Open, every: d.opts.Every, log: d.log, resetUSB: d.opts.ResetUSB,
		event: func(typ string, data map[string]any) { c.Event("board", typ, data) }, kick: make(chan struct{}, 1)}
	d.conn.look()
	c.Offer(core.ConnectedBoard(d))
	ctx, d.stop = context.WithCancel(context.WithoutCancel(ctx)) // the log goes on until Stop
	d.done = make(chan struct{})
	go func() {
		defer close(d.done)
		d.conn.run(ctx)
	}()
	return nil
}

// ConnectedBoard implements core.ConnectedBoard.
func (d *Driver) ConnectedBoard() (id, chip string, err error) {
	d.conn.mu.Lock()
	defer d.conn.mu.Unlock()
	_, why := d.conn.checked("")
	if b := d.conn.board; b != nil {
		id, chip = b.ID, b.Chip
	}
	if why != nil {
		return id, chip, why
	}
	return id, chip, nil
}

// Stop closes the port. That does not reset the board.
func (d *Driver) Stop() error {
	d.stop()
	<-d.done
	d.conn.stop()
	d.log.close()
	return nil
}

// Safe puts the speed back and completes the log. The board itself has no safe state: only its firmware
// knows what it does.
func (d *Driver) Safe(ctx context.Context) error {
	d.conn.mu.Lock()
	changed := d.conn.baud != 0
	d.conn.mu.Unlock()
	if changed {
		if _, err := d.conn.setBaud("", 0); err != nil {
			d.conn.mu.Lock()
			d.conn.baud = 0 // for when the board is back
			d.conn.mu.Unlock()
		}
	}
	d.log.setMark()
	return d.log.flush(ctx, true)
}

// Flush implements core.Flusher. A line that has only partly arrived is split there.
func (d *Driver) Flush(ctx context.Context) error { return d.log.flush(ctx, false) }

// Health implements core.Driver.
func (d *Driver) Health(context.Context) core.Health {
	if len(d.opts.Boards) == 0 {
		return core.Health{Reason: "The bench config lists no boards."}
	}
	d.conn.mu.Lock()
	defer d.conn.mu.Unlock()
	b, why := d.conn.checked("")
	if why != nil {
		return core.Health{Reason: why.Reason}
	}
	limited := ""
	if err := d.haveEsptool(); err != nil {
		limited = err.Reason
	}
	return core.Health{Usable: true, Reason: limited, Detail: map[string]any{"board": b.ID, "chip": b.Chip, "port": d.conn.usb.Dev,
		"usb_path": d.conn.usb.Path, "baud": d.conn.speed()}}
}

type boardIn struct {
	Board string `json:"board,omitempty" jsonschema:"board ID; default the connected board"`
}

type statusOut struct {
	Board    string   `json:"board" jsonschema:"ID of the connected board"`
	Chip     string   `json:"chip"`
	Baud     int      `json:"baud" jsonschema:"current speed of the serial log"`
	Position int64    `json:"position" jsonschema:"end of the serial log"`
	Known    []string `json:"known" jsonschema:"every board in the bench config"`
}

type resetIn struct {
	Board string `json:"board,omitempty" jsonschema:"board ID; default the connected board"`
	Mode  string `json:"mode,omitempty" enum:"firmware,bootloader" jsonschema:"what the board starts; default firmware"`
}

type resetOut struct {
	Board    string `json:"board"`
	Mode     string `json:"mode"`
	Position int64  `json:"position" jsonschema:"where the log of this boot starts: read or wait from here"`
}

type readIn struct {
	From     *int64 `json:"from,omitempty" jsonschema:"position to start at; default the last reset or flash or else the start of the run"`
	MaxBytes int    `json:"max_bytes,omitempty" jsonschema:"at most this many bytes, up to 1048576; default 65536"`
}

// text is a piece of the serial log.
type text struct {
	Position int64  `json:"position" jsonschema:"position of the first byte"`
	Next     int64  `json:"next" jsonschema:"position after the last byte: read on from here"`
	Text     string `json:"text"`
	Base64   string `json:"base64,omitempty" jsonschema:"the exact bytes, given when they are not all valid UTF-8 text"`
}

type followIn struct {
	From *int64 `json:"from,omitempty" jsonschema:"position to start at; default the last reset or flash or else the start of the run"`
}

type waitIn struct {
	Pattern   string `json:"pattern" jig:"pattern" jsonschema:"regular expression (Go syntax); ^ and $ match at line ends. End it with $ to get a whole line: without it, a match can end where the output so far ends"`
	From      *int64 `json:"from,omitempty" jsonschema:"position to start at, such as the one board.reset or serial.write returned; default the last reset or flash or else the start of the run"`
	TimeoutMS int    `json:"timeout_ms,omitempty" jsonschema:"give up after this time, up to 600000; default 10000"`
}

type waitOut struct {
	Matched  bool     `json:"matched" jsonschema:"false when the time limit passed first"`
	Match    string   `json:"match,omitempty" jsonschema:"the text that matched"`
	Groups   []string `json:"groups,omitempty" jsonschema:"the text of each group in the pattern"`
	Position int64    `json:"position" jsonschema:"where the match starts, or how far was searched"`
	Next     int64    `json:"next" jsonschema:"position after the match: read or wait on from here"`
	WaitedMS int64    `json:"waited_ms"`

	parts []int64   // where the match and its groups are in the serial log, in pairs; -1 for a group that did not match
	log   *recorder // the serial log, to see what is around the match
}

// OnTimeline implements core.TimelineForm: a match can be a part of a secret, which only the log around it shows.
func (w waitOut) OnTimeline(secrets []string) any {
	if !w.Matched {
		return w
	}
	texts, ok := w.log.hidden(w.parts, secrets)
	if !ok {
		w.Match, w.Groups = core.Redacted, nil
		return w
	}
	w.Match, w.Groups = texts[0], texts[1:]
	return w
}

type writeIn struct {
	Board  string `json:"board,omitempty" jsonschema:"board ID; default the connected board"`
	Text   string `json:"text,omitempty" jsonschema:"text to send as it is; no line end is added unless newline is set"`
	Base64 string `json:"base64,omitempty" jsonschema:"bytes to send, instead of text"`
	Secret string `json:"secret,omitempty" jig:"secret" jsonschema:"text to send, instead of text, that is kept out of the log and the timeline, also when the board echoes it. Send only the password itself; if the board prints it, the raw serial log still has it"`
	Line   bool   `json:"newline,omitempty" jsonschema:"send a line feed after it"`
}

type writeOut struct {
	Bytes    int   `json:"bytes"`
	Position int64 `json:"position" jsonschema:"where the serial log was before writing: read or wait for the answer from here"`
}

type baudIn struct {
	Board string `json:"board,omitempty" jsonschema:"board ID; default the connected board"`
	Baud  int    `json:"baud" jsonschema:"speed in baud; 0 for the board's own"`
}

type baudOut struct {
	Baud     int   `json:"baud"`
	Position int64 `json:"position" jsonschema:"where the serial log was at the change"`
}

// Operations implements core.Driver.
func (d *Driver) Operations() []core.Operation {
	return []core.Operation{
		core.Op("board.status", "Report the connected board.", d.status),
		core.Op("board.reset", "Reset the board into its firmware or its bootloader.", d.reset, core.Hold),
		core.JobOp("board.flash", "Write a bundle to the board's flash, verify it, and reset the board. Runs as a job.", d.flash),
		core.Op("serial.read", "Read the board's serial log from any earlier position.", d.read, core.Recorded),
		core.StreamOp("serial.follow", "Follow the board's serial log live.", d.follow),
		core.Op("serial.wait", "Wait until a pattern appears in the serial log, or a time limit passes.", d.wait),
		core.Op("serial.write", "Write to the board's serial input.", d.write, core.Hold),
		core.Op("serial.baud", "Change the serial speed, until the run ends.", d.baud, core.Hold),
	}
}

func (d *Driver) status(_ context.Context, _ *core.Call, in boardIn) (statusOut, error) {
	d.conn.mu.Lock()
	defer d.conn.mu.Unlock()
	b, why := d.conn.checked(in.Board)
	if why != nil {
		return statusOut{}, why
	}
	out := statusOut{Board: b.ID, Chip: b.Chip, Position: d.log.position()}
	out.Baud = b.Baud
	if d.conn.baud != 0 {
		out.Baud = d.conn.baud
	}
	for _, k := range d.opts.Boards {
		out.Known = append(out.Known, k.ID)
	}
	return out, nil
}

func (d *Driver) reset(_ context.Context, _ *core.Call, in resetIn) (resetOut, error) {
	if in.Mode == "" {
		in.Mode = "firmware"
	}
	return d.resetTo(in.Board, in.Mode)
}

// resetTo resets the board with the circuit that esptool uses too: RTS alone holds the chip in reset, DTR
// alone holds IO0 low, and both together do nothing.
func (d *Driver) resetTo(id, mode string) (resetOut, error) {
	out := resetOut{Mode: mode}
	err := d.conn.with(id, func(p Port, b *benchconfig.Board) error {
		out.Board = b.ID
		// The new log starts while the chip is held in reset: what it printed before has arrived by then.
		mark := func(bool) error { out.Position = d.log.setMark(); return nil }
		type step struct {
			set  func(bool) error
			on   bool
			wait time.Duration
		}
		steps := []step{{p.SetDTR, false, 0}, {p.SetRTS, true, 100 * time.Millisecond}, {mark, true, 0}, {p.SetRTS, false, 0}}
		if mode == "bootloader" {
			steps = []step{{p.SetDTR, false, 0}, {p.SetRTS, true, 100 * time.Millisecond}, {mark, true, 0},
				{p.SetDTR, true, 0}, {p.SetRTS, false, 50 * time.Millisecond}, {p.SetDTR, false, 0}}
		}
		for _, s := range steps {
			if err := s.set(s.on); err != nil {
				return err
			}
			time.Sleep(s.wait)
		}
		return nil
	})
	return out, err
}

func (d *Driver) read(_ context.Context, _ *core.Call, in readIn) (text, error) {
	switch {
	case in.MaxBytes == 0:
		in.MaxBytes = 64 << 10
	case in.MaxBytes < 0 || in.MaxBytes > 1<<20:
		return text{}, core.BadInput("max_bytes is not between 1 and 1048576.")
	}
	pos, _, err := d.log.from(in.From)
	if err != nil {
		return text{}, err
	}
	buf := make([]byte, in.MaxBytes)
	n, err := d.log.read(pos, buf)
	if err != nil {
		return text{}, err
	}
	if n == 0 {
		// "No output" is only an observation while the jig is listening.
		if _, why := d.conn.state(""); why != nil {
			return text{}, why
		}
	}
	return piece(pos, buf[:n]), nil
}

func piece(pos int64, b []byte) text {
	data := map[string]any{}
	addText(data, b)
	t := text{Position: pos, Next: pos + int64(len(b)), Text: string(b)}
	t.Base64, _ = data["base64"].(string)
	return t
}

func (d *Driver) follow(ctx context.Context, _ *core.Call, in followIn, emit func(text) error) error {
	pos, _, err := d.log.from(in.From)
	if err != nil {
		return err
	}
	buf := make([]byte, 32<<10)
	for {
		_, changed, err := d.log.from(nil)
		if err != nil {
			return err
		}
		n, err := d.log.read(pos, buf)
		if err != nil {
			return err
		}
		if n > 0 {
			if err := emit(piece(pos, buf[:n])); err != nil {
				return err
			}
			pos += int64(n)
			continue
		}
		if _, why := d.conn.state(""); why != nil && why.Code != "board_busy" {
			return why
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

const (
	waitWindow = 64 << 10 // the longest match serial.wait can find
	maxWait    = 10 * time.Minute
)

func (d *Driver) wait(ctx context.Context, _ *core.Call, in waitIn) (waitOut, error) {
	re, err := regexp.Compile("(?m)" + in.Pattern)
	if err != nil {
		reason := err.Error()
		var wrong *syntax.Error
		if errors.As(err, &wrong) {
			reason = string(wrong.Code) // the whole error repeats the pattern, which may be a part of a secret
		}
		return waitOut{}, core.BadInput("The pattern is not a regular expression: %s", reason)
	}
	limit := time.Duration(in.TimeoutMS) * time.Millisecond
	switch {
	case in.TimeoutMS == 0:
		limit = 10 * time.Second
	case limit < 0 || limit > maxWait:
		return waitOut{}, core.BadInput("timeout_ms is not between 1 and %d.", maxWait.Milliseconds())
	}
	start, _, err := d.log.from(in.From)
	if err != nil {
		return waitOut{}, err
	}
	lineEnds := looksAhead(in.Pattern)
	began := time.Now()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	var window []byte // the log from start on
	buf := make([]byte, 32<<10)
	last := int64(-1) // once the time is up: where the log ended then
	settled := false  // nothing has come for a while
	for {
		_, changed, err := d.log.from(nil)
		if err != nil {
			return waitOut{}, err
		}
		n, err := d.log.read(start+int64(len(window)), buf)
		if err != nil {
			return waitOut{}, err
		}
		window = append(window, buf[:n]...)
		select { // also when the board never stops printing
		case <-ctx.Done():
			return waitOut{}, ctx.Err()
		case <-timer.C:
			last = d.log.position()
		default:
		}
		settled = settled && n == 0
		timeUp := last >= 0 && start+int64(len(window)) >= last // what came in time is searched to its end
		if m := find(re, window, lineEnds && !timeUp && !settled); m != nil {
			out := waitOut{Matched: true, Match: string(window[m[0]:m[1]]), Position: start + int64(m[0]),
				Next: start + int64(m[1]), WaitedMS: time.Since(began).Milliseconds(), log: d.log}
			for _, i := range m {
				at := int64(-1)
				if i >= 0 {
					at = start + int64(i)
				}
				out.parts = append(out.parts, at)
			}
			for i := 2; i < len(m); i += 2 {
				group := ""
				if m[i] >= 0 {
					group = string(window[m[i]:m[i+1]])
				}
				out.Groups = append(out.Groups, group)
			}
			return out, nil
		}
		if n > 0 && !timeUp {
			if extra := len(window) - waitWindow; extra > 0 {
				if i := bytes.IndexByte(window[extra:], '\n'); i >= 0 && i < waitWindow/8 {
					extra += i + 1 // start with a whole line, for ^
				}
				window = append([]byte(nil), window[extra:]...)
				start += int64(extra)
			}
			continue
		}
		_, why := d.conn.state("")
		if why != nil && (timeUp || why.Code != "board_busy") {
			return waitOut{}, why // the jig stopped listening, so nothing can be said about the board
		}
		if timeUp {
			end := start + int64(len(window))
			return waitOut{Position: end, Next: end, WaitedMS: time.Since(began).Milliseconds()}, nil
		}
		var quiet <-chan time.Time
		if lineEnds && !settled {
			quiet = time.After(lineIdle)
		}
		select {
		case <-ctx.Done():
			return waitOut{}, ctx.Err()
		case <-changed:
			time.Sleep(5 * time.Millisecond) // at high speeds, search several pieces at once
		case <-quiet:
			settled = true // a prompt: the board waits, so this is the end of the line for now
		case <-timer.C:
			last = d.log.position() // look once more, then report
		}
	}
}

// looksAhead says whether a pattern can depend on what comes after its match, as with $ or \b.
func looksAhead(pattern string) bool {
	tree, err := syntax.Parse("(?m)"+pattern, syntax.Perl)
	if err != nil {
		return false
	}
	var look func(*syntax.Regexp) bool
	look = func(r *syntax.Regexp) bool {
		switch r.Op {
		case syntax.OpEndLine, syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
			return true
		}
		return slices.ContainsFunc(r.Sub, look)
	}
	return look(tree)
}

// find returns the first match, as FindSubmatchIndex does. Boards end their lines with \r\n, but $ only knows \n, so
// it searches without those \r first, and then in the bytes as they are. If more is set, the text goes on: a
// match that reaches its end is not taken yet, because the next bytes may change it.
func find(re *regexp.Regexp, window []byte, more bool) []int {
	if len(window) == 0 {
		return nil
	}
	clean := bytes.ReplaceAll(window, []byte("\r\n"), []byte("\n"))
	if m := re.FindSubmatchIndex(clean); m != nil {
		if more && m[1] == len(clean) {
			return nil
		}
		at := make([]int, 0, len(clean)+1) // where each byte of clean is in window
		for i := range window {
			if window[i] == '\n' && i > 0 && window[i-1] == '\r' {
				at[len(at)-1] = i - 1
				continue
			}
			at = append(at, i)
		}
		at = append(at, len(window))
		for i := range m {
			if m[i] >= 0 {
				m[i] = at[m[i]]
			}
		}
		return m
	}
	m := re.FindSubmatchIndex(window)
	if m != nil && more && m[1] == len(window) {
		return nil
	}
	return m
}

func (d *Driver) write(_ context.Context, _ *core.Call, in writeIn) (writeOut, error) {
	given := 0
	for _, s := range []string{in.Text, in.Base64, in.Secret} {
		if s != "" {
			given++
		}
	}
	if given > 1 {
		return writeOut{}, core.BadInput("Give only one of text, base64 and secret.")
	}
	b := []byte(in.Text + in.Secret)
	if in.Base64 != "" {
		var err error
		if b, err = base64.StdEncoding.DecodeString(in.Base64); err != nil {
			return writeOut{}, core.BadInput("base64: %v", err)
		}
	}
	if in.Line {
		b = append(b, '\n')
	}
	if len(b) == 0 {
		return writeOut{}, core.BadInput("There is nothing to write: give text, base64 or newline.")
	}
	out := writeOut{Position: d.log.position()}
	err := d.conn.with(in.Board, func(p Port, _ *benchconfig.Board) error {
		for out.Bytes < len(b) {
			n, err := p.Write(b[out.Bytes:])
			if err != nil {
				return err
			}
			out.Bytes += n
		}
		return nil
	})
	return out, err
}

func (d *Driver) baud(_ context.Context, _ *core.Call, in baudIn) (baudOut, error) {
	if in.Baud < 0 || in.Baud > 4_000_000 {
		return baudOut{}, core.BadInput("baud is not between 0 and 4000000.")
	}
	set, err := d.conn.setBaud(in.Board, in.Baud)
	return baudOut{Baud: set, Position: d.log.position()}, err
}

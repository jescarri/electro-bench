package gpio

import (
	"context"
	"math"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
)

const (
	maxTime  = 10 * time.Minute // of one press, sequence or wait
	maxSteps = 1000
)

type lineOut struct {
	Line      string `json:"line"`
	Pin       int    `json:"pin" jsonschema:"the Pi's BCM pin number"`
	Direction string `json:"direction" enum:"input,output" jsonschema:"as the jig sees it: the board drives an input"`
	Drive     string `json:"drive,omitempty" jsonschema:"open-drain or push-pull; an open-drain line is pulled low or released, never driven high"`
	Pull      string `json:"pull"`
	Active    string `json:"active" enum:"high,low" jsonschema:"the level that counts as active"`
	Idle      string `json:"idle,omitempty" jsonschema:"the state of an output in the jig's safe state"`
	Set       string `json:"set,omitempty" jsonschema:"what the jig last set an output to"`
	State     string `json:"state" enum:"active,inactive" jsonschema:"what is on the wire now"`
	Level     string `json:"level" enum:"high,low" jsonschema:"the level on the wire now"`
}

type statusOut struct {
	Board string    `json:"board"`
	Lines []lineOut `json:"lines"`
}

type lineIn struct {
	Line string `json:"line" jsonschema:"name of the line in the bench config; gpio.status lists them"`
}

type readOut struct {
	lineOut
	Next int `json:"next" jsonschema:"seq of the next edge: gpio.wait from here misses nothing after this read, and may return an edge from just before it"`
}

type setIn struct {
	Line  string `json:"line" jsonschema:"name of the line in the bench config; gpio.status lists them"`
	State string `json:"state" enum:"active,inactive"`
}

type setOut struct {
	Line  string    `json:"line"`
	State string    `json:"state"`
	SetAt core.Time `json:"set_at"`
	Next  int       `json:"next" jsonschema:"seq of the next edge just before the line was set: gpio.wait from here for the board's answer"`
}

type pressIn struct {
	Line string `json:"line" jsonschema:"name of the line in the bench config; gpio.status lists them"`
	MS   int    `json:"ms" jsonschema:"how long the line is active, 1 to 600000; from 20 on the actual time is within 10 ms"`
}

type pressOut struct {
	Line        string    `json:"line"`
	RequestedMS int       `json:"requested_ms"`
	ActualMS    float64   `json:"actual_ms" jsonschema:"measured by the jig"`
	SetAt       core.Time `json:"set_at" jsonschema:"when the line became active"`
	Next        int       `json:"next" jsonschema:"seq of the next edge just before the press: gpio.wait from here for the board's answer"`
}

type stepIn struct {
	Line  string `json:"line"`
	State string `json:"state" enum:"active,inactive"`
	MS    int    `json:"ms" jsonschema:"time until the next step, or the end; 0 for a step together with the next one"`
}

type sequenceIn struct {
	Steps []stepIn `json:"steps" jsonschema:"up to 1000 steps, 600000 ms together. Lines keep their last state at the end"`
}

type stepOut struct {
	Line        string    `json:"line"`
	State       string    `json:"state"`
	RequestedMS int       `json:"requested_ms"`
	ActualMS    float64   `json:"actual_ms"`
	SetAt       core.Time `json:"set_at"`
}

type sequenceOut struct {
	Steps []stepOut `json:"steps"`
	Next  int       `json:"next" jsonschema:"seq of the next edge just before the sequence: gpio.wait from here for the board's answer"`
}

type waitIn struct {
	Line      string `json:"line" jsonschema:"name of an input line in the bench config"`
	Edge      string `json:"edge,omitempty" enum:"active,inactive,any" jsonschema:"what the line must change to; default any"`
	From      *int   `json:"from,omitempty" jsonschema:"seq to start at, such as next from another gpio operation; default where your last wait on this line left off, or else the start of the run"`
	TimeoutMS int    `json:"timeout_ms,omitempty" jsonschema:"give up after this time, up to 600000; default 10000"`
}

type waitOut struct {
	Seen  bool   `json:"seen" jsonschema:"false when the time limit passed first"`
	Edge  *edge  `json:"edge,omitempty"`
	State string `json:"state" enum:"active,inactive" jsonschema:"what is on the line now, which may be after later edges"`
	Next  int    `json:"next" jsonschema:"seq to wait from for the one after"`
}

// Operations implements core.Driver.
func (d *Driver) Operations() []core.Operation {
	return []core.Operation{
		core.Op("gpio.status", "List the lines wired to the connected board, with their setup and current level.", d.status),
		core.Op("gpio.read", "Read a line.", d.read),
		core.Op("gpio.set", "Set an output line active or inactive, until it is changed or the run ends.", d.set, core.Hold),
		core.Op("gpio.press", "Make an output line active for a time, then inactive, like a finger on a button.", d.press, core.Hold),
		core.Op("gpio.sequence", "Play timed steps on one or more output lines, to simulate a sensor or a pattern of presses.", d.sequence, core.Hold),
		core.Op("gpio.wait", "Wait until an input line changes, or a time limit passes.", d.wait),
	}
}

func (d *Driver) status(context.Context, *core.Call, struct{}) (statusOut, error) {
	err := d.enter()
	defer d.mu.Unlock()
	if err != nil {
		return statusOut{}, err
	}
	out := statusOut{Board: d.board, Lines: []lineOut{}}
	for _, name := range d.names() {
		l, err := d.lines[name].look()
		if err != nil {
			return statusOut{}, err
		}
		out.Lines = append(out.Lines, l)
	}
	return out, nil
}

// look reads what is on the wire.
func (l *line) look() (lineOut, error) {
	active, err := l.hw.Get()
	if err != nil {
		return lineOut{}, failed("line "+l.name, err)
	}
	out := lineOut{Line: l.name, Pin: *l.cfg.Pin, Direction: l.cfg.Direction, Drive: l.cfg.Drive, Pull: l.cfg.Pull,
		Active: l.cfg.Active, Idle: l.cfg.Idle, State: state(active), Level: "low"}
	if out.Pull == "" {
		out.Pull = "none"
	}
	if active == (l.cfg.Active == "high") {
		out.Level = "high"
	}
	if l.output() {
		out.Set = state(l.set)
	}
	return out, nil
}

func (d *Driver) read(_ context.Context, _ *core.Call, in lineIn) (readOut, error) {
	next := d.log.position()
	err := d.enter()
	defer d.mu.Unlock()
	if err != nil {
		return readOut{}, err
	}
	l, err := d.find(in.Line)
	if err != nil {
		return readOut{}, err
	}
	out, err := l.look()
	return readOut{out, next}, err
}

func (d *Driver) set(_ context.Context, _ *core.Call, in setIn) (setOut, error) {
	lines, done, err := d.take(in.Line)
	if err != nil {
		return setOut{}, err
	}
	defer done()
	next := d.log.position()
	at, err := d.change(lines[in.Line], in.State == "active")
	if err != nil {
		return setOut{}, err
	}
	return setOut{Line: in.Line, State: in.State, SetAt: d.coreTime(at), Next: next}, nil
}

// change sets a line that this operation has taken, and says when.
func (d *Driver) change(l *line, active bool) (time.Time, error) {
	err := l.hw.Set(active)
	at := time.Now()
	if err != nil {
		if _, gone := d.connected(); gone != nil {
			return at, gone // the line was closed because the board is
		}
		return at, failed("line "+l.name, err)
	}
	d.mu.Lock()
	l.set = active
	d.mu.Unlock()
	return at, nil
}

func (d *Driver) coreTime(at time.Time) core.Time {
	return core.Time{Time: d.core.Now().Add(-time.Since(at))}
}

func (d *Driver) press(ctx context.Context, _ *core.Call, in pressIn) (pressOut, error) {
	if in.MS < 1 || in.MS > int(maxTime.Milliseconds()) {
		return pressOut{}, core.BadInput("ms is not between 1 and %d.", maxTime.Milliseconds())
	}
	lines, done, err := d.take(in.Line)
	if err != nil {
		return pressOut{}, err
	}
	defer done()
	d.mu.Lock()
	pressed := lines[in.Line].set
	d.mu.Unlock()
	if pressed {
		return pressOut{}, core.Refuse("line_active", false, "Line %s is active already, so pressing it would change nothing. Set it inactive first.", in.Line)
	}
	next := d.log.position()
	steps, err := d.play(ctx, lines, []stepIn{{in.Line, "active", in.MS}, {in.Line, "inactive", 0}})
	if err != nil {
		return pressOut{}, err
	}
	return pressOut{Line: in.Line, RequestedMS: in.MS, ActualMS: steps[0].ActualMS, SetAt: steps[0].SetAt, Next: next}, nil
}

func (d *Driver) sequence(ctx context.Context, _ *core.Call, in sequenceIn) (sequenceOut, error) {
	if len(in.Steps) == 0 || len(in.Steps) > maxSteps {
		return sequenceOut{}, core.BadInput("A sequence has 1 to %d steps.", maxSteps)
	}
	var names []string
	left := int(maxTime.Milliseconds())
	for i, s := range in.Steps {
		if s.MS < 0 || s.MS > left {
			return sequenceOut{}, core.BadInput("Step %d: ms is negative, or the steps take more than %d ms together.", i+1, maxTime.Milliseconds())
		}
		left -= s.MS
		names = append(names, s.Line)
	}
	lines, done, err := d.take(names...)
	if err != nil {
		return sequenceOut{}, err
	}
	defer done()
	next := d.log.position()
	steps, err := d.play(ctx, lines, in.Steps)
	return sequenceOut{Steps: steps, Next: next}, err
}

// play sets lines at their times. When it is stopped, because the run ended or the client went away, or when a line
// fails, the lines go to their idle state.
func (d *Driver) play(ctx context.Context, lines map[string]*line, steps []stepIn) (out []stepOut, err error) {
	// A slow disk must not delay a step or the way back to idle, so the timeline is written by the side. There is room for
	// every event.
	type event struct {
		typ  string
		data map[string]any
	}
	events := make(chan event, len(steps)+len(lines))
	written := make(chan struct{})
	go func() {
		defer close(written)
		for e := range events {
			d.core.Event("gpio", e.typ, e.data)
		}
	}()
	defer func() {
		if err != nil {
			for _, l := range lines {
				if at, failed := d.change(l, l.idle()); failed != nil {
					events <- event{"idle_failed", map[string]any{"line": l.name, "why": failed.Error()}}
				} else {
					events <- event{"set", map[string]any{"line": l.name, "state": state(l.idle()), "set_at": d.coreTime(at), "why": "interrupted"}}
				}
			}
		}
		close(events)
		<-written
	}()

	var before time.Time // of the last step
	for i, s := range steps {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		at, err := d.change(lines[s.Line], s.State == "active")
		if err != nil {
			return nil, err
		}
		if i > 0 {
			out[i-1].ActualMS = ms(at.Sub(before))
		}
		before = at
		step := stepOut{Line: s.Line, State: s.State, RequestedMS: s.MS, SetAt: d.coreTime(at)}
		events <- event{"set", map[string]any{"line": s.Line, "state": s.State, "set_at": step.SetAt}}
		out = append(out, step)
		if s.MS > 0 {
			timer := time.NewTimer(time.Until(at.Add(time.Duration(s.MS) * time.Millisecond)))
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		out[i].ActualMS = ms(time.Since(at))
	}
	return out, nil
}

func ms(t time.Duration) float64 { return math.Round(float64(t.Microseconds())/10) / 100 }

func (d *Driver) wait(ctx context.Context, call *core.Call, in waitIn) (waitOut, error) {
	limit := time.Duration(in.TimeoutMS) * time.Millisecond
	switch {
	case in.TimeoutMS == 0:
		limit = 10 * time.Second
	case limit < 0 || limit > maxTime:
		return waitOut{}, core.BadInput("timeout_ms is not between 1 and %d.", maxTime.Milliseconds())
	}
	if in.From != nil && *in.From < 0 {
		return waitOut{}, core.BadInput("from must not be negative.")
	}
	now := func() (*line, string, error) {
		err := d.enter()
		defer d.mu.Unlock()
		if err != nil {
			return nil, "", err
		}
		l, err := d.find(in.Line)
		if err != nil {
			return nil, "", err
		}
		if l.output() {
			return nil, "", core.Refuse("line_is_output", false, "Line %s is an output: the jig sets it, so there is no edge of the board to wait for.", in.Line)
		}
		out, err := l.look()
		return l, out.State, err
	}
	watched, _, err := now()
	if err != nil {
		return waitOut{}, err
	}
	who := reader{call.Client, call.RunID, in.Line}
	start, want := d.log.from(who), in.Edge
	if in.From != nil {
		if start = *in.From; start > d.log.position() {
			return waitOut{}, core.BadInput("from is %d, but the next edge is number %d: the numbers start again when the jig's service does.", start, d.log.position())
		}
	}
	if want == "any" {
		want = ""
	}
	end := time.NewTimer(limit)
	defer end.Stop()
	seq := start
	for over := false; ; {
		e, next, wake := d.log.find(in.Line, want, seq)
		if e != nil || over {
			l, s, err := now()
			switch {
			case err != nil:
				return waitOut{}, err
			case l != watched:
				return waitOut{}, d.changed(in.Line)
			case e == nil && d.log.missed(in.Line, start):
				d.log.moveTo(who, next)
				return waitOut{}, core.Fail("edges_lost", "Edges of line %s since number %d are lost: they came too fast, are too old, or are from before the board was "+
					"plugged in. So the jig cannot say that there was none. The next one is number %d.", in.Line, start, next)
			case e != nil:
				d.log.moveTo(who, next)
			}
			return waitOut{Seen: e != nil, Edge: e, State: s, Next: next}, nil
		}
		seq = next
		select {
		case <-ctx.Done():
			return waitOut{}, ctx.Err()
		case <-end.C:
			over = true
		case <-wake:
		case <-time.After(200 * time.Millisecond): // to notice a board that is gone
			d.mu.Lock()
			same := d.lines[in.Line] == watched
			d.mu.Unlock()
			if !same {
				if _, _, err := now(); err != nil {
					return waitOut{}, err
				}
				return waitOut{}, d.changed(in.Line)
			}
		}
	}
}

func (*Driver) changed(line string) error {
	return core.Fail("board_changed", "The board was unplugged or swapped while the jig waited for an edge on line %s.", line)
}

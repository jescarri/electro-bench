package gpio_test

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/gpio"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

const (
	button = 17 // open-drain, active low, idle inactive
	sensor = 27 // push-pull, active high, idle inactive
	status = 22 // input, active high
)

func refused(t *testing.T, r jigtest.Reply, httpStatus int, code string) {
	t.Helper()
	if r.OK || r.Status != httpStatus || r.Error.Code != code {
		t.Errorf("want %d %s, got %d %s", httpStatus, code, r.Status, r.Body)
	}
}

func TestOnlyTheBenchConfigsLinesCanBeUsed(t *testing.T) {
	j := start(t, newPins(), core.Options{}).Take()
	for op, in := range map[string]string{
		"set": `{"line":"%","state":"active"}`, "press": `{"line":"%","ms":20}`, "read": `{"line":"%"}`,
		"wait": `{"line":"%","timeout_ms":1}`, "sequence": `{"steps":[{"line":"sensor","state":"active","ms":0},{"line":"%","state":"active","ms":20}]}`,
	} {
		for _, name := range []string{"17", "GPIO17", "led", "relay"} { // relay is a line of another board
			refused(t, j.Op("gpio."+op, strings.ReplaceAll(in, "%", name)), 404, "unknown_line")
		}
	}
}

type level struct{ State, Level, Set string }

func TestLinesAreSetAndReadByTheirConfig(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	p.boardSets(button, "high") // the board's pull-up
	for _, c := range []struct {
		line, state, pin, level string
		at                      int
	}{
		{"button", "active", "low", "low", button},
		{"button", "inactive", "released", "high", button}, // open-drain: never driven high
		{"sensor", "active", "high", "high", sensor},
		{"sensor", "inactive", "low", "low", sensor},
	} {
		j.Observe("gpio.set", fmt.Sprintf(`{"line":%q,"state":%q}`, c.line, c.state), nil)
		if got := p.at(c.at); got != c.pin {
			t.Errorf("%s %s: the pin is %s, want %s", c.line, c.state, got, c.pin)
		}
		var now level
		j.Observe("gpio.read", `{"line":"`+c.line+`"}`, &now)
		if now != (level{c.state, c.level, c.state}) {
			t.Errorf("%s %s reads as %+v", c.line, c.state, now)
		}
	}
	// What is on the wire counts, not what the jig set: here something else holds the button down.
	p.boardSets(button, "low")
	var now level
	j.Observe("gpio.read", `{"line":"button"}`, &now)
	if now != (level{"active", "low", "inactive"}) {
		t.Errorf("held by the board: %+v", now)
	}
	for _, c := range p.changes(button) {
		if c.state == "high" {
			t.Error("the open-drain line was driven high")
		}
	}
}

func TestAnInputIsNeverSet(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	refused(t, j.Op("gpio.set", `{"line":"status","state":"active"}`), 409, "line_is_input")
	refused(t, j.Op("gpio.press", `{"line":"status","ms":20}`), 409, "line_is_input")
	refused(t, j.Op("gpio.sequence", `{"steps":[{"line":"sensor","state":"active","ms":20},{"line":"status","state":"active","ms":20}]}`), 409, "line_is_input")
	refused(t, j.Op("gpio.wait", `{"line":"sensor"}`), 409, "line_is_output")
	for _, c := range append(p.changes(status), p.changes(sensor)...) {
		if c.pin == status && c.state != "released" || c.state == "high" {
			t.Errorf("a refused operation changed pin %d to %s", c.pin, c.state)
		}
	}
}

type pressed struct {
	RequestedMS int     `json:"requested_ms"`
	ActualMS    float64 `json:"actual_ms"`
	Next        int
}

func TestAPressLastsAsLongAsAskedAndReportsTheRealTime(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	for _, ms := range []int{20, 75} {
		before := len(p.changes(button))
		var out pressed
		j.Observe("gpio.press", fmt.Sprintf(`{"line":"button","ms":%d}`, ms), &out)
		c := p.changes(button)[before:]
		if len(c) != 2 || c[0].state != "low" || c[1].state != "released" {
			t.Fatalf("the pin went %+v", c)
		}
		real := float64(c[1].at.Sub(c[0].at).Microseconds()) / 1000
		if real < float64(ms)-1 || math.Abs(real-out.ActualMS) > 3 || out.RequestedMS != ms {
			t.Errorf("asked for %d ms: the pin was low for %.2f ms, reported %+v", ms, real, out)
		}
	}
	j.Observe("gpio.set", `{"line":"button","state":"active"}`, nil)
	refused(t, j.Op("gpio.press", `{"line":"button","ms":20}`), 409, "line_active")
	for _, in := range []string{`{"line":"button","ms":0}`, `{"line":"button","ms":600001}`} {
		refused(t, j.Op("gpio.press", in), 400, "invalid_input")
	}
}

func TestASequencePlaysItsStepsInTime(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	from := len(p.changes(sensor))
	var out struct {
		Steps []struct {
			Line, State string
			ActualMS    float64 `json:"actual_ms"`
		}
	}
	j.Observe("gpio.sequence", `{"steps":[{"line":"sensor","state":"active","ms":0},{"line":"button","state":"active","ms":30},
		{"line":"sensor","state":"inactive","ms":50},{"line":"sensor","state":"active","ms":20}]}`, &out)
	s := p.changes(sensor)[from:]
	if len(s) != 3 || s[0].state != "high" || s[1].state != "low" || s[2].state != "high" {
		t.Fatalf("the sensor went %+v", s)
	}
	if a, b := s[1].at.Sub(s[0].at), s[2].at.Sub(s[1].at); a < 29*time.Millisecond || b < 49*time.Millisecond {
		t.Errorf("the steps took %v and %v", a, b)
	}
	if len(out.Steps) != 4 || out.Steps[2].ActualMS < 49 || out.Steps[3].ActualMS < 19 {
		t.Errorf("reported %+v", out.Steps)
	}
	if p.at(sensor) != "high" || p.at(button) != "low" {
		t.Error("the lines do not keep their last state")
	}
	refused(t, j.Op("gpio.sequence", `{"steps":[]}`), 400, "invalid_input")
	refused(t, j.Op("gpio.sequence", `{"steps":[{"line":"sensor","state":"active","ms":400000},{"line":"sensor","state":"inactive","ms":400000}]}`), 400, "invalid_input")
}

func TestALineIsUsedByOneOperationAtATime(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	done := make(chan jigtest.Reply)
	go func() { done <- j.Op("gpio.press", `{"line":"button","ms":400}`) }()
	jigtest.Eventually(t, "the button is pressed", func() bool { return p.at(button) == "low" })
	refused(t, j.Op("gpio.set", `{"line":"button","state":"inactive"}`), 409, "line_busy")
	j.Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil)
	if r := <-done; !r.OK {
		t.Error(r.Body)
	}
	j.Observe("gpio.set", `{"line":"button","state":"active"}`, nil)
}

type waited struct {
	Seen  bool
	State string
	Next  int
	Edge  *struct {
		Line, State string
		Seq         int
	}
}

func TestWaitingForAnEdge(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	var w waited
	j.Observe("gpio.wait", `{"line":"status","timeout_ms":20}`, &w)
	if w.Seen || w.State != "inactive" {
		t.Errorf("without an edge: %+v", w)
	}
	// An edge between the cause and the wait is not missed.
	var press pressed
	j.Observe("gpio.press", `{"line":"button","ms":20}`, &press)
	p.boardSets(status, "high")
	p.boardSets(status, "low")
	j.Observe("gpio.wait", fmt.Sprintf(`{"line":"status","edge":"inactive","from":%d}`, press.Next), &w)
	if !w.Seen || w.Edge.State != "inactive" || w.Edge.Seq != press.Next+1 {
		t.Errorf("after the press: %+v", w)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		p.boardSets(status, "high")
	}()
	w = waited{}
	j.Observe("gpio.wait", `{"line":"status"}`, &w)
	if !w.Seen || w.Edge.State != "active" || w.State != "active" {
		t.Errorf("a later edge: %+v", w)
	}
	if r := j.Op("run.timeline", `{}`); strings.Count(r.Body, `"type":"edge"`) != 3 {
		t.Errorf("not every edge is on the timeline: %s", r.Body)
	}
	// A new run does not see the last one's edges.
	j.Observe("hold.release", "", nil)
	j.Run = ""
	j = j.Take()
	w = waited{}
	j.Observe("gpio.wait", `{"line":"status","timeout_ms":1}`, &w)
	if w.Seen {
		t.Errorf("an edge of an earlier run: %+v", w)
	}
}

func TestAFastSignalDoesNotFillTheTimeline(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	for i := range 2000 {
		p.boardSets(status, []string{"high", "low"}[i%2])
	}
	j.Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil)
	r := j.Op("run.timeline", `{"limit":1000}`)
	if n := strings.Count(r.Body, `"type":"edge"`); n < 100 || n > 900 || !strings.Contains(r.Body, `"type":"edges_skipped"`) {
		t.Errorf("%d edges on the timeline: %.300s", n, r.Body)
	}
}

// The Pi keeps an output's level when its program dies, so a new service finds the pins as the last one left them.
func TestTheSafeStateSetsEveryLineToIdle(t *testing.T) {
	p := newPins()
	p.state = map[int]string{button: "low", sensor: "high"} // killed during a press
	s := start(t, p, core.Options{})
	idle := func(when string) {
		t.Helper()
		if p.at(button) != "released" || p.at(sensor) != "low" || p.at(status) != "released" {
			t.Errorf("%s: button %s, sensor %s, status %s", when, p.at(button), p.at(sensor), p.at(status))
		}
	}
	activate := func(j *jigtest.Jig) {
		j.Observe("gpio.set", `{"line":"button","state":"active"}`, nil)
		j.Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil)
	}
	idle("service start")
	j := s.Take()
	activate(j)
	j.Observe("hold.release", "", nil)
	idle("run end")
	activate(s.Take())
	s.Stop()
	idle("service stop")
}

func TestAPressOrSequenceStopsWhenTheRunEnds(t *testing.T) {
	for _, op := range []string{`press {"line":"button","ms":60000}`, `sequence {"steps":[{"line":"button","state":"active","ms":60000},{"line":"sensor","state":"active","ms":0}]}`} {
		p := newPins()
		j := start(t, p, core.Options{}).Take()
		name, in, _ := strings.Cut(op, " ")
		done := make(chan jigtest.Reply)
		go func() { done <- j.Op("gpio."+name, in) }()
		jigtest.Eventually(t, "the button is pressed", func() bool { return p.at(button) == "low" })
		began := time.Now()
		j.Observe("hold.release", "", nil)
		refused(t, <-done, 409, "run_ended")
		if p.at(button) != "released" || p.at(sensor) != "low" || time.Since(began) > 5*time.Second {
			t.Errorf("%s: button %s, sensor %s, after %v", name, p.at(button), p.at(sensor), time.Since(began))
		}
		for _, c := range p.changes(sensor) {
			if c.state == "high" {
				t.Error("a step after the end of the run was played")
			}
		}
	}
}

// Nobody would release the button of a client that is gone, and its run may go on for a while.
func TestAPressStopsWhenItsClientGoesAway(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	ctx, leave := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.URL+"/v1/ops/gpio.press", strings.NewReader(`{"line":"button","ms":60000}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+j.Token)
	req.Header.Set("Jig-Run", j.Run)
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	jigtest.Eventually(t, "the button is pressed", func() bool { return p.at(button) == "low" })
	leave()
	jigtest.Eventually(t, "the button is released", func() bool { return p.at(button) == "released" })
	jigtest.Eventually(t, "the release is on the timeline", func() bool {
		return strings.Contains(j.Op("run.timeline", `{"limit":1000}`).Body, `"state":"inactive"`)
	})
	j.Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil) // the run goes on
}

func TestTheConnectedBoardsLinesCount(t *testing.T) {
	p := newPins()
	s := start(t, p, core.Options{})
	s.board.connect("")
	refused(t, s.Op("gpio.read", `{"line":"button"}`), 503, "board_not_connected")
	j := s.Take()
	if p.at(sensor) != "released" || p.at(button) != "released" {
		t.Errorf("no board, but button is %s and sensor %s", p.at(button), p.at(sensor))
	}
	s.board.connect("bare") // same pin, other wiring: push-pull, active low and idle active
	j.Observe("gpio.read", `{"line":"relay"}`, nil)
	if p.at(button) != "low" {
		t.Errorf("relay idles %s, want low", p.at(button))
	}
	refused(t, j.Op("gpio.read", `{"line":"button"}`), 404, "unknown_line")
	if r := j.Op("health", ""); !strings.Contains(r.Body, `{"name":"gpio","usable":true,"detail":{"board":"bare","lines":["relay"]}}`) {
		t.Error(r.Body)
	}
	s.board.connect("unwired")
	if r := j.Op("health", ""); !strings.Contains(r.Body, `no gpio lines for board unwired`) {
		t.Error(r.Body)
	}
}

// Nobody uses a line in this test after the board is gone: the driver has to notice by itself.
func TestPinsAreReleasedWhenTheBoardGoes(t *testing.T) {
	p := newPins()
	s := start(t, p, core.Options{})
	j := s.Take()
	for _, next := range []string{"", "unwired", "bare"} {
		s.board.connect("mini")
		j.Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil)
		if p.at(sensor) != "high" {
			t.Fatalf("the sensor is %s", p.at(sensor))
		}
		s.board.connect(next)
		jigtest.Eventually(t, "the sensor is released for board "+next, func() bool { return p.at(sensor) == "released" })
	}
	s.board.connect("mini")
	jigtest.Eventually(t, "the sensor is idle again", func() bool { return p.at(sensor) == "low" })
	if r := j.Op("gpio.read", `{"line":"sensor"}`); !strings.Contains(r.Body, `"set":"inactive"`) {
		t.Error(r.Body)
	}
}

func TestAFlashLeavesTheLinesAlone(t *testing.T) {
	p := newPins()
	s := start(t, p, core.Options{})
	j := s.Take()
	j.Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil)
	before := len(p.changes(sensor))
	s.board.flashing(true)
	time.Sleep(1200 * time.Millisecond) // longer than the driver takes to notice a board that is gone
	s.board.flashing(false)
	time.Sleep(600 * time.Millisecond)
	if after := p.changes(sensor); len(after) != before {
		t.Errorf("the sensor changed during a flash: %+v", after[before:])
	}
}

func TestAPressOnABoardThatGoesSaysSo(t *testing.T) {
	p := newPins()
	s := start(t, p, core.Options{})
	j := s.Take()
	go func() {
		for p.at(button) != "low" {
			time.Sleep(time.Millisecond)
		}
		s.board.connect("")
	}()
	refused(t, j.Op("gpio.press", `{"line":"button","ms":1500}`), 503, "board_not_connected")
	if p.at(button) != "released" {
		t.Errorf("the button is %s", p.at(button))
	}
}

// The board is still there, so its lines go idle and are not left floating.
func TestTheSafeStateIsIdleWhenThePortFails(t *testing.T) {
	p := newPins()
	s := start(t, p, core.Options{})
	j := s.Take()
	j.Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil)
	s.board.portFails("mini")
	j.Observe("hold.release", "", nil)
	if p.at(sensor) != "low" {
		t.Errorf("the sensor is %s", p.at(sensor))
	}
}

func TestPinsAreReleasedForAnotherBoardWhosePortFails(t *testing.T) {
	p := newPins()
	s := start(t, p, core.Options{})
	s.Take().Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil)
	s.board.portFails("unwired")
	jigtest.Eventually(t, "the sensor is released", func() bool { return p.at(sensor) == "released" })
}

func TestAnotherBoardsPinDoesNotStopThisBoardsLines(t *testing.T) {
	p := newPins()
	p.taken = 5
	p.state = map[int]string{sensor: "high"} // killed while it was active
	j := start(t, p, core.Options{}).Take()
	if p.at(sensor) != "low" {
		t.Errorf("the sensor is %s", p.at(sensor))
	}
	j.Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil)
	if r := j.Op("health", ""); !strings.Contains(r.Body, "line fan of board taken") {
		t.Errorf("health does not name the pin: %s", r.Body)
	}
}

func TestAWaitThatMissedEdgesSaysSo(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	wait := func(from int) jigtest.Reply {
		return j.Op("gpio.wait", fmt.Sprintf(`{"line":"status","edge":"active","timeout_ms":20,"from":%d}`, from))
	}
	p.raw(status, gpio.Edge{Active: false, Lost: 3}) // seq 0, after edges that the kernel dropped
	refused(t, wait(0), 503, "edges_lost")
	if r := wait(1); !r.OK {
		t.Errorf("nothing was lost after seq 0: %s", r.Body)
	}
	p.raw(status, gpio.Edge{Active: true})
	for range 11_500 {
		p.raw(status, gpio.Edge{Active: false})
	}
	refused(t, wait(1), 503, "edges_lost") // the active edge is no longer kept
	refused(t, wait(1_000_000), 400, "invalid_input")
}

func TestLostEdgesDoNotFillTheTimeline(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	for i := range 300 {
		p.raw(status, gpio.Edge{Active: i%2 == 0, Lost: 5})
	}
	j.Observe("gpio.read", `{"line":"status"}`, nil)
	if r := j.Op("run.timeline", `{"limit":1000}`); strings.Count(r.Body, `"type":"edges_lost"`) > 10 {
		t.Errorf("%d events for lost edges", strings.Count(r.Body, `"type":"edges_lost"`))
	}
}

func TestAnotherClientsWaitDoesNotMoveOurs(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	p.boardSets(status, "high")
	onlooker := *j
	onlooker.Run = ""
	var w waited
	onlooker.Observe("gpio.wait", `{"line":"status","timeout_ms":20}`, &w)
	w = waited{}
	j.Observe("gpio.wait", `{"line":"status","timeout_ms":20}`, &w)
	if !w.Seen {
		t.Error("the holder missed the edge that the onlooker saw")
	}
}

func TestEdgesOfABoardThatWasUnpluggedDoNotCount(t *testing.T) {
	p := newPins()
	s := start(t, p, core.Options{})
	j := s.Take()
	p.boardSets(status, "high")
	s.board.connect("")
	refused(t, j.Op("gpio.read", `{"line":"status"}`), 503, "board_not_connected")
	s.board.connect("mini")
	var w waited
	j.Observe("gpio.wait", `{"line":"status","timeout_ms":20}`, &w)
	if w.Seen {
		t.Errorf("an edge from before: %+v", w)
	}
	refused(t, j.Op("gpio.wait", `{"line":"status","timeout_ms":20,"from":0}`), 503, "edges_lost")
}

func TestAWaitEndsWhenTheBoardGoes(t *testing.T) {
	for _, back := range []bool{false, true} {
		p := newPins()
		s := start(t, p, core.Options{})
		j := s.Take()
		go func() {
			time.Sleep(100 * time.Millisecond)
			s.board.connect("")
			if back {
				_ = s.Op("gpio.status", "") // the driver sees it gone
				s.board.connect("mini")
			}
		}()
		began := time.Now()
		want := map[bool]string{false: "board_not_connected", true: "board_changed"}[back]
		refused(t, j.Op("gpio.wait", `{"line":"status","timeout_ms":8000}`), 503, want)
		if took := time.Since(began); took > 3*time.Second {
			t.Errorf("the wait went on for %v", took)
		}
	}
}

// The board driver answers late while it opens the port. That must not make a step longer.
func TestStepsAreOnTimeWhileThePortOpens(t *testing.T) {
	p := newPins()
	s := start(t, p, core.Options{})
	j := s.Take()
	s.board.takes(150 * time.Millisecond)
	steps := strings.Repeat(`{"line":"sensor","state":"active","ms":20},{"line":"sensor","state":"inactive","ms":20},`, 30)
	var out struct {
		Steps []struct {
			ActualMS float64 `json:"actual_ms"`
		}
	}
	j.Observe("gpio.sequence", `{"steps":[`+strings.TrimSuffix(steps, ",")+`]}`, &out)
	for i, s := range out.Steps {
		if s.ActualMS > 50 {
			t.Errorf("step %d of 20 ms took %.1f ms", i+1, s.ActualMS)
		}
	}
}

func TestAFailureOfThePiIsAJigError(t *testing.T) {
	p := newPins()
	j := start(t, p, core.Options{}).Take()
	p.mu.Lock()
	p.broken = true
	p.mu.Unlock()
	for op, in := range map[string]string{"read": `{"line":"status"}`, "set": `{"line":"sensor","state":"active"}`, "press": `{"line":"button","ms":20}`} {
		refused(t, j.Op("gpio."+op, in), 503, "gpio_failed")
	}
}

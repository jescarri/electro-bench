//go:build pi

package pi

import (
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/warthog618/go-gpiocdev"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/board"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// wires is the wiring of the plan: the Pi's BCM pins, and the ESP32's.
var wires = []struct{ pi, esp int }{{17, 25}, {27, 26}, {22, 27}}

// tell sends the test firmware a command that it answers at once.
func tell(t *testing.T, j *jigtest.Jig, command, pattern string) []string {
	t.Helper()
	return ask(t, j, command, pattern, 3*time.Second)
}

// background sends a request whose answer does not matter: the service or the run ends under it.
func background(j *jigtest.Jig, op, input string) {
	req, err := http.NewRequest(http.MethodPost, j.URL+"/v1/ops/"+op, strings.NewReader(input))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+j.Token)
	req.Header.Set("Jig-Run", j.Run)
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
}

// The wiring is checked before the jig drives a pin: both sides are inputs, and only the Pi's weak pull resistors set a
// level. The jig's service is stopped meanwhile, because it holds the pins; its board driver runs in this test.
func TestTheWiring(t *testing.T) {
	s := connect(t)
	func() {
		h := s.Take()
		defer h.Op("hold.release", "") // also when the flash fails
		testfw(t, h, "gpio-read")
	}()
	command(t, "systemctl", "stop", "jigd")
	defer restart(t, s)
	bench, err := benchconfig.Load("/etc/jig/bench.yaml")
	if err != nil {
		t.Fatal(err)
	}
	own := jigtest.Start(t, core.Options{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}, board.New(board.Options{Boards: bench.Boards}))
	defer own.Stop()
	j := own.Take()
	// The board starts afresh, so that the first command does not fall into the opening of the port.
	var boot struct{ Position int64 }
	j.Observe("board.reset", "", &boot)
	var up waited
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"testfw ready","from":%d}`, boot.Position), &up)
	if !up.Matched {
		t.Fatal("the test firmware does not start")
	}
	for _, w := range wires {
		tell(t, j, fmt.Sprintf("gpio-pull %d none", w.esp), "gpio pull")
	}
	lines := make([]*gpiocdev.Line, len(wires))
	for i, w := range wires {
		l, err := gpiocdev.RequestLine("gpiochip0", w.pi, gpiocdev.AsInput, gpiocdev.WithPullDown)
		if err != nil {
			t.Fatalf("GPIO%d: %v", w.pi, err)
		}
		defer func() { _ = l.Reconfigure(gpiocdev.WithBiasDisabled); _ = l.Close() }()
		lines[i] = l
	}
	// One pin up and the others down, then the other way round: only the right wires give all six pictures.
	for i := range wires {
		for _, up := range []bool{true, false} {
			want := "gpio"
			for k, l := range lines {
				bias := gpiocdev.LineConfigOption(gpiocdev.WithPullDown)
				level := 0
				if (k == i) == up {
					bias, level = gpiocdev.WithPullUp, 1
				}
				if err := l.Reconfigure(bias); err != nil {
					t.Fatal(err)
				}
				want += fmt.Sprintf(" %d=%d", wires[k].esp, level)
			}
			time.Sleep(20 * time.Millisecond)
			if got := tell(t, j, "gpio-read", `(gpio 25=\d 26=\d 27=\d)`)[0]; got != want {
				t.Errorf("GPIO%d alone up=%v: the board reads %q, want %q. Check the wires against docs/bench-guide.md.", wires[i].pi, up, got, want)
			}
		}
	}
}

// wired returns a client that holds the jig, with the test firmware running and the button's pull-up on.
func wired(t *testing.T) *jigtest.Jig {
	t.Helper()
	s := connect(t)
	var st struct{ Lines []struct{ Line string } }
	s.Observe("gpio.status", "", &st)
	if len(st.Lines) != 3 {
		t.Skipf("the bench config has not the three gpio lines of docs/bench-guide.md, but %+v", st.Lines)
	}
	j := s.Take()
	t.Cleanup(func() {
		if r := j.Op("hold.release", ""); !r.OK && r.Error.Code != "run_ended" {
			t.Errorf("release: %s", r.Body)
		}
	})
	testfw(t, j, "gpio-read")
	tell(t, j, "gpio-pull 25 up", "gpio pull 25 up")
	return j
}

func TestTheBoardSeesTheJigsLines(t *testing.T) {
	j := wired(t)
	set := func(line, state string) {
		t.Helper()
		j.Observe("gpio.set", fmt.Sprintf(`{"line":%q,"state":%q}`, line, state), nil)
	}
	tell(t, j, "gpio-read", "gpio 25=1 26=0")
	set("button", "active")
	set("sensor", "active")
	tell(t, j, "gpio-read", "gpio 25=0 26=1")
	// Released is not high: with a pull-down on the board the released button reads low.
	set("button", "inactive")
	tell(t, j, "gpio-pull 25 down", "gpio pull 25 down")
	tell(t, j, "gpio-read", "gpio 25=0 26=1")
	tell(t, j, "gpio-pull 25 up", "gpio pull 25 up")
	set("sensor", "inactive")
	tell(t, j, "gpio-read", "gpio 25=1 26=0")
	if r := j.Op("gpio.set", `{"line":"status","state":"active"}`); r.Error.Code != "line_is_input" {
		t.Errorf("setting an input: %s", r.Body)
	}
}

func TestTheJigSeesTheBoardsEdges(t *testing.T) {
	j := wired(t)
	tell(t, j, "gpio-drive low", "gpio drive low")
	for i := range 10 {
		var now struct {
			Next  int
			State string
		}
		j.Observe("gpio.read", `{"line":"status"}`, &now)
		to, want := "high", "active"
		if i%2 == 1 {
			to, want = "low", "inactive"
		}
		if now.State == want {
			t.Fatalf("round %d: status is %s already", i, want)
		}
		tell(t, j, "gpio-drive "+to, "gpio drive "+to)
		var w struct {
			Seen  bool
			State string
		}
		j.Observe("gpio.wait", fmt.Sprintf(`{"line":"status","edge":%q,"from":%d,"timeout_ms":2000}`, want, now.Next), &w)
		if !w.Seen || w.State != want {
			t.Errorf("the board drove %s: %+v", to, w)
		}
	}
}

// N2: presses of 20 ms or more are within 10 ms of the request, measured by the board's own clock too.
func TestHundredPressesAreOnTime(t *testing.T) {
	j := wired(t)
	tell(t, j, "gpio-watch on", "gpio watch on")
	var worstJig, worstBoard float64
	for i := range 100 {
		ms := []int{20, 35, 50, 100}[i%4]
		var at status
		j.Observe("board.status", "", &at)
		var p struct {
			ActualMS float64 `json:"actual_ms"`
		}
		j.Observe("gpio.press", fmt.Sprintf(`{"line":"button","ms":%d}`, ms), &p)
		var w struct {
			Matched bool
			Groups  []string
		}
		j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"25 to 0 after \\d+ us\\s+gpio edge 25 to 1 after (\\d+) us","from":%d,"timeout_ms":3000}`, at.Position), &w)
		if !w.Matched {
			t.Fatalf("press %d of %d ms: the board did not see one clean press", i+1, ms)
		}
		var us float64
		_, _ = fmt.Sscanf(w.Groups[0], "%f", &us)
		jig, seen := p.ActualMS-float64(ms), us/1000-float64(ms)
		worstJig, worstBoard = math.Max(worstJig, math.Abs(jig)), math.Max(worstBoard, math.Abs(seen))
		if math.Abs(jig) > 10 || math.Abs(seen) > 10 {
			t.Errorf("press %d of %d ms: %.2f ms by the jig, %.2f ms by the board", i+1, ms, p.ActualMS, us/1000)
		}
	}
	t.Logf("100 presses: at most %.2f ms off by the jig's clock, %.2f ms by the board's", worstJig, worstBoard)
	tell(t, j, "gpio-watch off", "gpio watch off")
}

// N2 for the steps of a sequence. The board measures how long each level lasted.
func TestTheStepsOfASequenceAreOnTime(t *testing.T) {
	j := wired(t)
	tell(t, j, "gpio-watch on", "gpio watch on")
	want := []int{20, 35, 50, 20, 100, 20, 75, 20}
	var steps []string
	for i, ms := range want {
		steps = append(steps, fmt.Sprintf(`{"line":"sensor","state":%q,"ms":%d}`, []string{"active", "inactive"}[i%2], ms))
	}
	var worstJig, worstBoard float64
	for range 5 {
		var at status
		j.Observe("board.status", "", &at)
		var out struct {
			Steps []struct {
				ActualMS float64 `json:"actual_ms"`
			}
		}
		j.Observe("gpio.sequence", `{"steps":[`+strings.Join(steps, ",")+`,{"line":"sensor","state":"active","ms":0},{"line":"sensor","state":"inactive","ms":0}]}`, &out)
		pattern := "26 to 1 after \\\\d+ us" + strings.Repeat("\\\\s+gpio edge 26 to \\\\d after (\\\\d+) us", len(want))
		var w struct {
			Matched bool
			Groups  []string
		}
		j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"%s","from":%d,"timeout_ms":3000}`, pattern, at.Position), &w)
		if !w.Matched {
			t.Fatal("the board did not see the whole sequence")
		}
		for i, ms := range want {
			var us float64
			_, _ = fmt.Sscanf(w.Groups[i], "%f", &us)
			jig, seen := math.Abs(out.Steps[i].ActualMS-float64(ms)), math.Abs(us/1000-float64(ms))
			worstJig, worstBoard = math.Max(worstJig, jig), math.Max(worstBoard, seen)
			if jig > 10 || seen > 10 {
				t.Errorf("step %d of %d ms: %.2f ms by the jig, %.2f ms by the board", i+1, ms, out.Steps[i].ActualMS, us/1000)
			}
		}
	}
	t.Logf("40 steps: at most %.2f ms off by the jig's clock, %.2f ms by the board's", worstJig, worstBoard)
	tell(t, j, "gpio-watch off", "gpio watch off")
}

func TestAKilledServiceComesBackWithIdleLines(t *testing.T) {
	j := wired(t)
	j.Observe("gpio.set", `{"line":"sensor","state":"active"}`, nil)
	background(j, "gpio.press", `{"line":"button","ms":60000}`)
	time.Sleep(500 * time.Millisecond)
	tell(t, j, "gpio-read", "gpio 25=0 26=1")
	command(t, "systemctl", "kill", "--signal=KILL", "jigd")
	time.Sleep(200 * time.Millisecond)
	ready(t, j)
	after := connect(t).Take()
	defer after.Observe("hold.release", "", nil)
	tell(t, after, "gpio-read", "gpio 25=1 26=0")
}

func TestAPressStopsWithTheRun(t *testing.T) {
	j := wired(t)
	background(j, "gpio.press", `{"line":"button","ms":60000}`)
	time.Sleep(500 * time.Millisecond)
	tell(t, j, "gpio-read", "gpio 25=0 26=0")
	j.Observe("hold.release", "", nil)
	after := connect(t).Take()
	defer after.Observe("hold.release", "", nil)
	tell(t, after, "gpio-read", "gpio 25=1 26=0")
}

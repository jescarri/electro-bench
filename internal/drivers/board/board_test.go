package board_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/drivers/board"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

type piece struct {
	Position, Next int64
	Text, Base64   string
}

type waited struct {
	Matched        bool
	Match          string
	Groups         []string
	Position, Next int64
	WaitedMS       int64 `json:"waited_ms"`
}

func connected(t *testing.T, j *jigtest.Jig) {
	t.Helper()
	jigtest.Eventually(t, "the board is connected", func() bool { return j.Op("board.status", "").OK })
}

func TestTheLogAfterAResetStartsWithTheFirstBootLine(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	mini.print(t, "old output\r\n")
	holder := jig.Take()
	for _, mode := range []string{"firmware", "bootloader"} {
		var reset struct {
			Board, Mode string
			Position    int64
		}
		holder.Observe("board.reset", `{"mode":"`+mode+`"}`, &reset)
		if reset.Board != "mini" || reset.Mode != mode || mini.resets[len(mini.resets)-1] != mode {
			t.Fatalf("got %+v, and the board saw %v", reset, mini.resets)
		}
		var w waited
		holder.Observe("serial.wait", `{"pattern":"boot mode:.*$"}`, &w)
		var log piece
		holder.Observe("serial.read", "", &log) // from the reset, by default
		if !w.Matched || !strings.HasPrefix(log.Text, bootLine) || log.Position != reset.Position {
			t.Fatalf("after %s: %+v, %+v", mode, w, log)
		}
	}
	if len(mini.resets) != 2 {
		t.Fatalf("the board was reset %v", mini.resets)
	}
}

func TestSerialIsRecordedWithoutAHoldAndReadFromAnyPosition(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	mini.print(t, "one\r\ntwo\r\n")
	var log piece
	jigtest.Eventually(t, "10 bytes", func() bool {
		jig.Observe("serial.read", `{"from":0}`, &log)
		return log.Next == 10
	})
	jig.Observe("serial.read", `{"from":5,"max_bytes":3}`, &log)
	if log.Text != "two" || log.Next != 8 {
		t.Fatalf("%+v", log)
	}
	if r := jig.Op("serial.read", `{"from":99}`); r.Error.Code != "invalid_input" {
		t.Fatalf("beyond the end: %s", r.Body)
	}
}

func TestATimeLimitPassingIsAnObservation(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	mini.print(t, "boot\r\n")
	var w waited
	jig.Observe("serial.wait", `{"pattern":"never","timeout_ms":60}`, &w)
	if w.Matched || w.WaitedMS < 60 {
		t.Fatalf("%+v", w)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		mini.print(t, "temp=2")
		time.Sleep(20 * time.Millisecond)
		mini.print(t, "1 C\r\n")
	}()
	jig.Observe("serial.wait", `{"pattern":"^temp=(\\d+) (C)"}`, &w)
	if !w.Matched || w.Match != "temp=21 C" || w.Groups[0] != "21" || w.Position != 6 || w.Next != 15 {
		t.Fatalf("%+v", w)
	}
	if r := jig.Op("serial.wait", `{"pattern":"("}`); r.Error.Code != "invalid_input" {
		t.Fatal(r.Body)
	}
}

func TestBytesThatAreNotTextSurvive(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	holder := jig.Take()
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	mini.print(t, string(all))
	var log piece
	jigtest.Eventually(t, "256 bytes", func() bool {
		holder.Observe("serial.read", `{"from":0}`, &log)
		return log.Next == 256
	})
	if got, _ := base64.StdEncoding.DecodeString(log.Base64); string(got) != string(all) {
		t.Fatalf("read as %x", got)
	}

	holder.Observe("serial.write", `{"base64":"`+base64.StdEncoding.EncodeToString(all)+`"}`, nil)
	holder.Observe("serial.write", `{"text":"help","newline":true}`, nil)
	got := make([]byte, 261)
	_ = mini.far.SetReadDeadline(time.Now().Add(5 * time.Second))
	for n := 0; n < len(got); {
		k, err := mini.far.Read(got[n:])
		if err != nil {
			t.Fatal(err)
		}
		n += k
	}
	if string(got) != string(all)+"help\n" {
		t.Fatalf("the board received %x", got)
	}

	holder.Observe("hold.release", "", nil)
	saved, err := filepath.Glob(filepath.Join(jig.DataDir, "runs", "*", "serial-mini.log"))
	if err != nil || len(saved) != 1 {
		t.Fatalf("%v %v", saved, err)
	}
	if content, _ := os.ReadFile(saved[0]); string(content) != string(all) {
		t.Fatalf("saved as %x", content)
	}
}

func TestLinesAreOnTheTimeline(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	jig.Take()
	mini.print(t, "hello\r\nbad \xff byte\r\nprompt> ")
	events, stop := jig.Stream("run.follow", "")
	defer stop()
	var body string
	for timeout := time.After(5 * time.Second); strings.Count(body, `"source":"serial","type":"line"`) < 3; {
		select {
		case e := <-events:
			body += e + "\n"
		case <-timeout:
			t.Fatalf("no three lines after 5 s: %s", body)
		}
	}
	at := regexp.MustCompile(`"received_at":"[^"]+Z",`)
	if n := len(at.FindAllString(body, -1)); n != 3 {
		t.Errorf("%d of 3 lines say when they arrived: %s", n, body)
	}
	body = at.ReplaceAllString(body, "")
	for _, want := range []string{
		`{"board":"mini","position":0,"text":"hello"}`,
		`{"base64":"YmFkIP8gYnl0ZQ==","board":"mini","position":7,`,
		`{"board":"mini","position":19,"text":"prompt\u003e "}`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in %s", want, body)
		}
	}
}

func TestSerialCanBeFollowedLive(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	mini.print(t, "early\n")
	lines, stop := jig.Stream("serial.follow", `{"from":0}`)
	defer stop()
	go func() {
		time.Sleep(50 * time.Millisecond)
		mini.print(t, "late\n")
	}()
	got := ""
	for got != "early\nlate\n" {
		select {
		case l := <-lines:
			var r struct{ Observed piece }
			_ = json.Unmarshal([]byte(l), &r)
			got += r.Observed.Text
		case <-time.After(5 * time.Second):
			t.Fatalf("only %q arrived", got)
		}
	}
}

func TestTheSpeedChangesUntilTheRunEnds(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	holder := jig.Take()
	if b.speed(mini) != 74880 {
		t.Fatalf("opened at %d, want the board's own speed", b.speed(mini))
	}
	holder.Observe("serial.baud", `{"baud":921600}`, nil)
	if b.speed(mini) != 921600 {
		t.Fatalf("now %d", b.speed(mini))
	}
	if r := holder.Op("serial.baud", `{"baud":1234567}`); r.Error.Code != "baud_not_possible" {
		t.Fatal(r.Body)
	}
	holder.Observe("hold.release", "", nil)
	if b.speed(mini) != 74880 {
		t.Fatalf("after the run: %d", b.speed(mini))
	}
}

func TestUnpluggingIsAJigErrorAndPluggingInAgainWorks(t *testing.T) {
	b := newBench(t)
	b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	holder := jig.Take()

	waiting := make(chan jigtest.Reply)
	go func() { waiting <- holder.Op("serial.wait", `{"pattern":"x","timeout_ms":5000}`) }()
	time.Sleep(50 * time.Millisecond)
	b.unplug("1-1.1")
	if r := <-waiting; r.Status != 503 || r.Error.Code != "board_not_connected" {
		t.Fatalf("a wait while unplugging: %s", r.Body)
	}
	for op, input := range map[string]string{"board.reset": "", "serial.write": `{"text":"x"}`, "serial.read": "", "board.status": "", "serial.baud": `{"baud":9600}`} {
		if r := holder.Op(op, input); r.Status != 503 || r.Error.Code != "board_not_connected" {
			t.Errorf("%s: %d %s", op, r.Status, r.Body)
		}
	}
	if r := jig.Op("health", ""); !strings.Contains(r.Body, `{"name":"board","usable":false,"reason":"No known board is connected."}`) {
		t.Errorf("health: %s", r.Body)
	}

	mini := b.plug("1-1.1")
	connected(t, jig)
	var reset piece
	holder.Observe("board.reset", "", &reset)
	var w waited
	holder.Observe("serial.wait", fmt.Sprintf(`{"pattern":"ets","from":%d}`, reset.Position), &w)
	if !w.Matched || len(mini.resets) != 1 {
		t.Fatalf("%+v %v", w, mini.resets)
	}
	if r := jig.Op("health", ""); !strings.Contains(r.Body, `"name":"board","usable":true`) {
		t.Errorf("health: %s", r.Body)
	}
}

func TestBoardsWithOneSerialNumberAreToldApartByUSBPath(t *testing.T) {
	b := newBench(t)
	b.plug("1-1.2")
	jig := b.start()
	connected(t, jig)
	var s struct{ Board, Chip string }
	jig.Observe("board.status", "", &s)
	if s.Board != "bare" || s.Chip != "esp32" {
		t.Fatalf("%+v", s)
	}
	holder := jig.Take()
	if r := holder.Op("board.reset", `{"board":"mini"}`); r.Error.Code != "board_not_connected" {
		t.Errorf("a known board that is not connected: %s", r.Body)
	}
	if r := holder.Op("board.reset", `{"board":"nope"}`); r.Status != 404 || r.Error.Code != "unknown_board" {
		t.Errorf("an unknown board: %s", r.Body)
	}

	b.plug("1-1.1")
	jigtest.Eventually(t, "two boards are an error", func() bool { return !jig.Op("board.status", "").OK })
	r := holder.Op("board.reset", "")
	if r.Status != 503 || r.Error.Code != "several_boards" || !strings.Contains(r.Error.Reason, "mini") || !strings.Contains(r.Error.Reason, "bare") {
		t.Fatalf("%s", r.Body)
	}
	b.unplug("1-1.2")
	connected(t, jig)
	jig.Observe("board.status", "", &s)
	if s.Board != "mini" {
		t.Fatalf("%+v", s)
	}
}

func TestAnUnknownAdapterIsNamedInTheReason(t *testing.T) {
	b := newBench(t)
	b.plug("1-1.4")
	jig := b.start()
	if r := jig.Op("board.status", ""); !strings.Contains(r.Error.Reason, `10c4:ea60 serial "0001" on USB path 1-1.4`) {
		t.Fatal(r.Body)
	}
}

func TestUSBPortsAreReadFromSysfs(t *testing.T) {
	sys := t.TempDir()
	dev := filepath.Join(sys, "devices/usb1/1-1/1-1.1")
	port := filepath.Join(dev, "1-1.1:1.0/ttyUSB0")
	class := filepath.Join(sys, "class/tty/ttyUSB0")
	for _, d := range []string{port, class} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{"idVendor": "10c4\n", "idProduct": "ea60\n", "serial": "0001\n"} {
		if err := os.WriteFile(filepath.Join(dev, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(port, filepath.Join(class, "device")); err != nil {
		t.Fatal(err)
	}
	ports, err := board.USBPorts(sys)
	if err != nil || len(ports) != 1 || ports[0] != (board.USBPort{Dev: "/dev/ttyUSB0", USB: usb("1-1.1")}) {
		t.Fatalf("%+v %v", ports, err)
	}
}

// A CP2102 that received something while its port was closed replays it endlessly when the port opens.
func TestOutputTheAdapterReplaysIsNotTakenForTheBoards(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	mini.replay = true
	jig := b.start()
	connected(t, jig)
	mini.print(t, "real\n")
	var w waited
	jig.Observe("serial.wait", `{"pattern":"real","from":0}`, &w)
	if !w.Matched || w.Position != 0 || b.usbResets != 1 {
		t.Fatalf("%+v after %d USB resets", w, b.usbResets)
	}
}

func TestTheLogStartsWhenThePortOpensNotBefore(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	mini.print(t, "left over in the adapter\n")
	jig := b.start()
	connected(t, jig)
	mini.print(t, "new\n")
	var w waited
	jig.Observe("serial.wait", `{"pattern":"new","from":0}`, &w)
	if !w.Matched || w.Position != 0 {
		t.Fatalf("%+v", w)
	}
}

func TestAPatternUsesWholeLines(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	mini.print(t, "ip=192.1")
	go func() {
		time.Sleep(200 * time.Millisecond)
		mini.print(t, "68.4.17\r\nnext")
	}()
	var w waited
	jig.Observe("serial.wait", `{"pattern":"^ip=(\\S+)$","from":0}`, &w)
	if !w.Matched || w.Match != "ip=192.168.4.17" || w.Position != 0 || w.Next != 15 {
		t.Fatalf("%+v", w)
	}
	// A later line is found at its real position, although a carriage return came before it.
	jig.Observe("serial.wait", `{"pattern":"^next$","from":0,"timeout_ms":300}`, &w)
	if !w.Matched || w.Position != 17 || w.Next != 21 {
		t.Fatalf("a last line without an end, once the time is over: %+v", w)
	}
	jig.Observe("serial.wait", `{"pattern":"17\\r\\n","from":0}`, &w)
	if !w.Matched || w.Next != 17 {
		t.Fatalf("a pattern with the carriage return: %+v", w)
	}
}

func TestATimeLimitHoldsWhileTheBoardKeepsPrinting(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond): // twice as fast as 921600 baud
				mini.print(t, strings.Repeat("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n", 30))
			}
		}
	})
	defer wg.Wait()
	defer close(stop)
	time.Sleep(400 * time.Millisecond) // 64 KB, so that every search is slow
	began := time.Now()
	var w waited
	jig.Observe("serial.wait", `{"pattern":"(a|b)*[ac]{20}(a|c)*x","timeout_ms":500}`, &w)
	if took := time.Since(began); w.Matched || took > 20*time.Second { // each search takes a second with the race detector, and what came in time is searched to its end
		t.Fatalf("after %v: %+v", took, w)
	}
}

func TestHealthWhileTheBoardIsPluggedInAndOut(t *testing.T) {
	b := newBench(t)
	b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, op := range []string{"health", "board.status"} {
					if r := jig.Op(op, ""); r.Status == 500 {
						t.Errorf("%s: %s", op, r.Body)
						return
					}
				}
			}
		})
	}
	for range 5 {
		b.unplug("1-1.1")
		time.Sleep(50 * time.Millisecond)
		b.plug("1-1.1")
		time.Sleep(150 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
}

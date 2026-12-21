//go:build pi

package pi

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/jescarri/electro-bench/internal/drivers/board"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// firstLine is what the boot ROM of every ESP chip prints first.
const firstLine = `^\s*(ets [A-Z][a-z]{2} +\d+ \d{4}|ESP-ROM:)`

type status struct {
	Board, Chip string
	Baud        int
	Position    int64
}

type waited struct {
	Matched        bool
	Match          string
	Position, Next int64
	WaitedMS       int64 `json:"waited_ms"`
}

func TestEveryResetLogsTheFirstBootLine(t *testing.T) {
	j := hold(t)
	for i := range 20 {
		mode := []string{"firmware", "bootloader"}[i%2]
		var reset struct{ Position int64 }
		j.Observe("board.reset", `{"mode":"`+mode+`"}`, &reset)
		var w waited
		j.Observe("serial.wait", fmt.Sprintf(`{"pattern":%q,"from":%d,"timeout_ms":3000}`, firstLine, reset.Position), &w)
		if !w.Matched || w.Position-reset.Position > 16 { // a few bytes of noise are possible, no more
			var log struct{ Text string }
			j.Observe("serial.read", fmt.Sprintf(`{"from":%d}`, reset.Position), &log)
			t.Fatalf("reset %d into %s: %+v in %q", i+1, mode, w, log.Text)
		}
		// Chips in the bootloader say so: boot mode 1 on an ESP8266, "waiting for download" on the others.
		var boot waited
		j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"boot mode:\\(1,|waiting for download","from":%d,"timeout_ms":300}`, reset.Position), &boot)
		if boot.Matched != (mode == "bootloader") {
			t.Fatalf("reset %d into %s: in the bootloader=%v", i+1, mode, boot.Matched)
		}
	}
}

func TestOpeningThePortDoesNotResetTheBoard(t *testing.T) {
	j := connect(t)
	var s status
	j.Observe("board.status", "", &s)
	var health struct {
		Parts []struct{ Detail struct{ Port string } }
	}
	j.Observe("health", "", &health)
	dev := health.Parts[1].Detail.Port
	quietBoard(t, j.Take())

	command(t, "systemctl", "stop", "jigd")
	defer func() { restart(t, j) }()
	for i := range 50 {
		p, err := board.OpenPort(dev, s.Baud)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 4096)
		got := 0
		for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); {
			n, err := p.Read(buf)
			if err != nil {
				t.Fatal(err)
			}
			got += n
		}
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
		if got > 0 {
			t.Fatalf("open %d: the board printed %d bytes, starting with %.80q", i+1, got, buf[:min(got, len(buf))])
		}
	}
}

// quietBoard resets the board and waits until it has nothing more to say, so that any later output means a
// reset. It releases the jig.
func quietBoard(t *testing.T, j *jigtest.Jig) {
	t.Helper()
	j.Observe("board.reset", "", nil)
	var before, after status
	for {
		j.Observe("board.status", "", &before)
		time.Sleep(1500 * time.Millisecond)
		j.Observe("board.status", "", &after)
		if before.Position == after.Position {
			break
		}
	}
	j.Observe("hold.release", "", nil)
}

func TestRestartingTheServiceDoesNotResetTheBoard(t *testing.T) {
	j := connect(t)
	quietBoard(t, j.Take())
	for i := range 10 {
		restart(t, j)
		time.Sleep(500 * time.Millisecond)
		var s status
		j.Observe("board.status", "", &s)
		if s.Position != 0 { // the log is empty when the service starts
			var log struct{ Text string }
			j.Observe("serial.read", `{"from":0}`, &log)
			t.Fatalf("restart %d: the board printed %q", i+1, log.Text)
		}
	}
	// Prove that a reset would have been seen.
	h := j.Take()
	h.Observe("board.reset", "", nil)
	var w waited
	h.Observe("serial.wait", fmt.Sprintf(`{"pattern":%q}`, firstLine), &w)
	h.Observe("hold.release", "", nil)
	if !w.Matched {
		t.Fatal("no output after a real reset")
	}
}

func TestReplugging(t *testing.T) {
	j := hold(t)
	var health struct {
		Parts []struct {
			Detail struct {
				Port string
				Path string `json:"usb_path"`
			}
		}
	}
	j.Observe("health", "", &health)
	path := health.Parts[1].Detail.Path
	if path == "" || !strings.HasPrefix(path, "1-") {
		t.Fatalf("no USB path in %+v", health)
	}
	write := func(file string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join("/sys/bus/usb/drivers/usb", file), []byte(path), 0o200); err != nil {
			t.Fatal(err)
		}
	}
	unplug := func() {
		t.Helper()
		write("unbind")
	}
	// Plugging in resets the adapter's USB side, but "bind" alone does not. Without it the two sides can disagree on
	// the parity of the next packet, and the first 64 bytes from the board are lost.
	plug := func() {
		t.Helper()
		var at [2]int
		for i, name := range []string{"busnum", "devnum"} {
			b, err := os.ReadFile(filepath.Join("/sys/bus/usb/devices", path, name))
			if err != nil {
				t.Fatal(err)
			}
			at[i], _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		f, err := os.OpenFile(fmt.Sprintf("/dev/bus/usb/%03d/%03d", at[0], at[1]), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		const usbdevfsReset = 'U'<<8 | 20
		if err := errors.Join(unix.IoctlSetInt(int(f.Fd()), usbdevfsReset, 0), f.Close()); err != nil {
			t.Fatal(err)
		}
		write("bind")
	}
	unplug()
	bound := false
	defer func() {
		if !bound {
			write("bind")
		}
	}()
	time.Sleep(1200 * time.Millisecond)
	if r := j.Op("board.reset", ""); r.Status != 503 || r.Error.Code != "board_not_connected" {
		t.Errorf("unplugged: %d %s", r.Status, r.Body)
	}
	if r := j.Op("health", ""); !strings.Contains(r.Body, `"name":"board","usable":false`) {
		t.Errorf("unplugged: %s", r.Body)
	}
	plug()
	bound = true
	ready(t, j)
	// A CP2102 that is unplugged while the board prints can lose its speed when it comes back. Without the remedy
	// that happens about every second time.
	for i := range 10 {
		var reset struct{ Position int64 }
		j.Observe("board.reset", "", &reset)
		var w waited
		j.Observe("serial.wait", fmt.Sprintf(`{"pattern":%q,"from":%d,"timeout_ms":2000}`, firstLine, reset.Position), &w)
		if !w.Matched {
			var log struct{ Text string }
			j.Observe("serial.read", fmt.Sprintf(`{"from":%d}`, reset.Position), &log)
			t.Fatalf("no boot line after plugging in again, round %d: %q", i, log.Text)
		}
		j.Observe("board.reset", "", nil)
		time.Sleep(time.Duration(10+7*i) * time.Millisecond)
		unplug()
		time.Sleep(time.Second)
		plug()
		ready(t, j)
	}
}

// The adapter on this bench replays old data when the board printed while the port was closed. The log must
// hold only what the board really sent.
func TestOutputWhileThePortWasClosedIsNotReplayed(t *testing.T) {
	j := connect(t)
	var s status
	j.Observe("board.status", "", &s)
	var health struct {
		Parts []struct{ Detail struct{ Port string } }
	}
	j.Observe("health", "", &health)
	command(t, "systemctl", "stop", "jigd")
	var reset time.Time
	defer func() {
		restart(t, j)
		time.Sleep(time.Second)
		j.Observe("board.status", "", &s)
		if s.Position != 0 {
			t.Errorf("the log has %d bytes, but the board was silent", s.Position)
		}
		// Resetting the USB adapter must not have reset the board. Its firmware tells how long it has run.
		h := j.Take()
		defer h.Observe("hold.release", "", nil)
		h.Observe("serial.write", `{"text":"uptime","newline":true}`, nil)
		var up waited
		h.Observe("serial.wait", `{"pattern":"uptime \\d+","from":0}`, &up)
		if !up.Matched {
			t.Error("the board does not answer")
			return
		}
		var ms int64
		_, _ = fmt.Sscanf(up.Match, "uptime %d", &ms)
		ran := time.Since(reset)
		t.Logf("reset %v ago, uptime %d ms", ran.Round(time.Millisecond), ms)
		if d := ran - time.Duration(ms)*time.Millisecond; d > time.Second {
			t.Errorf("the board was reset meanwhile")
		}
	}()
	p, err := board.OpenPort(health.Parts[1].Detail.Port, s.Baud)
	if err != nil {
		t.Fatal(err)
	}
	_ = p.SetRTS(true)
	time.Sleep(100 * time.Millisecond)
	_ = p.SetRTS(false)
	reset = time.Now()
	time.Sleep(20 * time.Millisecond)
	_ = p.Close()
	time.Sleep(1500 * time.Millisecond) // the board boots and prints meanwhile
}

func TestTheAdaptersRealSpeedIsChecked(t *testing.T) {
	j := hold(t)
	var s status
	j.Observe("board.status", "", &s)
	began := time.Now()
	j.Observe("board.reset", "", nil)
	j.Observe("serial.wait", `{"pattern":"testfw ready"}`, nil)
	if r := j.Op("serial.baud", `{"baud":3999999}`); r.Error.Code != "baud_not_possible" {
		t.Errorf("3999999 baud: %s", r.Body)
	} else {
		t.Log(r.Error.Reason)
	}
	for _, baud := range []int{9600, 115200, 460800, 921600, s.Baud} {
		j.Observe("serial.baud", fmt.Sprintf(`{"baud":%d}`, baud), nil)
	}
	time.Sleep(time.Second)
	var sent struct{ Position int64 }
	j.Observe("serial.write", `{"text":"uptime","newline":true}`, &sent)
	var up waited
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"uptime \\d+\\s","from":%d}`, sent.Position), &up)
	var ms int64
	_, _ = fmt.Sscanf(up.Match, "uptime %d", &ms)
	if d := time.Since(began) - time.Duration(ms)*time.Millisecond; !up.Matched || d > time.Second {
		t.Errorf("the board was reset, or does not answer: %+v", up)
	}
	if bits := modemLines(t); bits&(unix.TIOCM_DTR|unix.TIOCM_RTS) != 0 {
		t.Errorf("changing the speed raised DTR or RTS, which reset the board: %#x", bits)
	}
}

// modemLines reads the state of DTR and RTS through the service's own file, because opening the port raises both.
func modemLines(t *testing.T) int {
	t.Helper()
	pid, err := strconv.Atoi(command(t, "systemctl", "show", "--property=MainPID", "--value", "jigd"))
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(fmt.Sprintf("/proc/%d/fd/*", pid))
	for _, file := range files {
		if to, _ := os.Readlink(file); !strings.HasPrefix(to, "/dev/ttyUSB") {
			continue
		}
		n, _ := strconv.Atoi(filepath.Base(file))
		proc, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = unix.Close(proc) }()
		fd, err := unix.PidfdGetfd(proc, n, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = unix.Close(fd) }()
		bits, err := unix.IoctlGetInt(fd, unix.TIOCMGET)
		if err != nil {
			t.Fatal(err)
		}
		return bits
	}
	t.Fatal("the service has no serial port open")
	return 0
}

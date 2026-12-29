package board_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/bundle"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/board"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// stubEsptool acts like esptool 5.7.0, with output recorded from the real one on an ESP8266. It notes its
// arguments in calls, and a file named after a step changes what that step does.
const stubEsptool = `#!/bin/bash
dir=$(dirname "$0")
echo "$*" >> "$dir/calls"
mkdir "$TMPDIR/_MEI$$" && echo "$TMPDIR" >> "$dir/tmp" # the real one unpacks itself there, and cleans up unless it is killed
step=other
for a in "$@"; do case $a in flash-id | erase-flash | write-flash) step=$a ;; esac; done
echo "esptool v5.7.0"
if [[ -e $dir/$step.child ]]; then # outlives a kill, with esptool's output still open
  setsid bash -c 'touch "$0/child-runs"; exec sleep 2' "$dir" &
  while [[ ! -e $dir/child-runs ]]; do sleep 0.01; done
fi
if [[ -e $dir/$step.hang ]]; then echo "Connecting...."; echo $$ > "$dir/pid"; mv "$dir/pid" "$dir/hanging"; exec sleep 60; fi
if [[ -e $dir/$step.fail ]]; then
  printf 'Connecting....\n\nA fatal error occurred: Failed to connect to ESP8266: No serial data received.\n' >&2
  exit 2
fi
case $step in
  flash-id)
    printf 'Detecting chip type... %s\nConnected to %s on x:\n' "$(cat "$dir/chip")" "$(cat "$dir/chip")"
    printf 'Manufacturer: 5e\nDevice: 4018\nDetected flash size: %s\n' "$(cat "$dir/size")" ;;
  erase-flash) echo "Flash memory erased successfully in 9.1 seconds." ;;
  write-flash)
    for a in "$@"; do
      if [[ $a == *.bin ]]; then
        cat "$a" >> "$dir/written" || exit 2
        printf 'Writing at 0x00005b45 x   8.2%% 16.00kB/194.91kB [0s] \rWriting at 0x000423f0 x 100.0%% 194.91kB/194.91kB [5s] \n'
        printf 'Wrote 271344 bytes (199589 compressed) at 0x00000000 in 5.8 seconds (377.3 kbit/s).\n'
        [[ -e $dir/unverified ]] || echo "Hash of data verified."
      fi
    done ;;
esac
`

// flashBench is a bench with a stub esptool. Its files are in dir.
type flashBench struct {
	*bench
	dir  string
	jig  *jigtest.Jig
	mini *chip
}

func newFlashBench(t *testing.T, opts core.Options) *flashBench {
	t.Helper()
	f := &flashBench{bench: newBench(t), dir: t.TempDir()}
	f.mini = f.plug("1-1.1")
	f.write("esptool", stubEsptool)
	f.write("chip", "ESP8266")
	f.write("size", "4MB")
	o := f.options()
	o.Esptool = filepath.Join(f.dir, "esptool")
	f.jig = jigtest.Start(t, opts, board.New(o))
	connected(t, f.jig)
	return f
}

func (f *flashBench) write(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o700); err != nil { // #nosec G306 -- the stub must be executable
		f.t.Fatal(err)
	}
}

func (f *flashBench) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(f.dir, name))
	return string(b)
}

// upload stores a bundle with images at the given offsets.
func (f *flashBench) upload(j *jigtest.Jig, chip string, images ...bundle.Source) string {
	f.t.Helper()
	m, archive, err := bundle.Pack(chip, bundle.Flash{Mode: "dio", Freq: "40m", Size: "keep"}, images)
	if err != nil {
		f.t.Fatal(err)
	}
	if r := j.Do(http.MethodPut, "/v1/bundles", bytes.NewReader(archive)); !r.OK {
		f.t.Fatal(r.Body)
	}
	return m.ID()
}

var app = bundle.Source{Offset: 0, Data: []byte("the firmware")}

type job struct {
	Job, State, Step string
	Percent          float64
	Result           struct {
		Board, Bundle, Chip string
		FlashSize           string `json:"flash_size"`
		Erased              bool
		Position            int64
	}
	Error struct{ Code, Reason string }
}

func (f *flashBench) flash(j *jigtest.Jig, id, more string) job {
	f.t.Helper()
	var started job
	j.Observe("board.flash", fmt.Sprintf(`{"bundle":%q%s}`, id, more), &started)
	return started
}

func TestFlashingWritesVerifiesAndLogsTheFirstBootLine(t *testing.T) {
	f := newFlashBench(t, core.Options{})
	j := f.jig.Take()
	second := bundle.Source{Offset: 0x10000, Data: []byte("more")}
	id := f.upload(j, "esp8266", app, second)
	started := f.flash(j, id, `,"erase":true`)
	if started.Job == "" || started.State != "running" {
		t.Fatalf("%+v", started)
	}
	var done job
	j.Observe("job.wait", `{"job":"`+started.Job+`"}`, &done)
	if done.State != "succeeded" || done.Percent != 100 || done.Result.Bundle != id || done.Result.Chip != "esp8266" ||
		done.Result.FlashSize != "4MB" || !done.Result.Erased || done.Result.Board != "mini" {
		t.Fatalf("%+v", done)
	}
	if f.read("written") != "the firmwaremore" {
		t.Fatalf("written: %q", f.read("written"))
	}
	calls := strings.Split(strings.TrimSpace(f.read("calls")), "\n")
	if len(calls) != 3 || !strings.HasSuffix(calls[0], "flash-id") || !strings.HasSuffix(calls[1], "erase-flash") ||
		!strings.Contains(calls[2], "write-flash --flash-mode dio --flash-freq 40m --flash-size keep 0x0 ") {
		t.Fatalf("esptool was called with\n%s", strings.Join(calls, "\n"))
	}
	for _, c := range calls {
		if !strings.Contains(c, "--after no-reset") || !strings.Contains(c, "--baud 460800") {
			t.Errorf("called with %s", c)
		}
	}
	var log piece
	j.Observe("serial.wait", `{"pattern":"boot mode"}`, nil)
	j.Observe("serial.read", "", &log)
	if !strings.HasPrefix(log.Text, bootLine) || log.Position != done.Result.Position {
		t.Fatalf("the log after flashing: %+v, position %d", log, done.Result.Position)
	}
	j.Observe("hold.release", "", nil)
	if r := f.jig.Op("run.list", ""); !strings.Contains(r.Body, id) {
		t.Fatalf("the run does not name the bundle: %s", r.Body)
	}
}

func TestAWrongBundleIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	for _, c := range []struct {
		name, chip, connected, size, code string
		images                            []bundle.Source
	}{
		{name: "for another chip than the bench config says", chip: "esp32", connected: "ESP8266", size: "4MB", code: "chip_mismatch", images: []bundle.Source{app}},
		{name: "another chip is connected", chip: "esp8266", connected: "ESP32-S3", size: "4MB", code: "chip_mismatch", images: []bundle.Source{app}},
		{name: "overlapping", chip: "esp8266", connected: "ESP8266", size: "4MB", code: "images_overlap",
			images: []bundle.Source{{Offset: 0, Data: make([]byte, 5000)}, {Offset: 4096, Data: []byte("x")}}},
		{name: "in one sector", chip: "esp8266", connected: "ESP8266", size: "4MB", code: "images_overlap",
			images: []bundle.Source{{Offset: 0, Data: []byte("x")}, {Offset: 2048, Data: []byte("x")}}},
		{name: "too big", chip: "esp8266", connected: "ESP8266", size: "512KB", code: "image_too_big",
			images: []bundle.Source{{Offset: 512<<10 - 4096, Data: make([]byte, 4097)}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFlashBench(t, core.Options{})
			f.write("chip", c.connected)
			f.write("size", c.size)
			j := f.jig.Take()
			id := f.upload(j, c.chip, c.images...)
			r := j.Op("board.flash", fmt.Sprintf(`{"bundle":%q,"erase":true}`, id))
			if r.OK {
				var started job
				_ = json.Unmarshal(r.Observed, &started)
				r = j.Op("job.wait", `{"job":"`+started.Job+`"}`)
			}
			if r.Status != http.StatusConflict || r.Error.Code != c.code {
				t.Fatalf("%d %s", r.Status, r.Body)
			}
			if calls := f.read("calls"); strings.Contains(calls, "write-flash") || strings.Contains(calls, "erase-flash") {
				t.Fatalf("something was written: %s", calls)
			}
			f.recorderHasThePort(j)
		})
	}
}

// recorderHasThePort proves that a new boot line reaches the log.
func (f *flashBench) recorderHasThePort(j *jigtest.Jig) {
	f.t.Helper()
	var reset struct{ Position int64 }
	j.Observe("board.reset", "", &reset)
	var w waited
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"ets","from":%d}`, reset.Position), &w)
	if !w.Matched {
		f.t.Fatal("the recorder does not have the port")
	}
}

func TestAfterAnyFailureTheRecorderHasThePortAgain(t *testing.T) {
	for _, step := range []string{"flash-id", "erase-flash", "write-flash"} {
		t.Run(step, func(t *testing.T) {
			f := newFlashBench(t, core.Options{})
			f.write(step+".fail", "")
			j := f.jig.Take()
			started := f.flash(j, f.upload(j, "esp8266", app), `,"erase":true`)
			r := j.Op("job.wait", `{"job":"`+started.Job+`"}`)
			if r.Status != 503 || r.Error.Code != "flash_failed" || !strings.Contains(r.Error.Reason, "No serial data received") {
				t.Fatalf("%d %s", r.Status, r.Body)
			}
			var s job
			j.Observe("job.status", `{"job":"`+started.Job+`"}`, &s)
			if s.State != "failed" || s.Error.Code != "flash_failed" {
				t.Fatalf("%+v", s)
			}
			f.recorderHasThePort(j)
		})
	}
	t.Run("not verified", func(t *testing.T) {
		f := newFlashBench(t, core.Options{})
		f.write("unverified", "")
		j := f.jig.Take()
		started := f.flash(j, f.upload(j, "esp8266", app), "")
		if r := j.Op("job.wait", `{"job":"`+started.Job+`"}`); r.Error.Code != "flash_failed" {
			t.Fatal(r.Body)
		}
	})
}

func TestAMissingEsptoolAndAnUnpluggedBoardAreDifferentErrors(t *testing.T) {
	f := newFlashBench(t, core.Options{})
	j := f.jig.Take()
	id := f.upload(j, "esp8266", app)
	flash := func() jigtest.Reply { return j.Op("board.flash", `{"bundle":"`+id+`"}`) }

	if err := os.Rename(filepath.Join(f.dir, "esptool"), filepath.Join(f.dir, "gone")); err != nil {
		t.Fatal(err)
	}
	if r := flash(); r.Status != 503 || r.Error.Code != "esptool_missing" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if err := os.Rename(filepath.Join(f.dir, "gone"), filepath.Join(f.dir, "esptool")); err != nil {
		t.Fatal(err)
	}

	// Unplugged while flashing.
	f.write("write-flash.hang", "")
	started := f.flash(j, id, "")
	jigtest.Eventually(t, "esptool runs", func() bool { return f.read("calls") != "" && fileExists(f.dir, "hanging") })
	f.unplug("1-1.1")
	f.killStub()
	if r := j.Op("job.wait", `{"job":"`+started.Job+`"}`); r.Status != 503 || r.Error.Code != "board_not_connected" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if r := flash(); r.Status != 503 || r.Error.Code != "board_not_connected" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if r := j.Op("board.flash", `{"bundle":"../../etc"}`); r.Status != 404 || r.Error.Code != "unknown_bundle" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
}

func fileExists(elem ...string) bool {
	_, err := os.Stat(filepath.Join(elem...))
	return err == nil
}

func TestAFlashOutlivesItsClientAndTheIdleTime(t *testing.T) {
	clock := &stepClock{now: time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)}
	f := newFlashBench(t, core.Options{Clock: clock})
	f.write("write-flash.hang", "")
	j := f.jig.Take()
	started := f.flash(j, f.upload(j, "esp8266", app), "") // the request is over, the flash goes on
	jigtest.Eventually(t, "esptool writes", func() bool { return fileExists(f.dir, "hanging") })
	var s job
	f.jig.Observe("job.status", `{"job":"`+started.Job+`"}`, &s)
	if s.State != "running" || s.Step != "write" {
		t.Fatalf("%+v", s)
	}
	if r := j.Op("board.reset", ""); r.Status != 409 || r.Error.Code != "board_busy" {
		t.Errorf("a reset during the flash: %d %s", r.Status, r.Body)
	}
	if r := j.Op("hold.release", ""); r.Status != 409 || r.Error.Code != "job_running" {
		t.Errorf("a release during the flash: %d %s", r.Status, r.Body)
	}
	if r := j.Op("board.flash", `{"bundle":"`+f.upload(j, "esp8266", app)+`"}`); r.Status != 409 {
		t.Errorf("a second flash: %d %s", r.Status, r.Body)
	}
	clock.advance(time.Hour)
	time.Sleep(500 * time.Millisecond) // more than two rounds of the expiry check
	if r := f.jig.Op("hold.take", ""); r.Error.Code != "held" {
		t.Fatalf("the hold expired during the flash: %s", r.Body)
	}
	f.killStub() // ends the flash
	f.jig.Op("job.wait", `{"job":"`+started.Job+`"}`)
	for _, dir := range strings.Fields(f.read("tmp")) {
		if dir == os.TempDir() || fileExists(dir) {
			t.Errorf("esptool's files are still in %s", dir)
		}
	}
	clock.advance(9 * time.Minute)
	if r := j.Op("board.reset", ""); !r.OK {
		t.Fatalf("the idle time did not start at the end of the flash: %s", r.Body)
	}
}

func TestAServiceRestartDuringAFlashLeavesTheJobFailed(t *testing.T) {
	data := t.TempDir()
	f := newFlashBench(t, core.Options{DataDir: data})
	f.write("write-flash.hang", "")
	j := f.jig.Take()
	started := f.flash(j, f.upload(j, "esp8266", app), "")
	jigtest.Eventually(t, "esptool writes", func() bool { return fileExists(f.dir, "hanging") })
	crashed, err := os.ReadFile(filepath.Join(data, "jobs", started.Job+".json")) // as a crash would leave it
	if err != nil || !strings.Contains(string(crashed), `"running"`) {
		t.Fatalf("%v %s", err, crashed)
	}
	j.Stop()
	for _, c := range []struct{ how, code string }{{"stopped", "service_stopping"}, {"crashed", "service_restarted"}} {
		if c.how == "crashed" {
			if err := os.WriteFile(filepath.Join(data, "jobs", started.Job+".json"), crashed, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		again := jigtest.Start(t, core.Options{DataDir: data})
		var s job
		again.Observe("job.status", `{"job":"`+started.Job+`"}`, &s)
		if s.State != "failed" || s.Error.Code != c.code {
			t.Fatalf("%s: %+v", c.how, s)
		}
		again.Stop()
	}
}

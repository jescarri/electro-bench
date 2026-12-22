//go:build pi

package pi

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/bundle"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

type job struct {
	Job, State, Step string
	Percent          float64
	Result           struct {
		Chip     string
		Position int64
		Seconds  float64
	}
	Error struct{ Code, Reason string }
}

// upload stores the test firmware for the connected chip, which check-pi.sh puts next to the tests, and more
// images if given.
func upload(t *testing.T, j *jigtest.Jig, more ...bundle.Source) string {
	t.Helper()
	var s status
	j.Observe("board.status", "", &s)
	f, err := os.Open("testfw-" + s.Chip + ".tar")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	dir := t.TempDir()
	fw, err := bundle.Unpack(f, dir, os.OpenFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, im := range fw.Images {
		data, err := os.ReadFile(filepath.Join(dir, im.File()))
		if err != nil {
			t.Fatal(err)
		}
		more = append(more, bundle.Source{Offset: im.Offset, Data: data})
	}
	m, archive, err := bundle.Pack(fw.Chip, fw.Flash, more)
	if err != nil {
		t.Fatal(err)
	}
	if r := j.Do(http.MethodPut, "/v1/bundles", bytes.NewReader(archive)); !r.OK {
		t.Fatal(r.Body)
	}
	return m.ID()
}

func startFlash(t *testing.T, j *jigtest.Jig, id, more string) string {
	t.Helper()
	var started job
	j.Observe("board.flash", fmt.Sprintf(`{"bundle":%q%s}`, id, more), &started)
	return started.Job
}

// flashed waits for a flash and checks that the test firmware runs, from its first boot line on.
func flashed(t *testing.T, j *jigtest.Jig, id string) job {
	t.Helper()
	var done job
	j.Observe("job.wait", `{"job":"`+id+`"}`, &done)
	if done.State != "succeeded" {
		t.Fatalf("%+v", done)
	}
	var s status
	j.Observe("board.status", "", &s)
	var first, banner waited
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":%q,"from":%d}`, firstLine, done.Result.Position), &first)
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"electro-bench testfw on %s\\s","from":%d}`, s.Chip, done.Result.Position), &banner)
	if !first.Matched || first.Position-done.Result.Position > 16 || !banner.Matched {
		t.Fatalf("after the flash: %+v %+v", first, banner)
	}
	return done
}

func TestFlashAnd1MBWithin60Seconds(t *testing.T) {
	j := hold(t)
	data := make([]byte, 1<<20) // random, so that compression does not help
	_, _ = rand.Read(data)
	// N4 is about a 1 MB image, so the bundle holds only that, in the last MB of the 4 MB flash: with huge_app.csv it covers only the
	// last 64 KB of the app partition (room for a 2.9 MB test firmware), then SPIFFS and the core dump, which the test firmware does
	// not use. Whatever firmware the board had, it still boots; only that is checked.
	var s status
	j.Observe("board.status", "", &s)
	_, archive, err := bundle.Pack(s.Chip, bundle.Flash{Mode: "keep", Freq: "keep", Size: "keep"}, []bundle.Source{{Offset: 3 << 20, Data: data}})
	if err != nil {
		t.Fatal(err)
	}
	r := j.Do(http.MethodPut, "/v1/bundles", bytes.NewReader(archive))
	if !r.OK {
		t.Fatal(r.Body)
	}
	var up struct{ Observed struct{ Bundle string } }
	if err := json.Unmarshal([]byte(r.Body), &up); err != nil {
		t.Fatal(err)
	}
	var done job
	j.Observe("job.wait", `{"job":"`+startFlash(t, j, up.Observed.Bundle, "")+`"}`, &done)
	if done.State != "succeeded" {
		t.Fatalf("%+v", done)
	}
	var first waited
	if j.Observe("serial.wait", fmt.Sprintf(`{"pattern":%q,"from":%d}`, firstLine, done.Result.Position), &first); !first.Matched {
		t.Fatal("the board did not boot after the flash")
	}
	t.Logf("1 MB of random data: %.1f s", done.Result.Seconds)
	if done.Result.Seconds > 60 {
		t.Error("that is more than 60 s")
	}
}

func TestEraseTheWholeFlashFirst(t *testing.T) {
	j := hold(t)
	done := flashed(t, j, startFlash(t, j, upload(t, j), `,"erase":true`))
	t.Logf("erase and flash: %.1f s", done.Result.Seconds)
}

func TestKillingTheServiceDuringAFlash(t *testing.T) {
	j := connect(t).Take()
	fw := upload(t, j)
	id := startFlash(t, j, fw, "")
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var s job
		j.Observe("job.status", `{"job":"`+id+`"}`, &s)
		if s.Step == "write" && s.Percent > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("not writing after 30 s: %+v", s)
		}
	}
	if exec.Command("pgrep", "-f", "esptool.*write-flash").Run() != nil {
		t.Fatal("no esptool process, so this test would prove nothing")
	}
	command(t, "systemctl", "kill", "--kill-whom=main", "--signal=KILL", "jigd")
	time.Sleep(time.Second)
	if out, err := exec.Command("pgrep", "-af", "esptool.*write-flash").Output(); err == nil {
		t.Errorf("still running: %s", out)
	}
	ready(t, j) // systemd starts it again

	r := j.Op("job.status", `{"job":"`+id+`"}`)
	var s job
	_ = json.Unmarshal(r.Observed, &s)
	if s.State != "failed" || s.Error.Code != "service_restarted" {
		t.Errorf("the job is %s", r.Body)
	}
	if r := j.Op("run.list", ""); !strings.Contains(r.Body, `"end_reason":"service_crashed"`) {
		t.Errorf("the run is not marked: %s", r.Body)
	}
	again := hold(t)
	flashed(t, again, startFlash(t, again, fw, ""))
	// esptool unpacks 24 MB; the one that was killed must not leave them in the Pi's memory.
	for _, pattern := range []string{"/tmp/_MEI*", "/tmp/jig-esptool-*", "/tmp/systemd-private-*-jigd.service-*/tmp/*"} {
		if left, _ := filepath.Glob(pattern); len(left) > 0 {
			t.Errorf("left behind: %v", left)
		}
	}
}

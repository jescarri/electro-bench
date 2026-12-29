package board_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// arrived waits until the serial log has n bytes more than at from.
func arrived(t *testing.T, j *jigtest.Jig, from int64, n int) {
	t.Helper()
	jigtest.Eventually(t, "the output arrives", func() bool { return position(j) >= from+int64(n) })
}

func position(j *jigtest.Jig) int64 {
	var s struct{ Position int64 }
	j.Observe("board.status", "", &s)
	return s.Position
}

// say prints something as the board, and waits until the jig has it.
func (c *chip) say(t *testing.T, j *jigtest.Jig, s string) {
	t.Helper()
	from := position(j)
	c.print(t, s)
	arrived(t, j, from, len(s))
}

// lines are the serial lines on a run's timeline.
func lines(j *jigtest.Jig, run string) []string {
	j.T.Helper()
	var out struct{ Events []timelineEvent }
	j.Observe("run.timeline", `{"run":"`+run+`","limit":1000}`, &out)
	texts := []string{}
	for _, e := range out.Events {
		if e.Source == "serial" && e.Type == "line" {
			texts = append(texts, e.Data["text"].(string))
		}
	}
	return texts
}

func TestOutputFromBeforeARunIsNotInItsRecord(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	mini.say(t, jig, "old\r\nhalf ")
	first := jig.Take()
	mini.say(t, jig, "a line\r\nnew\r\nends ")
	first.Observe("hold.release", "", nil)
	mini.say(t, jig, "between\r\nand ")
	second := jig.Take()
	mini.say(t, jig, "again\r\n")
	second.Observe("hold.release", "", nil)
	for run, want := range map[string]string{first.Run: "a line|new|ends ", second.Run: "again"} {
		if got := strings.Join(lines(jig, run), "|"); got != want {
			t.Errorf("the timeline has %q, want %q", got, want)
		}
	}
	for run, want := range map[string]string{first.Run: "a line\r\nnew\r\nends ", second.Run: "again\r\n"} {
		log, err := os.ReadFile(filepath.Join(jig.DataDir, "runs", run, "serial-mini.log"))
		if err != nil || string(log) != want {
			t.Errorf("the serial log has %q, want %q (%v)", log, want, err)
		}
	}
}

// The board must stay silent here: before the fix its output would end the test binary with a panic.
func TestAServiceStopDuringAFlashThatHangsDoesNotOpenThePortAgain(t *testing.T) {
	f := newFlashBench(t, core.Options{SafeTimeout: 50 * time.Millisecond})
	f.write("write-flash.child", "")
	f.write("write-flash.hang", "")
	j := f.jig.Take()
	f.flash(j, f.upload(j, "esp8266", app), "")
	jigtest.Eventually(t, "esptool writes", func() bool { return fileExists(f.dir, "hanging") })
	count := func() int { f.mu.Lock(); defer f.mu.Unlock(); return f.opens }
	before := count()
	j.Stop()
	dirs := strings.Fields(f.read("tmp"))
	if last := dirs[len(dirs)-1]; !fileExists(last) {
		t.Fatal("the flash ended before the service did, so this test shows nothing")
	} else {
		jigtest.Eventually(t, "the flash is over", func() bool { return !fileExists(last) })
	}
	time.Sleep(300 * time.Millisecond)
	if after := count(); after != before {
		t.Fatalf("the port was opened %d more times after the service had stopped", after-before)
	}
}

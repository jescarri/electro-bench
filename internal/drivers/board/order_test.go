package board_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
)

type timelineEvent struct {
	Seq    int64
	At     time.Time
	Source string
	Type   string
	Data   map[string]any
}

func TestAPromptIsOnTheTimelineBeforeItsAnswer(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	j := jig.Take()
	mini.print(t, "prompt> ")
	j.Observe("serial.wait", `{"pattern":"prompt> "}`, nil)
	arrived := time.Now()
	time.Sleep(100 * time.Millisecond)
	j.Observe("serial.write", `{"text":"yes","newline":true}`, nil)
	var out struct{ Events []timelineEvent }
	j.Observe("run.timeline", "", &out)
	prompt := -1
	for i, e := range out.Events {
		if e.Source == "serial" && e.Data["text"] == "prompt> " {
			prompt = i
			at, err := time.Parse(time.RFC3339, e.Data["received_at"].(string))
			if err != nil || at.After(arrived) || arrived.Sub(at) > time.Second {
				t.Errorf("received_at is %v, but it arrived before %v (%v)", at, arrived, err)
			}
		}
		if e.Type == "operation" && e.Data["operation"] == "serial.write" {
			if prompt < 0 {
				t.Fatalf("the write comes before the prompt: %+v", out.Events)
			}
			return
		}
	}
	t.Fatalf("no write on the timeline: %+v", out.Events)
}

func TestASecretWrittenToTheBoardIsNotRecorded(t *testing.T) {
	b := newBench(t)
	b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	j := jig.Take()
	j.Observe("serial.write", `{"secret":"hunter2-hunter2","newline":true}`, nil)
	if r := j.Op("serial.write", `{"secret":"hunter2-hunter2","text":"x"}`); r.Status != 400 {
		t.Errorf("a secret and a text together: %s", r.Body)
	}
	j.Observe("hold.release", "", nil)
	saved, _ := filepath.Glob(filepath.Join(jig.DataDir, "runs", "*", "timeline.jsonl"))
	if len(saved) != 1 {
		t.Fatal(saved)
	}
	content, _ := os.ReadFile(saved[0])
	if !strings.Contains(string(content), "serial.write") {
		t.Fatal("the write is not on the timeline")
	}
	for _, s := range []string{"hunter2", base64.StdEncoding.EncodeToString([]byte("hunter2-hunter2"))} {
		if strings.Contains(string(content), s) {
			t.Errorf("%s is on the timeline", s)
		}
	}
}

func TestHealthSaysWhyFlashingDoesNotWork(t *testing.T) {
	f := newFlashBench(t, core.Options{})
	if err := os.Remove(filepath.Join(f.dir, "esptool")); err != nil {
		t.Fatal(err)
	}
	if r := f.jig.Op("health", ""); !strings.Contains(r.Body, `"reason":"The jig cannot flash`) {
		t.Fatal(r.Body)
	}
}

func TestJobsAreListed(t *testing.T) {
	f := newFlashBench(t, core.Options{})
	j := f.jig.Take()
	started := f.flash(j, f.upload(j, "esp8266", app), "")
	j.Observe("job.wait", `{"job":"`+started.Job+`"}`, nil)
	var out struct{ Jobs []job }
	j.Observe("job.list", "", &out)
	if len(out.Jobs) != 1 || out.Jobs[0].Job != started.Job || out.Jobs[0].State != "succeeded" {
		t.Fatalf("%+v", out)
	}
}

func TestASpeedTheAdapterCannotReachIsRefused(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	j := jig.Take()
	if r := j.Op("serial.baud", `{"baud":3999999}`); r.Status != 503 || r.Error.Code != "baud_not_possible" || !strings.Contains(r.Error.Reason, "1000000") {
		t.Errorf("%d %s", r.Status, r.Body)
	}
	if s := b.speed(mini); s != 74880 {
		t.Errorf("the port stays at %d", s)
	}
	j.Observe("serial.baud", `{"baud":115200}`, nil)
}

func TestAnEchoedSecretIsNotOnTheTimelineInAnyForm(t *testing.T) {
	const secret = "hunter2-hunter2"
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	j := jig.Take()
	j.Observe("serial.write", `{"secret":"`+secret+`","newline":true}`, nil)
	mini.print(t, "\xff pass="+secret+"\r\n") // not all text, so its bytes are recorded too
	mini.print(t, "again hunter2-")
	j.Observe("serial.wait", `{"pattern":"again hunter2-"}`, nil)
	j.Observe("serial.write", `{"text":"x"}`, nil) // would split the line in the middle of the secret
	mini.print(t, "hunter2 end\r\nlast hunter2-hun")
	j.Observe("serial.wait", `{"pattern":"last hunter2-hun"}`, nil)
	j.Observe("hold.release", "", nil)
	saved, _ := filepath.Glob(filepath.Join(jig.DataDir, "runs", "*", "timeline.jsonl"))
	content, _ := os.ReadFile(saved[0])
	lines := 0
	for _, l := range strings.Split(strings.TrimSpace(string(content)), "\n") {
		var e timelineEvent
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatal(err)
		}
		if e.Source != "serial" {
			continue
		}
		lines++
		text, _ := e.Data["text"].(string)
		coded, _ := e.Data["base64"].(string)
		raw, _ := base64.StdEncoding.DecodeString(coded)
		if strings.Contains(text+string(raw), "hun") {
			t.Errorf("part of the secret is in %s", l)
		}
	}
	if lines != 3 {
		t.Errorf("%d lines, not 3: %s", lines, content)
	}
}

func TestATimeLimitDoesNotHideWhatIsInTheLogAlready(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	go func() {
		for range 200 {
			mini.print(t, strings.Repeat("some output of the board\n", 100))
		}
		mini.print(t, "ready\n")
	}()
	jig.Observe("serial.wait", `{"pattern":"ready","from":0}`, nil)
	var w waited
	jig.Observe("serial.wait", `{"pattern":"ready","from":0,"timeout_ms":1}`, &w)
	if !w.Matched {
		t.Fatalf("%+v", w)
	}
}

func TestAPromptAtTheEndOfTheOutputIsFoundSoon(t *testing.T) {
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	mini.print(t, "login: ")
	began := time.Now()
	var w waited
	jig.Observe("serial.wait", `{"pattern":"login: $","from":0,"timeout_ms":20000}`, &w)
	if took := time.Since(began); !w.Matched || took > 5*time.Second {
		t.Fatalf("after %v: %+v", took, w)
	}
}

func TestChangingTheSpeedWhileTheBoardIsPluggedInAndOut(t *testing.T) {
	b := newBench(t)
	b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	j := jig.Take()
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
				if r := j.Op("serial.baud", `{"baud":0}`); r.Status == 500 {
					t.Errorf("%s", r.Body)
					return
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
	connected(t, jig)
}

func TestAnAdapterThatLosesItsSpeedWhileOpeningGetsItAgain(t *testing.T) {
	for _, printing := range []bool{true, false} {
		b := newBench(t)
		mini := b.plug("1-1.1")
		mini.forgets = true
		if printing {
			mini.print(t, "boot output\r\n")
		}
		connected(t, b.start())
		if s := b.speed(mini); s != 74880 {
			t.Errorf("printing=%v: the adapter runs at %d baud", printing, s)
		}
	}
}

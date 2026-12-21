package httpapi_test

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
)

type event struct {
	Seq          int64
	At           string
	Source, Type string
	Data         map[string]any
}

func (j *jig) timeline(input string) []event {
	j.t.Helper()
	var out struct{ Events []event }
	r := j.op("run.timeline", input)
	if err := json.Unmarshal(r.Raw, &out); err != nil {
		j.t.Fatalf("%v: %s", err, r.body)
	}
	return out.Events
}

func TestOperationsAndTheirResultsAreOnTheTimeline(t *testing.T) {
	holder := startJig(t, core.Options{}, lamp{err: core.Fail("lamp_unplugged", "no lamp")}).take()
	holder.op("lamp.set", `{"level":3,"password":"hunter2-hunter2"}`)
	var got []string
	for i, e := range holder.timeline("") {
		if e.Seq != int64(i)+1 || !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`).MatchString(e.At) {
			t.Fatalf("event %d is %+v", i, e)
		}
		b, _ := json.Marshal(e.Data)
		got = append(got, e.Source+" "+e.Type+" "+string(b))
	}
	want := []string{
		`core run_start `,
		`core safe_state {"driver":"lamp","safe":true,"why":"run_start"}`,
		`core operation {"client":"agent","input":{"level":3,"password":"[secret]"},"operation":"lamp.set"}`,
		`core result {"error":{"code":"lamp_unplugged","reason":"no lamp","retryable":true},"ok":false,"operation":"lamp.set","operation_seq":3}`,
		`core operation {"client":"agent","input":{},"operation":"run.timeline"}`,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events: %s", len(got), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("event %d: got  %s\n         want %s", i+1, got[i], want[i])
		}
	}
	if part := holder.timeline(`{"after":1,"limit":2}`); len(part) != 2 || part[0].Seq != 2 {
		t.Fatalf("after 1, limit 2: %+v", part)
	}
}

func TestTheTimelineNeverGoesBackWhenTheSystemClockDoes(t *testing.T) {
	var mu sync.Mutex
	wall, mono := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC), time.Duration(0)
	step := func(w, m time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		wall, mono = wall.Add(w), mono+m
	}
	clock := core.ClockFrom(
		func() time.Time { mu.Lock(); defer mu.Unlock(); return wall },
		func() time.Duration { mu.Lock(); defer mu.Unlock(); return mono })
	jig := startJig(t, core.Options{Clock: clock}, lamp{})
	holder := jig.take()
	step(-24*time.Hour, 1500*time.Millisecond) // the system clock is set back a day
	r := holder.op("lamp.set", `{"level":1}`)
	if r.At != "2026-12-21T01:00:01.500Z" {
		t.Fatalf("the result is at %s", r.At)
	}
	last := ""
	for _, e := range holder.timeline("") {
		if e.At < last {
			t.Fatalf("%s comes after %s", e.At, last)
		}
		last = e.At
	}
	holder.op("hold.release", "")
	step(48*time.Hour, 0) // set forward between runs: the next run has the right time
	if id := jig.take().run; !strings.HasPrefix(id, "20261222T010000") {
		t.Fatalf("the next run is %s", id)
	}
}

// download returns the files of a run's record.
func (j *jig) download(id string) map[string]string {
	j.t.Helper()
	req, _ := http.NewRequest("GET", j.url+"/v1/runs/"+id+"/record", nil)
	req.Header.Set("Authorization", "Bearer "+j.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		j.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		j.t.Fatalf("record: %d %s", resp.StatusCode, b)
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		j.t.Fatal(err)
	}
	files := map[string]string{}
	for tr := tar.NewReader(zr); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			j.t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			j.t.Fatal(err)
		}
		files[strings.TrimPrefix(h.Name, id+"/")] = string(b)
	}
}

func TestTheRecordSurvivesARestartAndHoldsNoSecrets(t *testing.T) {
	const secret = "hunter2-hunter2"
	dir := t.TempDir()
	jig := startJig(t, core.Options{DataDir: dir}, lamp{err: errors.New("lampd: bad key " + secret)})
	holder := jig.take()
	holder.op("lamp.set", `{"level":1,"password":"`+secret+`"}`)
	if r := holder.do("GET", "/v1/runs/"+holder.run+"/record", ""); r.status != 409 || r.Error.Code != "run_active" {
		t.Fatalf("record of the current run: %s", r.body)
	}
	holder.op("hold.release", "")
	before := jig.download(holder.run)
	jig.stop()

	jig = startJig(t, core.Options{DataDir: dir}, lamp{})
	files := jig.download(holder.run)
	if len(files) != 2 || files["timeline.jsonl"] != before["timeline.jsonl"] || files["run.json"] != before["run.json"] {
		t.Fatalf("after the restart: %v", files)
	}
	if !strings.Contains(files["run.json"], `"end_reason": "released"`) || !strings.Contains(files["timeline.jsonl"], `"type":"run_end"`) {
		t.Fatalf("incomplete record: %v", files)
	}
	for name, content := range files {
		if strings.Contains(content, secret) || strings.Contains(content, holder.token) {
			t.Errorf("a secret is in %s: %s", name, content)
		}
	}
	for _, id := range []string{"nope", "..", "..%2f..%2fetc", "20260101T000000-00000000"} {
		if r := jig.do("GET", "/v1/runs/"+id+"/record", ""); r.status != 404 {
			t.Errorf("record of %q: %d %s", id, r.status, r.body)
		}
	}
}

func TestARunLeftOpenByACrashIsMarked(t *testing.T) {
	dir := t.TempDir()
	const id = "20260101T000000-0123abcd"
	if err := os.MkdirAll(filepath.Join(dir, "runs", id), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "runs", id, "run.json"), []byte(`{"run":"`+id+`","holder":"x","started":"2026-01-01T00:00:00.000Z","bundles":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := startJig(t, core.Options{DataDir: dir}).op("run.list", "")
	if !strings.Contains(r.body, `"end_reason":"service_crashed"`) {
		t.Fatal(r.body)
	}
}

func TestTheOldestRunsAreDeletedAboveTheLimitButNeverTheCurrentOne(t *testing.T) {
	jig := startJig(t, core.Options{DiskLimit: 1}, lamp{}) // every run is above it
	holder := jig.take()
	holder.op("lamp.set", `{"level":1}`)
	if n := len(holder.timeline("")); n < 4 {
		t.Fatalf("the current run has only %d events", n)
	}
	holder.op("hold.release", "")
	if r := jig.op("run.list", ""); strings.Contains(r.body, holder.run) {
		t.Fatalf("the run was kept: %s", r.body)
	}

	jig = startJig(t, core.Options{DiskLimit: 1600}, lamp{})
	var ids []string
	for range 4 {
		h := jig.take()
		h.op("hold.release", "")
		ids = append(ids, h.run)
		time.Sleep(5 * time.Millisecond) // so that the files differ in age
	}
	body := jig.op("run.list", "").body
	if strings.Contains(body, ids[0]) || !strings.Contains(body, ids[3]) {
		t.Fatalf("want the oldest gone and the newest kept: %s", body)
	}
}

func TestAFullDiskIsAJigErrorAndNothingIsDone(t *testing.T) {
	var mu sync.Mutex
	full, did := false, false
	var timeline *os.File
	devFull, err := os.OpenFile("/dev/full", os.O_RDWR, 0) // every write fails with "no space left on device"
	if err != nil {
		t.Skip("needs /dev/full:", err)
	}
	jig := startJig(t, core.Options{OpenFile: func(name string, flag int, perm fs.FileMode) (*os.File, error) {
		mu.Lock()
		defer mu.Unlock()
		if full {
			return os.OpenFile("/dev/full", os.O_RDWR, 0)
		}
		f, err := os.OpenFile(name, flag, perm)
		if strings.HasSuffix(name, "timeline.jsonl") {
			timeline = f
		}
		return f, err
	}}, witness{&did})
	setFull := func(v bool) { mu.Lock(); defer mu.Unlock(); full = v }

	setFull(true)
	if r := jig.op("hold.take", ""); r.status != 503 || r.Error.Code != "disk_full" {
		t.Fatalf("take: %s", r.body)
	}
	if r := jig.op("health", ""); !strings.Contains(r.body, `{"name":"storage","usable":false`) {
		t.Fatalf("health: %s", r.body)
	}
	if r := jig.op("hold.status", ""); r.observed(t)["held"] != false {
		t.Fatalf("a failed take left the jig held: %s", r.body)
	}
	setFull(false)
	holder := jig.take()
	if r := holder.op("witness.act", ""); !r.OK || !did {
		t.Fatalf("after space is back: %s", r.body)
	}

	// The disk fills up during the run.
	did = false
	if err := syscall.Dup3(int(devFull.Fd()), int(timeline.Fd()), 0); err != nil {
		t.Fatal(err)
	}
	if r := holder.op("witness.act", ""); r.status != 503 || r.Error.Code != "disk_full" || did {
		t.Fatalf("with a full disk: did=%v, %s", did, r.body)
	}
}

type witness struct{ did *bool }

func (witness) Name() string                       { return "witness" }
func (witness) Health(context.Context) core.Health { return core.Health{Usable: true} }
func (witness) Safe(context.Context) error         { return nil }
func (w witness) Operations() []core.Operation {
	return []core.Operation{core.Op("witness.act", "Act.", func(context.Context, *core.Call, struct{}) (struct{}, error) {
		*w.did = true
		return struct{}{}, nil
	}, core.Hold)}
}

func TestTheTimelineCanBeFollowedLiveThroughAnHTTPSProxy(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{})
	target, _ := url.Parse(jig.url)
	forward := httputil.NewSingleHostReverseProxy(target)
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Without this, Go's proxy sometimes breaks its connection to the jig when the answer starts before
		// the proxy has noticed the end of the request body.
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			t.Error(err)
		}
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	holder := jig.take()

	req, _ := http.NewRequest("POST", proxy.URL+"/v1/ops/run.follow", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+jig.token)
	resp, err := proxy.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	lines := make(chan string, 100)
	go func() {
		defer close(lines)
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			lines <- sc.Text()
		}
	}()
	wait := func(part string) {
		t.Helper()
		for timeout := time.After(5 * time.Second); ; {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("the stream ended before %s", part)
				}
				if strings.Contains(l, part) {
					return
				}
			case <-timeout:
				t.Fatalf("%s did not arrive while the stream was open", part)
			}
		}
	}
	wait(`"type":"run_start"`)
	wait(`"heartbeat":true`)
	holder.op("lamp.set", `{"level":7}`)
	wait(`"level":7`)
	holder.op("hold.release", "")
	wait(`"type":"run_end"`)
	select {
	case _, open := <-lines:
		if open {
			t.Fatal("something came after the end of the run")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end with the run")
	}
}

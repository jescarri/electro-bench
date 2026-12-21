package httpapi_test

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
)

// follow runs a stream operation as this client and returns its lines.
func (j *jig) follow(name, input string) <-chan string {
	j.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	j.t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.url+"/v1/ops/"+name, strings.NewReader(input))
	if err != nil {
		j.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+j.token)
	if j.run != "" {
		req.Header.Set("Jig-Run", j.run)
	}
	lines := make(chan string, 1000)
	go func() {
		defer close(lines)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		defer func() { _ = resp.Body.Close() }()
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			lines <- sc.Text()
		}
	}()
	return lines
}

func TestAStreamWithNothingToSayStillSendsHeartbeats(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{})
	jig.take()
	select {
	case l := <-jig.follow("run.follow", `{"after":100}`):
		if !strings.Contains(l, `"heartbeat":true`) {
			t.Fatal(l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no heartbeat")
	}
}

func TestTheHolderSeesTheEndOfItsOwnRun(t *testing.T) {
	slow := func(context.Context) error { time.Sleep(100 * time.Millisecond); return nil }
	jig := startJig(t, core.Options{}, lamp{safe: slow})
	holder := jig.take()
	lines := holder.follow("run.follow", "")
	if l := <-lines; !strings.Contains(l, "run_start") {
		t.Fatal(l)
	}
	holder.op("hold.release", "")
	last := ""
	for timeout := time.After(5 * time.Second); ; {
		select {
		case l, open := <-lines:
			if open {
				last = l
				continue
			}
			if !strings.Contains(last, `"type":"run_end"`) {
				t.Fatalf("the stream ended with %s", last)
			}
			return
		case <-timeout:
			t.Fatal("the stream did not end with the run")
		}
	}
}

func TestAnotherTokenCannotUseTheHoldersRunID(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{})
	holder := jig.take()
	token, err := jig.tokens.Create("other")
	if err != nil {
		t.Fatal(err)
	}
	other := *holder
	other.token = token
	for op, input := range map[string]string{"lamp.set": `{"level":2}`, "hold.release": ""} {
		if r := other.op(op, input); r.status != 409 || r.Error.Code != "held" {
			t.Errorf("%s: %d %s", op, r.status, r.body)
		}
	}
	if r := other.op("hold.status", ""); r.observed(t)["yours"] != false {
		t.Errorf("hold.status: %s", r.body)
	}
	if r := holder.op("lamp.set", `{"level":1}`); !r.OK {
		t.Errorf("the holder lost the jig: %s", r.body)
	}
}

func TestARefusedRequestIsOnTheTimelineAndRenewsTheHold(t *testing.T) {
	clock := newFakeClock()
	jig := startJig(t, core.Options{Clock: clock, UploadLimit: 10}, lamp{})
	holder := jig.take()
	clock.advance(9 * time.Minute)
	if r := holder.op("lamp.set", `{"power":"hunter2"}`); r.status != 400 {
		t.Fatal(r.body)
	}
	clock.advance(9 * time.Minute)
	if r := holder.do(http.MethodPut, "/v1/bundles", strings.Repeat("x", 11)); r.status != 413 {
		t.Fatal(r.body)
	}
	clock.advance(9 * time.Minute)
	if r := holder.op("lamp.set", `{"level":1}`); !r.OK {
		t.Fatalf("the hold was not renewed: %s", r.body)
	}
	body := holder.op("run.timeline", "").body
	for _, want := range []string{`"code":"invalid_input"`, `"code":"too_large"`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in %s", want, body)
		}
	}
	if strings.Contains(body, "hunter2") {
		t.Error("the refused input is on the timeline")
	}
}

func TestALabelTellsHoldersWithOneTokenApart(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{})
	if r := jig.op("hold.take", `{"label":"night build"}`); !r.OK {
		t.Fatal(r.body)
	}
	if r := jig.op("hold.take", ""); r.Error.Details["holder"] != "agent (night build)" {
		t.Fatal(r.body)
	}
}

func TestAnImageOffsetNearTheLargestNumberIsRefused(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{}).take()
	m := manifest("x")
	m.content = strings.Replace(m.content, `"offset":4096`, `"offset":9223372036854775807`, 1)
	if !strings.Contains(m.content, "9223372036854775807") {
		t.Fatalf("the manifest did not change: %s", m.content)
	}
	b := archive(t, m)
	r := jig.do(http.MethodPut, "/v1/bundles", string(b))
	if r.status != 400 || r.Error.Code != "invalid_bundle" || !strings.Contains(r.Error.Reason, "offset") {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

func TestOnAFullDiskTheHolderCanStillLetGo(t *testing.T) {
	disk := &fullDisk{}
	reached := 0
	jig := startJig(t, core.Options{OpenFile: disk.open}, lamp{safe: func(context.Context) error { reached++; return nil }})
	holder := jig.take()
	disk.fill(t)
	before := reached
	if r := holder.op("lamp.set", `{"level":1}`); r.Error.Code != "disk_full" {
		t.Fatalf("a change that cannot be recorded: %s", r.body)
	}
	if r := holder.op("health", ""); !r.OK {
		t.Errorf("health: %s", r.body)
	}
	if r := holder.op("hold.release", ""); !r.OK || reached != before+1 {
		t.Fatalf("release: %s, %d times in the safe state", r.body, reached-before)
	}
	disk.empty()
	if r := jig.op("hold.take", ""); !r.OK {
		t.Fatalf("take after the release: %s", r.body)
	}
	// The end of the first run is saved now that there is room.
	var list struct{ Runs []core.RunInfo }
	if err := json.Unmarshal(jig.op("run.list", "").Raw, &list); err != nil || list.Runs[0].ID != holder.run || list.Runs[0].Ended == nil {
		t.Fatalf("%v %+v", err, list)
	}
}

// fullDisk is a file system that can run out of space.
type fullDisk struct {
	mu    sync.Mutex
	full  bool
	files []*os.File
}

func (d *fullDisk) open(name string, flag int, perm fs.FileMode) (*os.File, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.full {
		return os.OpenFile("/dev/full", os.O_RDWR, 0)
	}
	f, err := os.OpenFile(name, flag, perm)
	if strings.HasSuffix(name, "timeline.jsonl") {
		d.files = append(d.files, f)
	}
	return f, err
}

func (d *fullDisk) fill(t *testing.T) {
	t.Helper()
	devFull, err := os.OpenFile("/dev/full", os.O_RDWR, 0)
	if err != nil {
		t.Skip("needs /dev/full:", err)
	}
	defer func() { _ = devFull.Close() }()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.full = true
	for _, f := range d.files {
		if err := syscall.Dup3(int(devFull.Fd()), int(f.Fd()), 0); err != nil {
			t.Fatal(err)
		}
	}
}

func (d *fullDisk) empty() { d.mu.Lock(); defer d.mu.Unlock(); d.full = false }

// bell is a driver whose job takes until it is told to end.
type bell struct{ end chan struct{} }

func (bell) Name() string                       { return "bell" }
func (bell) Health(context.Context) core.Health { return core.Health{Usable: true} }
func (bell) Safe(context.Context) error         { return nil }
func (b bell) Operations() []core.Operation {
	return []core.Operation{core.JobOp("bell.ring", "Ring.", func(context.Context, *core.Call, struct{}) (func(context.Context, *core.Job) (lampOut, error), error) {
		return func(context.Context, *core.Job) (lampOut, error) { <-b.end; return lampOut{5}, nil }, nil
	})}
}

func TestAJobThatEndsOnAFullDiskKeepsItsResult(t *testing.T) {
	disk := &fullDisk{}
	b := bell{make(chan struct{})}
	dir := t.TempDir()
	jig := startJig(t, core.Options{OpenFile: disk.open, DataDir: dir}, b)
	id := jig.take().op("bell.ring", "").observed(t)["job"].(string)
	disk.fill(t)
	close(b.end)
	jig.op("job.wait", `{"job":"`+id+`"}`)
	for _, op := range []string{"job.status", "job.wait"} {
		if r := jig.op(op, `{"job":"`+id+`"}`); !strings.Contains(r.body, `"state":"succeeded"`) || !strings.Contains(r.body, `"level":5`) {
			t.Errorf("%s: %s", op, r.body)
		}
	}
	if r := jig.op("job.list", ""); !strings.Contains(r.body, `"state":"succeeded"`) {
		t.Errorf("job.list: %s", r.body)
	}
	// There is room again before the service restarts.
	disk.empty()
	jig.stop()
	again := startJig(t, core.Options{DataDir: dir}, b)
	if r := again.op("job.status", `{"job":"`+id+`"}`); !strings.Contains(r.body, `"state":"succeeded"`) {
		t.Errorf("after a restart: %s", r.body)
	}
	if r := again.op("run.list", ""); strings.Contains(r.body, "service_crashed") {
		t.Errorf("after a restart: %s", r.body)
	}
}

func TestFollowingTheRunKeepsTheHold(t *testing.T) {
	clock := newFakeClock()
	jig := startJig(t, core.Options{Clock: clock}, lamp{})
	holder := jig.take()
	<-holder.follow("run.follow", "")
	clock.advance(time.Hour)
	time.Sleep(500 * time.Millisecond) // more than two rounds of the expiry check
	if r := jig.op("hold.take", ""); r.Error.Code != "held" {
		t.Fatalf("the hold expired: %s", r.body)
	}
}

func TestRevokingATokenEndsItsUpload(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{}).take()
	body, w := io.Pipe()
	req, _ := http.NewRequest(http.MethodPut, jig.url+"/v1/bundles", body)
	req.Header.Set("Authorization", "Bearer "+jig.token)
	req.Header.Set("Jig-Run", jig.run)
	status := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			status <- 0
			return
		}
		_ = resp.Body.Close()
		status <- resp.StatusCode
	}()
	defer func() { _ = w.Close() }()
	data := good(t, strings.Repeat("x", 100000))
	_, _ = w.Write(data[:1000])
	if err := jig.tokens.Revoke("agent"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	go func() { _, _ = w.Write(data[1000:]); _ = w.Close() }()
	select {
	case s := <-status:
		if s != 401 && s != 0 {
			t.Fatalf("the upload ended with %d", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the upload goes on")
	}
}

func TestManyClientsAtOnce(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{})
	holder := jig.take()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if r := jig.op("health", ""); !strings.Contains(r.body, `{"name":"storage","usable":true`) {
				t.Errorf("health: %s", r.body)
			}
		})
		wg.Go(func() {
			if r := holder.do(http.MethodPut, "/v1/bundles", string(good(t, strings.Repeat("x", i+1)))); !r.OK {
				t.Errorf("upload: %s", r.body)
			}
		})
	}
	wg.Wait()
	holder.op("hold.release", "")
	var list struct{ Runs []core.RunInfo }
	if err := json.Unmarshal(jig.op("run.list", "").Raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Runs) != 1 || len(list.Runs[0].Bundles) != 20 || list.Runs[0].Ended == nil {
		t.Fatalf("%+v", list)
	}
}

func TestASparseArchiveIsRefused(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{}).take()
	const size = 1 << 20
	zeros := strings.Repeat("\x00", size)
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	m := manifest(zeros)
	_ = w.WriteHeader(&tar.Header{Name: m.name, Mode: 0o644, Size: int64(len(m.content))})
	_, _ = w.Write([]byte(m.content))
	_ = w.Flush()
	// Go's writer refuses to make sparse files, so the PAX header is written by hand: format 0.1, no data.
	records := ""
	for _, kv := range []string{"GNU.sparse.size=" + strconv.Itoa(size), "GNU.sparse.numblocks=1", "GNU.sparse.map=" + strconv.Itoa(size) + ",0"} {
		n := len(kv) + 4
		if n > 99 {
			t.Fatal("record too long")
		}
		records += fmt.Sprintf("%d %s\n", n, kv)
	}
	raw := func(name string, kind byte, content string) {
		var one bytes.Buffer
		o := tar.NewWriter(&one)
		if err := o.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		_, _ = o.Write([]byte(content))
		_ = o.Flush()
		h := one.Bytes()
		h[156] = kind
		copy(h[148:156], "        ")
		sum := 0
		for _, c := range h[:512] {
			sum += int(c)
		}
		copy(h[148:156], fmt.Sprintf("%06o\x00 ", sum))
		b.Write(h)
	}
	raw("pax", 'x', records)
	raw("0x1000.bin", '0', "")
	b.Write(make([]byte, 1024))
	r := jig.do(http.MethodPut, "/v1/bundles", b.String())
	if r.status != 400 || r.Error.Code != "invalid_bundle" || !strings.Contains(r.Error.Reason, "sparse") {
		t.Fatalf("%d bytes became %d: %d %s", b.Len(), size, r.status, r.body)
	}
}

func TestASecondServiceDoesNotTouchTheFirstOnesUploads(t *testing.T) {
	dir := t.TempDir()
	startJig(t, core.Options{DataDir: dir}, lamp{})
	upload := filepath.Join(dir, "tmp", "upload-1")
	if err := os.Mkdir(upload, 0o700); err != nil {
		t.Fatal(err)
	}
	second, err := core.New(core.Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Start(); err == nil {
		t.Fatal("two services use one folder")
	}
	if _, err := os.Stat(upload); err != nil {
		t.Fatal(err)
	}
}

func TestRevokingATokenEndsItsStreams(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{})
	lines := jig.take().follow("run.follow", "")
	<-lines
	if err := jig.tokens.Revoke("agent"); err != nil {
		t.Fatal(err)
	}
	last := ""
	for timeout := time.After(5 * time.Second); ; {
		select {
		case l, open := <-lines:
			if open {
				last = l
				continue
			}
			if !strings.Contains(last, `"code":"unauthorized"`) || !strings.Contains(last, `"status":401`) {
				t.Fatalf("the stream ended with %s", last)
			}
			return
		case <-timeout:
			t.Fatal("the stream goes on")
		}
	}
}

func TestAPathThatIsNotCleanIsAJigError(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{})
	for _, path := range []string{"//v1/ops", "/v1/../v1/ops", "/v1/./ops", "/v1/ops/"} {
		if r := jig.do(http.MethodGet, path, ""); r.status != 404 || r.Error.Code != "unknown_path" {
			t.Errorf("%s: %d %s", path, r.status, r.body)
		}
	}
}

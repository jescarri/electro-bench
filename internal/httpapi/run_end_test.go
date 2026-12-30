package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
)

// client is another name for jig, for where a variable hides it.
type client = jig

// gate is a driver whose safe state waits while the gate is shut.
type gate struct {
	lamp
	mu      sync.Mutex
	shut    chan struct{} // closed when the gate opens; nil while it is open
	waiting chan struct{} // one entry for each safe state that waits
}

func newGate() *gate {
	g := &gate{waiting: make(chan struct{}, 100)}
	g.safe = func(context.Context) error {
		g.mu.Lock()
		shut := g.shut
		g.mu.Unlock()
		if shut != nil {
			g.waiting <- struct{}{}
			<-shut
		}
		return nil
	}
	return g
}

// close shuts the gate until the returned function is called.
func (g *gate) close(t *testing.T) (open func()) {
	shut := make(chan struct{})
	g.mu.Lock()
	g.shut = shut
	g.mu.Unlock()
	open = sync.OnceFunc(func() {
		g.mu.Lock()
		g.shut = nil
		g.mu.Unlock()
		close(shut)
	})
	t.Cleanup(open)
	return open
}

func (g *gate) wait(t *testing.T) {
	t.Helper()
	select {
	case <-g.waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("no driver was asked for its safe state")
	}
}

// takeUntil asks for the hold as a client that goes away when leave is called.
func (j *jig) takeUntil() (leave func()) {
	j.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.url+"/v1/ops/hold.take", nil)
	if err != nil {
		j.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+j.token)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	leave = func() {
		cancel()
		<-done
		time.Sleep(100 * time.Millisecond) // the server notices that the connection is closed
	}
	j.t.Cleanup(func() { cancel(); <-done })
	return leave
}

func (j *jig) runs() []core.RunInfo {
	j.t.Helper()
	var out struct{ Runs []core.RunInfo }
	if err := json.Unmarshal(j.op("run.list", "").Raw, &out); err != nil {
		j.t.Fatal(err)
	}
	return out.Runs
}

func TestAClientThatIsGoneGetsNoRun(t *testing.T) {
	clock, g := newFakeClock(), newGate()
	jig := startJig(t, core.Options{Clock: clock}, g)
	jig.take()
	open := g.close(t)
	clock.advance(10 * time.Minute)
	g.wait(t) // the expired run ends, so the next one must wait
	leave := jig.takeUntil()
	time.Sleep(100 * time.Millisecond) // the request arrives
	leave()
	open()
	eventually(t, "the expired run is over", func() bool { return jig.runs()[0].Ended != nil })
	time.Sleep(200 * time.Millisecond)
	if runs := jig.runs(); len(runs) != 1 {
		t.Fatalf("a run started for nobody: %+v", runs)
	}
	jig.take() // and the jig is free
}

func TestAClientThatGoesDuringTheSafeStateLosesItsRun(t *testing.T) {
	for name, revoke := range map[string]bool{"the connection closes": false, "the token is revoked": true} {
		t.Run(name, func(t *testing.T) {
			g := newGate()
			jig := startJig(t, core.Options{}, g)
			other := *jig
			var err error
			if other.token, err = jig.tokens.Create("other"); err != nil {
				t.Fatal(err)
			}
			open := g.close(t)
			leave := other.takeUntil()
			g.wait(t)
			if revoke {
				if err := jig.tokens.Revoke("other"); err != nil {
					t.Fatal(err)
				}
				time.Sleep(1200 * time.Millisecond) // the token is checked every second
			} else {
				leave()
			}
			open()
			eventually(t, "the run is over", func() bool { return jig.runs()[0].Ended != nil })
			if got := jig.runs()[0].EndReason; got != "client_gone" {
				t.Fatalf("the run ended because of %q", got)
			}
			events := jig.timeline(`{"run":"` + jig.runs()[0].ID + `"}`)
			if last := events[len(events)-1]; last.Type != "run_end" || last.Data["reason"] != "client_gone" {
				t.Fatalf("the timeline ends with %+v", last)
			}
			jig.take()
		})
	}
}

func TestAServiceThatStopsWhileARunStartsIsTheReasonOfItsEnd(t *testing.T) {
	data := t.TempDir()
	g := newGate()
	jig := startJig(t, core.Options{DataDir: data}, g)
	open := g.close(t)
	jig.takeUntil()
	g.wait(t)
	stopped := make(chan struct{})
	go func() { defer close(stopped); jig.stop() }()
	time.Sleep(100 * time.Millisecond)
	open()
	<-stopped
	if runs := startJig(t, core.Options{DataDir: data}).runs(); len(runs) != 1 || runs[0].EndReason != "service_stopped" {
		t.Fatalf("%+v", runs)
	}
}

func TestTheHoldsStatusWhileARunEnds(t *testing.T) {
	for _, how := range []string{"released", "expired"} {
		t.Run(how, func(t *testing.T) {
			clock, g := newFakeClock(), newGate()
			jig := startJig(t, core.Options{Clock: clock}, g)
			holder := jig.take()
			status := func() map[string]any { return jig.op("hold.status", "").observed(t) }
			if s := status(); s["held"] != true || s["ending"] == true || s["expires_at"] == nil {
				t.Fatalf("while held: %v", s)
			}
			open := g.close(t)
			done := make(chan struct{})
			if how == "released" {
				go func() { defer close(done); holder.op("hold.release", "") }()
			} else {
				close(done)
				clock.advance(10 * time.Minute)
			}
			g.wait(t)
			s := status()
			if _, has := s["expires_at"]; s["held"] != true || s["ending"] != true || has {
				t.Errorf("while it ends: %v", s)
			}
			open()
			<-done
			eventually(t, "the jig is free", func() bool { return status()["held"] == false })
			if s := status(); s["ending"] == true {
				t.Errorf("afterwards: %v", s)
			}
		})
	}
}

// timelines keeps the timeline files that the core opened.
type timelines struct {
	mu    sync.Mutex
	files []*os.File
}

func (l *timelines) open(name string, flag int, perm fs.FileMode) (*os.File, error) {
	f, err := os.OpenFile(name, flag, perm) // #nosec G304 -- in the test's folder
	if err == nil && filepath.Base(name) == "timeline.jsonl" {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.files = append(l.files, f)
	}
	return f, err
}

func (l *timelines) closed(i int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err := l.files[i].Stat()
	return errors.Is(err, os.ErrClosed)
}

func TestATimelineFileIsClosedAfterTheRunAndItsLastReader(t *testing.T) {
	var opened timelines
	talker := &talker{}
	jig := startJig(t, core.Options{OpenFile: opened.open}, talker)
	jig.take().op("hold.release", "")
	if !opened.closed(0) {
		t.Error("the file of a run without readers is still open after the run")
	}

	holder := jig.take()
	for range 6 { // more than fits in the connection of a client that does not read
		talker.core.Event("talker", "said", map[string]any{"text": strings.Repeat("x", 1<<20)})
	}
	req, err := http.NewRequest(http.MethodPost, jig.url+"/v1/ops/run.follow", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+jig.token)
	small := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err == nil {
			err = conn.(*net.TCPConn).SetReadBuffer(64 << 10)
		}
		return conn, err
	}}
	defer small.CloseIdleConnections()
	resp, err := (&http.Client{Transport: small}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	holder.op("hold.release", "")
	if opened.closed(1) {
		t.Fatal("the file is closed although someone still reads it")
	}
	last := ""
	for r := bufio.NewReader(resp.Body); ; {
		line, err := r.ReadString('\n')
		if err != nil {
			break
		}
		if !strings.Contains(line, "heartbeat") {
			last = line
		}
	}
	if !strings.Contains(last, `"type":"run_end"`) {
		t.Fatalf("the reader's last line is %.200s", last)
	}
	eventually(t, "the file is closed after its last reader", func() bool { return opened.closed(1) })
	if events := jig.timeline(`{"run":"` + holder.run + `","after":7}`); events[len(events)-1].Type != "run_end" {
		t.Fatalf("the saved timeline ends with %+v", events[len(events)-1])
	}
}

// talker is a driver through which a test puts events on the timeline.
type talker struct {
	lamp
	core *core.Core
}

func (d *talker) Start(_ context.Context, c *core.Core) error { d.core = c; return nil }

func TestATokenFileThatCannotBeReadIsAFaultOfTheJig(t *testing.T) {
	jig := startJig(t, core.Options{}, lamp{})
	if err := os.WriteFile(jig.tokens.Path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrong := *jig
	wrong.token = "wrong"
	for name, j := range map[string]*client{"right": jig, "wrong": &wrong} {
		r := j.op("health", "")
		if r.status != http.StatusServiceUnavailable || r.Error.Code != "tokens_unreadable" || r.Error.Retryable == nil || !*r.Error.Retryable {
			t.Errorf("with the %s token: %d %s", name, r.status, r.body)
		}
		if strings.Contains(r.body, "tokens.json") || strings.Contains(r.body, filepath.Dir(jig.tokens.Path)) {
			t.Errorf("the answer names the file: %s", r.body)
		}
	}
	if !strings.Contains(jig.log.String(), jig.tokens.Path) {
		t.Error("the service log does not name the file")
	}
	none := *jig
	none.token = ""
	if r := none.op("health", ""); r.status != http.StatusUnauthorized || r.Error.Code != "unauthorized" {
		t.Errorf("without a token: %d %s", r.status, r.body)
	}
	if err := os.Remove(jig.tokens.Path); err != nil {
		t.Fatal(err)
	}
	if r := jig.op("health", ""); r.status != http.StatusUnauthorized {
		t.Errorf("without a token file there are no tokens: %d %s", r.status, r.body)
	}
}

package httpapi_test

import (
	"bufio"
	"context"
	"net/http"
	"strings"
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
	jig := startJig(t, core.Options{}, lamp{})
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

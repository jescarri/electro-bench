package httpapi_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
)

func (j *jig) take() *jig {
	j.t.Helper()
	r := j.op("hold.take", "")
	if !r.OK {
		j.t.Fatalf("take: %s", r.body)
	}
	c := *j
	c.run = r.observed(j.t)["run"].(string)
	return &c
}

func TestASecondClientIsRefusedAndToldTheHolderAndTheExpiry(t *testing.T) {
	clock := newFakeClock()
	jig := startJig(t, core.Options{Clock: clock}, lamp{})
	holder := jig.take()
	expires := clock.Now().Add(10 * time.Minute).UTC().Format("2006-01-02T15:04:05.000Z07:00")

	if r := holder.op("lamp.set", `{"level":1}`); !r.OK || r.Run != holder.run {
		t.Fatalf("the holder got %s", r.body)
	}
	other := *jig // the same token, but no run ID
	for _, op := range []string{"lamp.set", "hold.take", "hold.release"} {
		input := ""
		if op == "lamp.set" {
			input = `{"level":2}`
		}
		r := other.op(op, input)
		if r.status != 409 || r.Error.Code != "held" || !strings.Contains(r.Error.Reason, "agent") ||
			r.Error.Details["holder"] != "agent" || r.Error.Details["expires_at"] != expires {
			t.Errorf("%s: got %d %s", op, r.status, r.body)
		}
	}
	other.run = "20260101T000000-00000000"
	if r := other.op("lamp.set", `{"level":2}`); r.status != 409 || r.Error.Code != "held" {
		t.Errorf("with an old run ID: %s", r.body)
	}
	if r := jig.op("health", ""); !r.OK {
		t.Errorf("an operation that changes nothing needs no hold: %s", r.body)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("still not after 5 s: %s", what)
}

func TestTheHoldExpiresAfterIdleTimeAndAnyOperationRenewsIt(t *testing.T) {
	clock := newFakeClock()
	jig := startJig(t, core.Options{Clock: clock}, lamp{})
	holder := jig.take()
	for range 3 { // 27 minutes in total, but never 10 without an operation
		clock.advance(9 * time.Minute)
		if r := holder.op("health", ""); !r.OK {
			t.Fatal(r.body)
		}
	}
	clock.advance(9 * time.Minute)
	if r := jig.op("lamp.set", `{"level":1}`); r.Error.Code != "held" {
		t.Fatalf("a refused client renewed or ended the hold: %s", r.body)
	}
	clock.advance(time.Minute)
	if r := holder.op("lamp.set", `{"level":1}`); r.status != 409 {
		t.Fatalf("the hold did not expire: %s", r.body)
	}
	eventually(t, "the run ended", func() bool {
		r := jig.op("run.list", "")
		return strings.Contains(r.body, `"end_reason":"expired"`)
	})
	if r := holder.op("lamp.set", `{"level":1}`); r.Error.Code != "run_ended" {
		t.Fatalf("after expiry: %s", r.body)
	}
	if next := jig.take(); next.run == holder.run {
		t.Fatal("the new run has the old ID")
	}
}

func TestAnOperationStillRunningKeepsTheHold(t *testing.T) {
	clock := newFakeClock()
	slow := &slowDriver{started: make(chan struct{}), finish: make(chan struct{})}
	jig := startJig(t, core.Options{Clock: clock}, lamp{}, slow)
	holder := jig.take()
	done := make(chan reply)
	go func() { done <- holder.op("slow.work", "") }()
	<-slow.started
	clock.advance(time.Hour)
	time.Sleep(500 * time.Millisecond) // more than two rounds of the expiry check
	if r := jig.op("hold.take", ""); r.Error.Code != "held" {
		t.Fatalf("the hold was lost during an operation: %s", r.body)
	}
	close(slow.finish)
	if r := <-done; !r.OK {
		t.Fatal(r.body)
	}
	clock.advance(9 * time.Minute)
	if r := holder.op("lamp.set", `{"level":1}`); !r.OK {
		t.Fatalf("the idle time did not start when the operation ended: %s", r.body)
	}
}

func TestReleaseStopsTheRunsOtherOperations(t *testing.T) {
	slow := &slowDriver{started: make(chan struct{}), finish: make(chan struct{})}
	holder := startJig(t, core.Options{}, slow).take()
	done := make(chan reply)
	go func() { done <- holder.op("slow.work", "") }()
	<-slow.started
	if r := holder.op("hold.release", ""); !r.OK {
		t.Fatal(r.body)
	}
	if r := <-done; r.Error.Code != "run_ended" || r.status != 409 {
		t.Fatalf("the running operation returned %s", r.body)
	}
	if r := holder.op("hold.status", ""); r.observed(t)["held"] != false {
		t.Fatal(r.body)
	}
}

// slowDriver has an operation that ends when the test says so, or when it is cancelled.
type slowDriver struct{ started, finish chan struct{} }

func (*slowDriver) Name() string                       { return "slow" }
func (*slowDriver) Health(context.Context) core.Health { return core.Health{Usable: true} }
func (*slowDriver) Safe(context.Context) error         { return nil }
func (d *slowDriver) Operations() []core.Operation {
	return []core.Operation{core.Op("slow.work", "Work.", func(ctx context.Context, _ *core.Call, _ struct{}) (struct{}, error) {
		close(d.started)
		select {
		case <-ctx.Done():
			return struct{}{}, ctx.Err()
		case <-d.finish:
			return struct{}{}, nil
		}
	}, core.Hold)}
}

func TestEveryDriverReachesItsSafeStateAtEveryBoundary(t *testing.T) {
	clock := newFakeClock()
	var calls atomic.Int32
	mute := map[string]core.Driver{
		"failing": named{"failing", lamp{safe: func(context.Context) error { return errors.New("stuck relay") }}},
		"panics":  named{"panics", lamp{safe: func(context.Context) error { panic("bug") }}},
		"hangs":   named{"hangs", lamp{safe: func(context.Context) error { select {} }}},
	}
	good := lamp{safe: func(context.Context) error { calls.Add(1); return nil }}
	jig := startJig(t, core.Options{Clock: clock, SafeTimeout: 50 * time.Millisecond},
		named{"first", good}, mute["failing"], mute["panics"], mute["hangs"], named{"last", good})
	expect := func(when string, want int32) {
		t.Helper()
		if got := calls.Swap(0); got != want {
			t.Fatalf("%s: %d working drivers reached the safe state, want %d", when, got, want)
		}
	}
	expect("service start", 2)
	holder := jig.take()
	expect("run start", 2)
	r := holder.op("hold.release", "")
	expect("release", 2)
	for _, want := range []string{
		`{"driver":"first","safe":true}`, `{"driver":"last","safe":true}`, `{"driver":"failing","safe":false,"error":"stuck relay"}`,
		`{"driver":"panics","safe":false`, `{"driver":"hangs","safe":false,"error":"no answer in time"}`,
	} {
		if !strings.Contains(r.body, want) {
			t.Errorf("release does not report %s: %s", want, r.body)
		}
	}
	jig.take()
	expect("second start", 2)
	clock.advance(10 * time.Minute)
	eventually(t, "safe state after expiry", func() bool { return calls.Load() == 2 })
	expect("expiry", 2)
	jig.stop()
	expect("service stop", 2)
}

// named gives a fake driver another name and no operations.
type named struct {
	name string
	lamp
}

func (n named) Name() string                 { return n.name }
func (n named) Operations() []core.Operation { return nil }

package ble_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/drivers/ble/fakebluez"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

func TestAConnectThatRunsOutOfTimeNamesItsPhaseAndAttempts(t *testing.T) {
	for _, c := range []struct {
		name     string
		links    []fakebluez.Link
		absent   bool
		code     string
		attempts float64
		phase    string
	}{
		{"no board", nil, true, "ble_not_found", 1, "scanning"},
		{"no link", []fakebluez.Link{fakebluez.Blocks}, false, "ble_connect_failed", 1, "connecting"},
		{"no services", []fakebluez.Link{fakebluez.Hangs}, false, "ble_connect_failed", 1, "reading the services"},
		{"no link after a drop", []fakebluez.Link{fakebluez.Drops, fakebluez.Blocks}, false, "ble_connect_failed", 2, "connecting"},
		{"no services after two drops", []fakebluez.Link{fakebluez.Drops, fakebluez.Drops, fakebluez.Hangs}, false, "ble_connect_failed", 3, "reading the services"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := start(t, fakebluez.Options{})
			if !c.absent {
				b.bluez.Add(testfwServer())
			}
			b.bluez.NextLinks(c.links...)
			j := b.Take()
			r := j.Op("ble.connect", connectWithin("1000"))
			if r.OK || r.Error.Code != c.code || r.Error.Details["attempts"] != c.attempts || r.Error.Details["phase"] != c.phase ||
				!strings.Contains(r.Error.Reason, c.phase) || !strings.Contains(r.Error.Reason, "1000 ms") {
				t.Errorf("%s", r.Body)
			}
			if drops := len(c.links) - 1; drops > 0 && !strings.Contains(r.Error.Reason, fmt.Sprintf("%d dropped", drops)) {
				t.Errorf("the drops are not told: %s", r.Error.Reason)
			}
		})
	}
}

// When time runs out in the rest after a dropped link, the last attempt is that link.
func TestTheRestAfterADropIsNoAttempt(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	j := b.Take()
	var r jigtest.Reply
	for try := 1; ; try++ { // a slow machine may not get to the link in time
		b.bluez.NextLinks(fakebluez.Drops)
		before := b.bluez.Connects()
		r = j.Op("ble.connect", connectWithin("250")) // a scan of 0.1 s, the drop, and a rest of 0.2 s
		if b.bluez.Connects() == before+1 {
			break
		}
		if try == 10 {
			t.Fatalf("it never got to one link: %s", r.Body)
		}
	}
	if r.OK || r.Error.Details["attempts"] != 1.0 || r.Error.Details["phase"] != "connecting" || !strings.Contains(r.Error.Reason, "1 dropped") {
		t.Errorf("%s", r.Body)
	}
}

func TestALaterFaultGivesTheAttemptsToo(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.NextLinks(fakebluez.Drops, fakebluez.Refused)
	j := b.Take()
	if r := j.Op("ble.connect", connectWithin("5000")); r.OK || r.Error.Code != "ble_connect_failed" || r.Error.Details["attempts"] != 2.0 ||
		!strings.Contains(r.Error.Reason, "Resource Not Ready") {
		t.Errorf("%s", r.Body)
	}
}

func TestBlueZStoppingDuringAConnectIsNamed(t *testing.T) {
	phases := map[string]struct {
		link    fakebluez.Link
		reached func(*bench, *jigtest.Jig) bool
	}{
		"scanning":             {fakebluez.Holds, func(b *bench, _ *jigtest.Jig) bool { return b.bluez.Discovering() }},
		"connecting":           {fakebluez.Blocks, func(b *bench, _ *jigtest.Jig) bool { return b.bluez.Connects() == 1 }},
		"reading the services": {fakebluez.Hangs, func(b *bench, _ *jigtest.Jig) bool { return b.bluez.Linked(peripheral) }},
		"after a drop":         {fakebluez.Drops, func(b *bench, j *jigtest.Jig) bool { return len(find(b.T.(*testing.T), j, "link_dropped")) == 1 }},
	}
	for name, p := range phases {
		for _, again := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, starts again %v", name, again), func(t *testing.T) {
				b := start(t, fakebluez.Options{})
				if name != "scanning" {
					b.bluez.Add(testfwServer())
				}
				b.bluez.NextLinks(p.link)
				j := b.Take()
				got := make(chan jigtest.Reply, 1)
				go func() { got <- j.Op("ble.connect", connectWithin("3000")) }()
				jigtest.Eventually(t, name, func() bool { return p.reached(b, j) })
				began := time.Now()
				if again {
					b.bluez.Restart()
				} else {
					b.bluez.Stop()
				}
				r := <-got
				if r.OK || r.Error.Code != "ble_bluez_stopped" || r.Error.Details["attempts"] != 1.0 {
					t.Errorf("%s", r.Body)
				}
				if took := time.Since(began); took > 2*time.Second {
					t.Errorf("it took %s", took)
				}
			})
		}
	}
}

// The jig asks BlueZ to disconnect at once, waits until the link is down, and only then reports its safe state.
func TestEndingTheRunStopsAConnect(t *testing.T) {
	for name, c := range map[string]struct {
		link    fakebluez.Link
		reached func(*bench) bool
	}{
		"connecting":           {fakebluez.Blocks, func(b *bench) bool { return b.bluez.Connects() == 1 }},
		"reading the services": {fakebluez.Hangs, func(b *bench) bool { return b.bluez.Linked(peripheral) }},
	} {
		t.Run(name, func(t *testing.T) {
			b := start(t, fakebluez.Options{})
			b.bluez.Add(testfwServer())
			b.bluez.NextLinks(c.link)
			b.bluez.SlowDisconnects(1500 * time.Millisecond)
			j := b.Take()
			done := make(chan jigtest.Reply, 1)
			go func() { done <- j.Op("ble.connect", connectWithin("30000")) }()
			jigtest.Eventually(t, name, func() bool { return c.reached(b) })
			began := time.Now()
			var out struct {
				SafeState []struct {
					Driver string
					Safe   bool
				} `json:"safe_state"`
			}
			j.Observe("hold.release", "", &out)
			took := time.Since(began)
			if b.bluez.Linked(peripheral) {
				t.Error("the safe state was reported with a link up")
			}
			if took < 1400*time.Millisecond || took > 5*time.Second {
				t.Errorf("the run took %s to end", took)
			}
			calls := b.bluez.Calls()
			if len(calls) < 2 || calls[1].Method != "Disconnect" || calls[1].At.Sub(began) > time.Second {
				t.Errorf("the jig called %+v; the run ended at %s", calls, began)
			}
			for _, call := range calls[1:] {
				if call.Method == "Connect" {
					t.Error("it tried again")
				}
			}
			if r := <-done; r.OK || r.Error.Code != "run_ended" {
				t.Errorf("the connect: %s", r.Body)
			}
			if len(out.SafeState) == 0 {
				t.Error("no safe state reported")
			}
			for _, d := range out.SafeState {
				if !d.Safe {
					t.Errorf("not safe: %+v", d)
				}
			}
			var s struct{ Connected []string }
			b.Observe("ble.device-status", "", &s)
			if len(s.Connected) != 0 {
				t.Errorf("still connected: %v", s.Connected)
			}
		})
	}
}

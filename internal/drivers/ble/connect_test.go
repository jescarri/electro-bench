package ble_test

import (
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/drivers/ble/fakebluez"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

func connectWithin(ms string) string {
	return `{"address":"` + peripheral + `","timeout_ms":` + ms + `}`
}

func TestEachDroppedLinkIsVisible(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.NextLinks(fakebluez.Drops, fakebluez.Drops)
	j := b.Take()
	var s struct{ Attempts int }
	j.Observe("ble.connect", connectWithin("5000"), &s)
	if s.Attempts != 3 {
		t.Errorf("attempts %d, want 3", s.Attempts)
	}
	drops := find(t, j, "link_dropped")
	if len(drops) != 2 || drops[1].Data["attempt"] != 2.0 || drops[1].Data["device"] != peripheral ||
		drops[1].Data["reason"] != "Failed: le-connection-abort-by-local" {
		t.Errorf("link_dropped events: %+v", drops)
	}
}

func TestNoLinkHoldsWithinTheLimit(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	always := make([]fakebluez.Link, 1000)
	for i := range always {
		always[i] = fakebluez.Drops
	}
	b.bluez.NextLinks(always...)
	j := b.Take()
	began := time.Now()
	r := j.Op("ble.connect", connectWithin("1200"))
	took := time.Since(began)
	if r.OK || r.Error.Code != "ble_connect_failed" || !strings.Contains(r.Error.Reason, " dropped, the last with") ||
		!strings.Contains(r.Error.Reason, "le-connection-abort-by-local") {
		t.Errorf("%s", r.Body)
	}
	if took < 1100*time.Millisecond || took > 2500*time.Millisecond {
		t.Errorf("it ended after %s, want the limit of 1.2 s", took)
	}
	if n := b.bluez.Connects(); n < 2 {
		t.Errorf("%d attempts", n)
	}
	// Nothing is left behind: the next connect works.
	b.bluez.NextLinks()
	j.Observe("ble.connect", connectWithin("3000"), nil)
}

func TestServicesThatNeverComeEndAtTheLimit(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.NextLinks(fakebluez.Hangs)
	j := b.Take()
	if r := j.Op("ble.connect", connectWithin("700")); r.OK || r.Error.Code != "ble_connect_failed" || !strings.Contains(r.Error.Reason, "700 ms") {
		t.Errorf("%s", r.Body)
	}
	if n := b.bluez.Connects(); n != 1 {
		t.Errorf("%d attempts, want 1", n)
	}
}

func TestEndingTheRunStopsAConnect(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.NextLinks(fakebluez.Hangs)
	j := b.Take()
	done := make(chan jigtest.Reply, 1)
	go func() { done <- j.Op("ble.connect", connectWithin("30000")) }()
	jigtest.Eventually(t, "the link is up", func() bool { return len(find(t, j, "connected")) == 1 })
	began := time.Now()
	j.Observe("hold.release", "", nil)
	if took := time.Since(began); took > time.Second {
		t.Errorf("the run took %s to end", took)
	}
	if r := <-done; r.OK {
		t.Errorf("the connect succeeded: %s", r.Body)
	}
	var s struct{ Connected []string }
	b.Observe("ble.device-status", "", &s)
	if len(s.Connected) != 0 {
		t.Errorf("still connected: %v", s.Connected)
	}
}

func TestALinkLostAtTheLastMomentIsNotAConnection(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.NextLinks(fakebluez.DropsLate)
	j := b.Take()
	var s struct{ Attempts int }
	j.Observe("ble.connect", connectWithin("5000"), &s)
	if s.Attempts != 2 {
		t.Errorf("attempts %d, want 2", s.Attempts)
	}
	j.Observe("ble.read", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000002"}`, nil)
}

func TestOtherFaultsAreNotTriedAgain(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.RefuseScans("org.bluez.Error.InProgress")
	j := b.Take()
	began := time.Now()
	if r := j.Op("ble.connect", connectWithin("5000")); r.OK || r.Error.Code != "ble_scan_failed" || time.Since(began) > 2*time.Second {
		t.Errorf("after %s: %s", time.Since(began), r.Body)
	}
	if d := find(t, j, "link_dropped"); len(d) != 0 {
		t.Errorf("link_dropped: %+v", d)
	}
}

func TestALinkLostWhileTheServicesAreListedIsNotAConnection(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.NextLinks(fakebluez.DropsListing)
	j := b.Take()
	var s struct{ Attempts int }
	j.Observe("ble.connect", connectWithin("5000"), &s)
	drops := find(t, j, "link_dropped")
	if s.Attempts != 2 || len(drops) != 1 || drops[0].Data["reason"] != "lost right after the services were known" {
		t.Errorf("attempts %d, link_dropped %+v", s.Attempts, drops)
	}
	var st struct {
		Connected bool
		LostAt    string `json:"lost_at"`
	}
	j.Observe("ble.client-status", "", &st)
	if !st.Connected || st.LostAt != "" {
		t.Errorf("status of the second link: %+v", st)
	}
}

func TestARefusedConnectIsNotTriedAgain(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.NextLinks(fakebluez.Refused)
	j := b.Take()
	if r := j.Op("ble.connect", connectWithin("5000")); r.OK || r.Error.Code != "ble_connect_failed" || !strings.Contains(r.Error.Reason, "Resource Not Ready") {
		t.Errorf("%s", r.Body)
	}
	if n := b.bluez.Connects(); n != 1 || len(find(t, j, "link_dropped")) != 0 {
		t.Errorf("%d attempts, link_dropped %+v", n, find(t, j, "link_dropped"))
	}
}

func TestABlueZFaultPastTheLimitIsNotAMissingBoard(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.DelayScans(500 * time.Millisecond)
	b.bluez.RefuseScans("org.bluez.Error.InProgress")
	j := b.Take()
	if r := j.Op("ble.connect", connectWithin("200")); r.OK || r.Error.Code != "ble_scan_failed" {
		t.Errorf("%s", r.Body)
	}
}

func TestABoardThatStopsAdvertisingAfterADropIsNamed(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.NextLinks(fakebluez.Drops)
	j := b.Take()
	go func() {
		for b.bluez.Connects() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		b.bluez.Remove(peripheral)
	}()
	r := j.Op("ble.connect", connectWithin("1500"))
	if r.OK || r.Error.Code != "ble_connect_failed" || !strings.Contains(r.Error.Reason, "1 dropped") || !strings.Contains(r.Error.Reason, "not seen advertising") {
		t.Errorf("%s", r.Body)
	}
}

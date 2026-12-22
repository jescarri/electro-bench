package ble_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/drivers/ble"
	"github.com/jescarri/electro-bench/internal/drivers/ble/fakebluez"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// R35: the Pi 4's WiFi and Bluetooth share one radio, so Bluetooth LE does not start while the WiFi uses it.
func TestNoBluetoothWhileTheWiFiUsesTheRadio(t *testing.T) {
	b := start(t, fakebluez.Options{}, &jigtest.RadioUser{})
	b.bluez.Add(testfwServer())
	j := b.Take()
	j.Observe("radiouser.on", "", nil)
	for _, c := range []struct{ op, input string }{{"ble.device-start", heartRate}, {"ble.scan", `{"timeout_ms":200}`},
		{"ble.connect", `{"address":"` + peripheral + `","timeout_ms":1000}`}} {
		r := j.Op(c.op, c.input)
		if r.OK || r.Status != 409 || r.Error.Code != "radio_in_use" || r.Error.Details["holder"] != "radiouser" ||
			!strings.Contains(r.Error.Reason, "share one radio") {
			t.Errorf("%s while the radio is in use: %d %s", c.op, r.Status, r.Body)
		}
	}
	if b.bluez.Advertised() != nil || b.bluez.Discovering() {
		t.Error("BlueZ was asked to advertise or scan")
	}
	j.Observe("radiouser.off", "", nil)
	j.Observe("ble.device-start", heartRate, nil)
}

func TestTheWiFiCannotUseTheRadioWhileBluetoothDoes(t *testing.T) {
	b := start(t, fakebluez.Options{}, &jigtest.RadioUser{})
	b.bluez.Add(testfwServer())
	j := b.Take()

	j.Observe("ble.device-start", heartRate, nil)
	r := j.Op("radiouser.on", "")
	if r.OK || r.Error.Code != "radio_in_use" || r.Error.Details["holder"] != "ble" || r.Error.Details["free"] != "ble.device-stop" {
		t.Fatalf("radiouser.on while the jig is a device: %s", r.Body)
	}
	j.Observe("ble.connect", `{"address":"`+peripheral+`","timeout_ms":3000}`, nil)
	j.Observe("ble.device-stop", "", nil)
	r = j.Op("radiouser.on", "")
	if r.OK || r.Error.Details["use"] != "client" || r.Error.Details["free"] != "ble.disconnect" {
		t.Fatalf("radiouser.on while the jig is a client: %s", r.Body)
	}
	j.Observe("ble.disconnect", "", nil)
	j.Observe("radiouser.on", "", nil)
	j.Observe("radiouser.off", "", nil)

	// A scan uses the radio only while it runs; a failed connection frees it.
	j.Observe("ble.scan", `{"timeout_ms":200}`, nil)
	if r := j.Op("ble.connect", `{"address":"24:0A:C4:00:00:09","timeout_ms":200}`); r.OK {
		t.Fatalf("a connection to nothing: %s", r.Body)
	}
	j.Observe("radiouser.on", "", nil)
}

func TestTheSafeStateFreesTheRadio(t *testing.T) {
	b := start(t, fakebluez.Options{}, &jigtest.RadioUser{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	j.Observe("hold.release", "", nil)
	j = b.Take()
	j.Observe("radiouser.on", "", nil)
}

func TestAnAdapterWithItsOwnRadioIgnoresTheWiFi(t *testing.T) {
	b := startWith(t, ble.Options{OwnRadio: true}, fakebluez.Options{}, &jigtest.RadioUser{})
	j := b.Take()
	j.Observe("radiouser.on", "", nil)
	j.Observe("ble.device-start", heartRate, nil)
	j.Observe("ble.scan", `{"timeout_ms":200}`, nil)
}

// A scan that ends while a connection is still being made does not free the radio (found by the verifier).
func TestAScanEndingDuringAConnectionKeepsTheRadio(t *testing.T) {
	b := start(t, fakebluez.Options{}, &jigtest.RadioUser{})
	j := b.Take()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); j.Op("ble.scan", `{"timeout_ms":500}`) }()
	time.Sleep(100 * time.Millisecond)
	go func() { defer wg.Done(); j.Op("ble.connect", `{"address":"24:0A:C4:00:00:09","timeout_ms":3000}`) }()
	time.Sleep(1200 * time.Millisecond) // the scan has ended, the connection still looks for the board
	r := j.Op("radiouser.on", "")
	if r.OK || r.Error.Details["holder"] != "ble" || r.Error.Details["use"] != "client" || r.Error.Details["free"] != "ble.disconnect" {
		t.Errorf("radiouser.on while ble.connect runs: %s", r.Body)
	}
	wg.Wait()
	j.Observe("radiouser.on", "", nil)
}

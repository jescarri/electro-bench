package wifi_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/jigtest"
)

// R35: the Pi 4's WiFi and Bluetooth share one radio, so neither starts while the other uses it.
func TestNoWiFiModeOrScanStartsWhileBluetoothUsesTheRadio(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil, &jigtest.RadioUser{})
	j.Observe("radiouser.on", "", nil)
	for _, c := range []struct{ op, input string }{{"wifi.ap-start", apInput}, {"wifi.join", `{"ssid":"testfw","password":"board-pass"}`},
		{"wifi.scan", ""}} {
		r := j.Op(c.op, c.input)
		if r.OK || r.Status != 409 || r.Error.Code != "radio_in_use" || r.Error.Details["holder"] != "radiouser" ||
			!strings.Contains(r.Error.Reason, "radiouser.off") || !strings.Contains(r.Error.Reason, "share one radio") {
			t.Errorf("%s while the radio is in use: %d %s", c.op, r.Status, r.Body)
		}
	}
	for _, p := range []string{"hostapd", "wpa_supplicant", "iw"} {
		if n := len(f.starts(p)); n != 0 {
			t.Errorf("%s started %d times", p, n)
		}
	}
	if s := wifiStatus(j); s.Mode != "off" {
		t.Errorf("mode %s", s.Mode)
	}
	j.Observe("radiouser.off", "", nil)
	j.Observe("wifi.ap-start", apInput, nil)
}

func TestBluetoothCannotUseTheRadioWhileTheWiFiIsOn(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil, &jigtest.RadioUser{})
	j.Observe("wifi.ap-start", apInput, nil)
	r := j.Op("radiouser.on", "")
	if r.OK || r.Error.Code != "radio_in_use" || r.Error.Details["holder"] != "wifi" || r.Error.Details["use"] != "access_point" ||
		r.Error.Details["free"] != "wifi.off" || !strings.Contains(r.Error.Reason, "wifi.off") {
		t.Fatalf("radiouser.on with the access point on: %s", r.Body)
	}
	j.Observe("wifi.off", "", nil)
	j.Observe("radiouser.on", "", nil)
	j.Observe("radiouser.off", "", nil)

	f.script(connected)
	j.Observe("wifi.join", `{"ssid":"testfw","password":"board-pass"}`, nil)
	if r := j.Op("radiouser.on", ""); r.OK || r.Error.Details["use"] != "client" {
		t.Fatalf("radiouser.on in client mode: %s", r.Body)
	}
	j.Observe("wifi.off", "", nil)

	// A scan uses the radio only while it runs.
	f.once("iw", scanOutput)
	j.Observe("wifi.scan", "", nil)
	j.Observe("radiouser.on", "", nil)
}

func TestTheRadioIsFreeAfterTheWiFiFailsOrTheRunEnds(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil, &jigtest.RadioUser{})
	f.fail("hostapd", "nl80211: Could not configure driver mode\n")
	if r := j.Op("wifi.ap-start", apInput); r.OK {
		t.Fatalf("hostapd failed, but %s", r.Body)
	}
	j.Observe("radiouser.on", "", nil)
	j.Observe("radiouser.off", "", nil)

	if err := os.Remove(filepath.Join(f.dir, "hostapd.fail")); err != nil {
		t.Fatal(err)
	}
	j.Observe("wifi.ap-start", apInput, nil)
	j.Observe("hold.release", "", nil)
	j = j.Take()
	j.Observe("radiouser.on", "", nil)
}

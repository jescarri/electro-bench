//go:build pi

package pi

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/jigtest"
)

const nus = "6e400001-b5a3-f393-e0a9-e50e24dcca9e"

const jigProfile = `{"profile":{"name":"jig-test","services":[
  {"uuid":"180d","characteristics":[
    {"uuid":"2a37","flags":["read","notify"],"value_hex":"0048"},
    {"uuid":"2a39","flags":["read","write","write-without-response"]}]},
  {"uuid":"` + nus + `","characteristics":[
    {"uuid":"6e400003-b5a3-f393-e0a9-e50e24dcca9e","flags":["read","indicate"],"value":"hello"}]}]}}`

// bleEvents lists the Bluetooth LE events of the run, as "type characteristic".
func bleEvents(t *testing.T, j *jigtest.Jig) string {
	t.Helper()
	var out struct {
		Events []struct {
			Source, Type string
			Data         map[string]any
		}
	}
	j.Observe("run.timeline", `{"limit":1000}`, &out)
	var b strings.Builder
	for _, e := range out.Events {
		if e.Source == "ble" {
			fmt.Fprintf(&b, "%s %v %v\n", e.Type, e.Data["characteristic"], e.Data["value_hex"])
		}
	}
	return b.String()
}

func TestTheBoardUsesTheJigAsABluetoothDevice(t *testing.T) {
	j := connect(t).Take()
	t.Cleanup(func() { j.Op("hold.release", "") })
	testfw(t, j, "ble-connect")
	j.Observe("ble.device-start", jigProfile, nil)
	ask(t, j, "ble-connect jig-test 15000", `ble connected`, 20*time.Second)

	// Reads return the profile's value, and the one the agent sets.
	ask(t, j, "ble-read 180d 2a37", `ble read 2a37 hex 0048`, 5*time.Second)
	j.Observe("ble.device-set", `{"characteristic":"2a37","value_hex":"0063"}`, nil)
	ask(t, j, "ble-read 180d 2a37", `ble read 2a37 hex 0063`, 5*time.Second)

	// Writes, with and without response, reach the jig.
	ask(t, j, "ble-write 180d 2a39 0102", `ble wrote 2a39`, 5*time.Second)
	ask(t, j, "ble-write 180d 2a39 0304 noresp", `ble wrote 2a39`, 5*time.Second)
	jigtest.Eventually(t, "the write without response is on the timeline", func() bool {
		return strings.Contains(bleEvents(t, j), "write 2a39 0304\n")
	})

	// No subscriber: nothing is sent, and the jig says so.
	var n struct {
		Sent   bool
		Reason string
	}
	j.Observe("ble.device-notify", `{"characteristic":"2a37","value_hex":"00aa"}`, &n)
	if n.Sent || n.Reason != "no_subscriber" {
		t.Errorf("before subscribing: %+v", n)
	}
	ask(t, j, "ble-sub 180d 2a37", `ble subscribed 2a37`, 5*time.Second)
	j.Observe("ble.device-notify", `{"characteristic":"2a37","value_hex":"0070"}`, &n)
	if !n.Sent {
		t.Errorf("after subscribing: %+v", n)
	}
	var w waited
	from := serialPosition(t, j)
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"ble notify 2a37 hex 0070","from":%d,"timeout_ms":5000}`, from-200), &w)
	if !w.Matched {
		t.Fatal("the board did not get the notification")
	}
	// A timed script: three notifications, 300 ms apart.
	from = serialPosition(t, j)
	j.Observe("ble.device-script", `{"steps":[{"at_ms":0,"characteristic":"2a37","value_hex":"0001"},
		{"at_ms":300,"characteristic":"2a37","value_hex":"0002"},{"at_ms":600,"characteristic":"2a37","value_hex":"0003"}]}`, nil)
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"ble notify 2a37 hex 0001\\n(.*\\n)*ble notify 2a37 hex 0002\\n(.*\\n)*ble notify 2a37 hex 0003","from":%d,"timeout_ms":5000}`, from), &w)
	if !w.Matched {
		t.Fatal("the board did not get the script's notifications in order")
	}
	// An indication, which the board confirms.
	ask(t, j, "ble-sub "+nus+" 6e400003-b5a3-f393-e0a9-e50e24dcca9e", `ble subscribed`, 5*time.Second)
	from = serialPosition(t, j)
	j.Observe("ble.device-notify", `{"characteristic":"6e400003-b5a3-f393-e0a9-e50e24dcca9e","value":"hi"}`, nil)
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"ble notify 6e400003-b5a3-f393-e0a9-e50e24dcca9e hex 6869","from":%d,"timeout_ms":5000}`, from), &w)
	if !w.Matched {
		t.Fatal("the board did not get the indication")
	}

	jigtest.Eventually(t, "the board's confirmation of the indication", func() bool { return strings.Contains(bleEvents(t, j), "confirmed 6e400003") })
	events := bleEvents(t, j)
	for _, want := range []string{"advertising", "connected", "read 2a37 0048", "read 2a37 0063", "write 2a39 0102", "write 2a39 0304",
		"subscribed 2a37", "notified 2a37 00aa", "notified 2a37 0070", "notified 2a37 0003"} {
		if !strings.Contains(events, want) {
			t.Errorf("no %q on the timeline:\n%s", want, events)
		}
	}

	// The safe state ends it all: the board is disconnected and finds the jig no more.
	from = serialPosition(t, j)
	j.Observe("hold.release", "", nil)
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"ble lost","from":%d,"timeout_ms":10000}`, from), &w)
	if !w.Matched {
		t.Error("the board was not disconnected")
	}
	j2 := hold(t)
	ask(t, j2, "ble-connect jig-test 5000", `ble connect failed: no jig-test`, 10*time.Second)
	if out := command(t, "busctl", "tree", "org.bluez"); strings.Contains(out, "/dev_") && strings.Contains(command(t, "bluetoothctl", "devices", "Connected"), "Device") {
		t.Errorf("a device is still connected:\n%s", out)
	}
	if strings.Contains(command(t, "bluetoothctl", "show"), "Pairable: yes") {
		t.Error("the adapter accepts pairing")
	}
}

func TestBluetoothFaultsOnThePi(t *testing.T) {
	j := hold(t)
	rfkill(t, true)
	t.Cleanup(func() { rfkill(t, false); time.Sleep(2 * time.Second) })
	time.Sleep(time.Second)
	if r := j.Op("ble.device-start", jigProfile); r.OK || r.Error.Code != "ble_radio_blocked" {
		t.Errorf("blocked radio: %s", r.Body)
	}
	rfkill(t, false)
	time.Sleep(2 * time.Second)
	command(t, "systemctl", "stop", "bluetooth")
	t.Cleanup(func() { command(t, "systemctl", "start", "bluetooth"); time.Sleep(2 * time.Second) })
	if r := j.Op("ble.device-start", jigProfile); r.OK || r.Error.Code != "ble_bluez_stopped" {
		t.Errorf("BlueZ stopped: %s", r.Body)
	}
	command(t, "systemctl", "start", "bluetooth")
	jigtest.Eventually(t, "the device starts again", func() bool { return j.Op("ble.device-start", jigProfile).OK })
}

// rfkill blocks or unblocks the Pi's Bluetooth radio, as rfkill block bluetooth does. The Pi has no rfkill program.
func rfkill(t *testing.T, block bool) {
	t.Helper()
	dirs, _ := filepath.Glob("/sys/class/rfkill/rfkill*")
	for _, d := range dirs {
		if typ, _ := os.ReadFile(filepath.Join(d, "type")); strings.TrimSpace(string(typ)) == "bluetooth" {
			v := "0"
			if block {
				v = "1"
			}
			if err := os.WriteFile(filepath.Join(d, "soft"), []byte(v), 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("the Pi has no Bluetooth rfkill switch")
}

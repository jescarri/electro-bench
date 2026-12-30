//go:build pi

package pi

import (
	"encoding/json"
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
	time.Sleep(2 * time.Second)

	// BlueZ restarts during a ble.connect, which still scans: no board has this address.
	got := make(chan jigtest.Reply, 1)
	go func() { got <- j.Op("ble.connect", `{"address":"02:00:00:00:00:01","timeout_ms":20000}`) }()
	jigtest.Eventually(t, "the scan runs", func() bool { return strings.Contains(command(t, "bluetoothctl", "show"), "Discovering: yes") })
	command(t, "systemctl", "restart", "bluetooth")
	if r := <-got; r.OK || r.Error.Code != "ble_bluez_stopped" || r.Error.Details["attempts"] != 1.0 || r.Error.Details["phase"] != "scanning" {
		t.Errorf("BlueZ restarted during a connect: %s", r.Body)
	}
	time.Sleep(2 * time.Second)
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

// freshBoot resets the board, so that its Bluetooth LE starts with nothing set up.
func freshBoot(t *testing.T, j *jigtest.Jig) {
	t.Helper()
	var r struct{ Position int64 }
	j.Observe("board.reset", "", &r)
	var w waited
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"testfw ready","from":%d,"timeout_ms":10000}`, r.Position), &w)
	if !w.Matched {
		t.Fatal("the test firmware did not start")
	}
}

const testfwService = "e1ec7b00-0000-4000-8000-000000000001"

func testfwChar(n string) string { return "e1ec7b00-0000-4000-8000-0000000000" + n }

// bleConnect connects once: the jig itself tries again when a link drops. How many links it took is logged.
func bleConnect(t *testing.T, j *jigtest.Jig, addr string, into any) {
	t.Helper()
	r := j.Op("ble.connect", fmt.Sprintf(`{"address":%q}`, addr))
	if !r.OK {
		t.Fatalf("ble.connect %s: %d %s", addr, r.Status, r.Body)
	}
	var link struct{ Attempts int }
	if err := json.Unmarshal(r.Observed, &link); err != nil || link.Attempts < 1 {
		t.Fatalf("ble.connect: attempts %d, %v in %s", link.Attempts, err, r.Body)
	}
	t.Logf("ble.connect: %d attempt(s)", link.Attempts)
	if into != nil {
		if err := json.Unmarshal(r.Observed, into); err != nil {
			t.Fatalf("ble.connect: %v in %s", err, r.Body)
		}
	}
}

func TestTheJigUsesTheBoardAsABluetoothClient(t *testing.T) {
	j := connect(t).Take()
	t.Cleanup(func() { j.Op("hold.release", "") })
	testfw(t, j, "ble-serve")
	freshBoot(t, j)
	addr := ask(t, j, "ble-serve a", `ble serving a as ([0-9a-f:]{17})`, 10*time.Second)[0]

	var scan struct {
		Devices []struct {
			Address, Name string
			RSSI          int
			Services      []string
		}
	}
	j.Observe("ble.scan", `{"timeout_ms":15000,"name":"testfw"}`, &scan)
	var seen bool
	for _, d := range scan.Devices {
		if strings.EqualFold(d.Address, addr) {
			seen = true
			if d.Name != "testfw" || d.RSSI >= 0 || d.RSSI < -100 || len(d.Services) != 1 || d.Services[0] != testfwService {
				t.Errorf("the scan reports %+v", d)
			}
		}
	}
	if !seen {
		t.Fatalf("the scan did not see the board %s: %+v", addr, scan)
	}

	var s struct {
		Services []struct {
			UUID            string
			Characteristics []struct {
				UUID  string
				Flags []string
			}
		}
	}
	bleConnect(t, j, addr, &s)
	var flags []string
	for _, sv := range s.Services {
		if sv.UUID == testfwService {
			for _, c := range sv.Characteristics {
				flags = append(flags, c.UUID[len(c.UUID)-2:]+"="+strings.Join(c.Flags, ","))
			}
		}
	}
	if strings.Join(flags, " ") != "02=read 03=write-without-response,write 04=read,notify" {
		t.Errorf("the board's characteristics: %v in %+v", flags, s)
	}
	var read struct{ Value string }
	j.Observe("ble.read", fmt.Sprintf(`{"characteristic":%q}`, testfwChar("02")), &read)
	if read.Value != "counter 1" {
		t.Errorf("read %+v", read)
	}
	from := serialPosition(t, j)
	j.Observe("ble.write", fmt.Sprintf(`{"characteristic":%q,"value_hex":"0102"}`, testfwChar("03")), nil)
	j.Observe("ble.write", fmt.Sprintf(`{"characteristic":%q,"value_hex":"0304","without_response":true}`, testfwChar("03")), nil)
	var w waited
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"ble server write hex 0102\\n(.*\\n)*ble server write hex 0304","from":%d,"timeout_ms":5000}`, from), &w)
	if !w.Matched {
		t.Error("the board did not get both writes")
	}
	j.Observe("ble.subscribe", fmt.Sprintf(`{"characteristic":%q}`, testfwChar("04")), nil)
	var n struct {
		Received     bool
		Notification struct {
			ValueHex string `json:"value_hex"`
		}
	}
	// BlueZ reports a read's value as a change too; reads, of a subscribed characteristic or another, are no notifications.
	j.Observe("ble.read", fmt.Sprintf(`{"characteristic":%q}`, testfwChar("02")), nil)
	j.Observe("ble.read", fmt.Sprintf(`{"characteristic":%q}`, testfwChar("04")), nil)
	if j.Observe("ble.wait", `{"timeout_ms":1500}`, &n); n.Received {
		t.Errorf("a read came back as a notification: %+v", n)
	}
	ask(t, j, "ble-notify 0a0b", `ble server notified 1`, 5*time.Second)
	j.Observe("ble.wait", `{"timeout_ms":5000}`, &n)
	if !n.Received || n.Notification.ValueHex != "0a0b" {
		t.Errorf("the notification: %+v", n)
	}

	// The board drops the connection: the jig notes it, and a read says it is not connected.
	ask(t, j, "ble-drop", `ble dropped`, 5*time.Second)
	jigtest.Eventually(t, "the disconnection on the timeline", func() bool { return strings.Contains(bleEvents(t, j), "disconnected") })
	if r := j.Op("ble.read", fmt.Sprintf(`{"characteristic":%q}`, testfwChar("02"))); r.OK || r.Error.Code != "ble_not_connected" {
		t.Errorf("a read after the board dropped the connection: %s", r.Body)
	}

	// Both roles at once: the jig is a device for the board, and the board's client.
	bleConnect(t, j, addr, nil)
	j.Observe("ble.device-start", jigProfile, nil)
	ask(t, j, "ble-connect jig-test 15000", `ble connected`, 20*time.Second)
	ask(t, j, "ble-read 180d 2a37", `ble read 2a37 hex 0048`, 5*time.Second)
	j.Observe("ble.read", fmt.Sprintf(`{"characteristic":%q}`, testfwChar("02")), &read)
	var st struct{ Connected []string }
	j.Observe("ble.device-status", "", &st)
	if len(st.Connected) != 1 {
		t.Logf("connected: %v (one link carries both roles when the addresses match)", st.Connected)
	}
	j.Observe("ble.device-stop", "", nil)
	j.Observe("ble.disconnect", "", nil)

	// Other firmware with other services: the jig sees the new ones, not what BlueZ remembers.
	flashed(t, j, startFlash(t, j, upload(t, j), ""))
	ask(t, j, "ble-serve b", `ble serving b`, 10*time.Second)
	bleConnect(t, j, addr, &s)
	if len(s.Services) == 0 || s.Services[len(s.Services)-1].UUID != "e1ec7b00-0000-4000-8000-0000000000b1" {
		t.Errorf("after new firmware: %+v", s)
	}
	for _, sv := range s.Services {
		if sv.UUID == testfwService {
			t.Errorf("the old service is still listed: %+v", s)
		}
	}

	// The safe state disconnects.
	from = serialPosition(t, j)
	j.Observe("hold.release", "", nil)
	j2 := hold(t)
	j2.Observe("serial.wait", fmt.Sprintf(`{"pattern":"ble server disconnected","from":%d,"timeout_ms":10000}`, from), &w)
	if !w.Matched {
		t.Error("the safe state did not disconnect the board")
	}
	if strings.Contains(command(t, "bluetoothctl", "show"), "Discovering: yes") {
		t.Error("a scan still runs")
	}
}

// connectedDevices lists the devices that BlueZ has a link with.
func connectedDevices(t *testing.T) string {
	t.Helper()
	out := command(t, "bluetoothctl", "devices", "Connected")
	if !strings.Contains(out, "Device ") {
		return ""
	}
	return out
}

// release ends the run, and checks that the jig says it is safe within 5 s, and that no Bluetooth link is left then.
func release(t *testing.T, j *jigtest.Jig, what string) {
	t.Helper()
	var out struct {
		SafeState []struct {
			Driver string
			Safe   bool
			Error  string
		} `json:"safe_state"`
	}
	began := time.Now()
	j.Observe("hold.release", "", &out)
	took := time.Since(began)
	left := connectedDevices(t)
	t.Logf("%s: safe after %s", what, took.Round(10*time.Millisecond))
	if took > 5*time.Second {
		t.Errorf("%s: the safe state took %s", what, took)
	}
	if left != "" {
		t.Errorf("%s: still connected when the jig said it was safe: %s", what, left)
	}
	if len(out.SafeState) == 0 {
		t.Errorf("%s: no safe state reported", what)
	}
	for _, d := range out.SafeState {
		if !d.Safe {
			t.Errorf("%s: %+v", what, d)
		}
	}
}

func TestBluetoothIsSafeWithinFiveSeconds(t *testing.T) {
	c := connect(t)
	j := c.Take()
	t.Cleanup(func() { j.Op("hold.release", "") })
	testfw(t, j, "ble-serve")
	freshBoot(t, j)
	addr := ask(t, j, "ble-serve a", `ble serving a as ([0-9a-f:]{17})`, 10*time.Second)[0]
	for i := 1; i <= 5; i++ {
		bleConnect(t, j, addr, nil)
		if connectedDevices(t) == "" {
			t.Fatal("BlueZ shows no link after ble.connect")
		}
		release(t, j, fmt.Sprintf("link %d", i))
		j = c.Take()
	}

	// The run ends while BlueZ connects.
	got := make(chan jigtest.Reply, 1)
	go func() { got <- j.Op("ble.connect", fmt.Sprintf(`{"address":%q,"timeout_ms":30000}`, addr)) }()
	jigtest.Eventually(t, "the board is found", func() bool {
		return strings.Contains(strings.ToLower(command(t, "bluetoothctl", "devices")), strings.ToLower(addr))
	})
	release(t, j, "during a connect")
	r := <-got
	t.Logf("the connect: %s", r.Body)
	time.Sleep(3 * time.Second)
	if left := connectedDevices(t); left != "" {
		t.Errorf("a link came up after the run ended: %s", left)
	}
}

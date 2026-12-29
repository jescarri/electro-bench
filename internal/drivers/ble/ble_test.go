package ble_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/jescarri/electro-bench/internal/cli"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/ble"
	"github.com/jescarri/electro-bench/internal/drivers/ble/fakebluez"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

const board = "24:0A:C4:00:00:01"

// bench is the jig with the Bluetooth LE driver on a private D-Bus, and a fake BlueZ there.
type bench struct {
	*jigtest.Jig
	bluez *fakebluez.BlueZ
	bus   string
}

func start(t *testing.T, opts fakebluez.Options, more ...core.Driver) *bench {
	t.Helper()
	return startWith(t, ble.Options{}, opts, more...)
}

// startWith is start with options for the driver; their Bus is the private one.
func startWith(t *testing.T, bleOpts ble.Options, opts fakebluez.Options, more ...core.Driver) *bench {
	t.Helper()
	bus := fakebluez.Bus(t)
	bz := fakebluez.Start(t, bus, opts)
	bleOpts.Bus = bus
	drivers := append([]core.Driver{ble.New(bleOpts)}, more...)
	j := jigtest.Start(t, core.Options{}, drivers...)
	return &bench{Jig: j, bluez: bz, bus: bus}
}

type event struct {
	Source, Type string
	Data         map[string]any
}

func events(t *testing.T, j *jigtest.Jig, source string) []event {
	t.Helper()
	var out struct{ Events []event }
	j.Observe("run.timeline", `{"limit":1000}`, &out)
	var mine []event
	for _, e := range out.Events {
		if e.Source == source {
			mine = append(mine, e)
		}
	}
	return mine
}

func find(t *testing.T, j *jigtest.Jig, typ string) []event {
	t.Helper()
	var found []event
	for _, e := range events(t, j, "ble") {
		if e.Type == typ {
			found = append(found, e)
		}
	}
	return found
}

const heartRate = `{"profile":{"name":"jig-hr","advertise":["180d"],"services":[
  {"uuid":"180d","characteristics":[
    {"uuid":"2a37","flags":["read","notify"],"value_hex":"0048"},
    {"uuid":"2a39","flags":["write","write-without-response"]}]},
  {"uuid":"6e400001-b5a3-f393-e0a9-e50e24dcca9e","characteristics":[
    {"uuid":"6e400003-b5a3-f393-e0a9-e50e24dcca9e","flags":["read","indicate"],"value":"hello"}]}]}}`

func TestABoardReadIsOnTheTimeline(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	b.bluez.Central(board)
	got, err := b.bluez.Read(board, "2a37", 0)
	if err != nil || string(got) != "\x00\x48" {
		t.Fatalf("read %x, %v", got, err)
	}
	reads := find(t, j, "read")
	if len(reads) != 1 || reads[0].Data["characteristic"] != "2a37" || reads[0].Data["device"] != board || reads[0].Data["value_hex"] != "0048" {
		t.Fatalf("reads on the timeline: %+v", reads)
	}
}

func TestTheJigAdvertisesTheProfile(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	var out struct {
		Name     string
		Services []string
	}
	j.Observe("ble.device-start", heartRate, &out)
	adv := b.bluez.Advertised()
	if adv["LocalName"] != "jig-hr" || adv["Type"] != "peripheral" || jsonString(adv["ServiceUUIDs"]) != `["180d"]` {
		t.Errorf("advertised %v", adv)
	}
	want := []string{"180d/2a37 read,notify", "180d/2a39 write,write-without-response",
		"6e400001-b5a3-f393-e0a9-e50e24dcca9e/6e400003-b5a3-f393-e0a9-e50e24dcca9e read,indicate"}
	if got := b.bluez.Registered(); jsonString(got) != jsonString(want) {
		t.Errorf("registered %v, want %v", got, want)
	}
	if out.Name != "jig-hr" || len(out.Services) != 2 {
		t.Errorf("result %+v", out)
	}
	if r := j.Op("ble.device-start", heartRate); r.OK || r.Error.Code != "ble_device_running" {
		t.Errorf("a second start: %s", r.Body)
	}
}

func TestWhatTheBoardDoesIsOnTheTimeline(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	b.bluez.Central(board)
	if err := b.bluez.Write(board, "2a39", []byte{1}, true); err != nil {
		t.Fatal(err)
	}
	if err := b.bluez.Write(board, "2a39", []byte("go"), false); err != nil {
		t.Fatal(err)
	}
	if err := b.bluez.Subscribe("2a37", true); err != nil {
		t.Fatal(err)
	}
	if err := b.bluez.Subscribe("2a37", false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.bluez.Read(board, "6e400003-b5a3-f393-e0a9-e50e24dcca9e", 2); err != nil {
		t.Fatal(err)
	}
	b.bluez.Gone(board)
	var got []string
	jigtest.Eventually(t, "the disconnection is on the timeline", func() bool {
		got = nil
		for _, e := range events(t, j, "ble") {
			got = append(got, e.Type+" "+jsonString(e.Data))
		}
		return len(got) > 0 && strings.HasPrefix(got[len(got)-1], "disconnected")
	})
	want := []string{
		`advertising {"address":"DC:A6:32:00:00:01","advertise":["180d"],"name":"jig-hr","services":["180d","6e400001-b5a3-f393-e0a9-e50e24dcca9e"]}`,
		`connected {"device":"24:0A:C4:00:00:01","role":"device"}`,
		`write {"characteristic":"2a39","device":"24:0A:C4:00:00:01","service":"180d","value_hex":"01","with_response":true}`,
		`write {"characteristic":"2a39","device":"24:0A:C4:00:00:01","service":"180d","value":"go","value_hex":"676f","with_response":false}`,
		`subscribed {"characteristic":"2a37","service":"180d"}`,
		`unsubscribed {"characteristic":"2a37","service":"180d"}`,
		`read {"characteristic":"6e400003-b5a3-f393-e0a9-e50e24dcca9e","device":"24:0A:C4:00:00:01","offset":2,"service":"6e400001-b5a3-f393-e0a9-e50e24dcca9e","value":"llo","value_hex":"6c6c6f"}`,
		`disconnected {"device":"24:0A:C4:00:00:01","role":"device"}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("timeline:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// keepBusy keeps every processor busy until the test ends, so that goroutines that race come out in the wrong order more often.
func keepBusy(t *testing.T) {
	t.Helper()
	busy, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() { stop(); wg.Wait() })
	for range 4 * runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for busy.Err() == nil {
				runtime.Gosched()
			}
		})
	}
}

// A board may write or subscribe in the same moment as it connects. The timeline then still shows the connection first.
func TestAConnectionComesBeforeWhatTheBoardDoes(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	keepBusy(t)
	want := []string{"advertising <nil>"}
	for i := range 50 {
		addr := fmt.Sprintf("24:0A:C4:00:01:%02X", i)
		b.bluez.Central(addr)
		want = append(want, "connected "+addr)
		if i%2 == 0 {
			if err := b.bluez.Write(addr, "2a39", []byte{1}, true); err != nil {
				t.Fatal(err)
			}
			want = append(want, "write "+addr)
		} else {
			if err := b.bluez.Subscribe("2a37", true); err != nil {
				t.Fatal(err)
			}
			want = append(want, "subscribed <nil>") // BlueZ does not say who subscribes
		}
	}
	var got []string
	for _, e := range events(t, j, "ble") {
		got = append(got, fmt.Sprintf("%s %v", e.Type, e.Data["device"]))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("timeline:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A board may send its last writes without waiting and drop the link at once. They keep their order, and come before the disconnection.
func TestWritesKeepTheirOrderUntilTheBoardGoes(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	keepBusy(t)
	want := []string{"advertising <nil>"}
	for range 30 {
		b.bluez.Central(board)
		want = append(want, "connected <nil>")
		for i := range 5 {
			if err := b.bluez.Command(board, "2a39", []byte{byte(i)}); err != nil {
				t.Fatal(err)
			}
			want = append(want, fmt.Sprintf("write %02x", i))
		}
		b.bluez.Gone(board)
		want = append(want, "disconnected <nil>")
	}
	var got []string
	jigtest.Eventually(t, "every disconnection is on the timeline", func() bool {
		got = nil
		gone := 0
		for _, e := range events(t, j, "ble") {
			got = append(got, fmt.Sprintf("%s %v", e.Type, e.Data["value_hex"]))
			if e.Type == "disconnected" {
				gone++
			}
		}
		return gone == 30
	})
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("timeline:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A request that the D-Bus library refuses never takes its turn. Those behind it still keep their order.
func TestARefusedRequestHoldsUpNoOrder(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	b.bluez.Central(board)
	want := []string{"advertising <nil>", "connected <nil>"}
	for i := range 20 {
		if i%10 == 0 {
			if err := b.bluez.Malformed("2a39"); err != nil {
				t.Fatal(err)
			}
		}
		if err := b.bluez.Command(board, "2a39", []byte{byte(i)}); err != nil {
			t.Fatal(err)
		}
		want = append(want, fmt.Sprintf("write %02x", i))
	}
	var got []string
	jigtest.Eventually(t, "every write is on the timeline", func() bool {
		got = nil
		for _, e := range events(t, j, "ble") {
			got = append(got, fmt.Sprintf("%s %v", e.Type, e.Data["value_hex"]))
		}
		return len(got) >= len(want)
	})
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("timeline:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestTheAgentChangesWhatReadsReturn(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	b.bluez.Central(board)
	j.Observe("ble.device-set", `{"characteristic":"00002A37-0000-1000-8000-00805F9B34FB","value":"72 bpm"}`, nil)
	if got, err := b.bluez.Read(board, "2a37", 0); err != nil || string(got) != "72 bpm" {
		t.Errorf("read %q, %v", got, err)
	}
	// What the board writes is what it reads next.
	if err := b.bluez.Write(board, "2a39", []byte{7}, true); err != nil {
		t.Fatal(err)
	}
	var s struct {
		Services []struct {
			Characteristics []struct {
				UUID     string
				ValueHex string `json:"value_hex"`
			}
		}
	}
	j.Observe("ble.device-status", "", &s)
	if v := s.Services[0].Characteristics[1]; v.UUID != "2a39" || v.ValueHex != "07" {
		t.Errorf("status %+v", s)
	}
	if r := j.Op("ble.device-set", `{"characteristic":"2a00","value":"x"}`); r.Error.Code != "ble_no_characteristic" {
		t.Errorf("an unknown characteristic: %s", r.Body)
	}
}

func TestNotificationsOnRequestAndOnAScript(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	b.bluez.Central(board)
	var n struct {
		Sent   bool
		Reason string
	}
	j.Observe("ble.device-notify", `{"characteristic":"2a37","value_hex":"0050"}`, &n)
	if n.Sent || n.Reason != "no_subscriber" {
		t.Errorf("with no subscriber: %+v", n)
	}
	if err := b.bluez.Subscribe("2a37", true); err != nil {
		t.Fatal(err)
	}
	j.Observe("ble.device-notify", `{"characteristic":"2a37","value_hex":"0051"}`, &n)
	if !n.Sent {
		t.Errorf("with a subscriber: %+v", n)
	}
	j.Observe("ble.device-script", `{"steps":[{"at_ms":0,"characteristic":"2a37","value_hex":"0052"},{"at_ms":50,"characteristic":"2a37","value_hex":"0053"},
		{"at_ms":100,"characteristic":"2a37"}]}`, nil)
	jigtest.Eventually(t, "the script ended", func() bool { return len(find(t, j, "script_ended")) == 1 })
	var got []string
	for _, r := range b.bluez.Received() {
		got = append(got, r.UUID+"="+hex(r.Value))
	}
	if strings.Join(got, " ") != "2a37=0051 2a37=0052 2a37=0053 2a37=0053" {
		t.Errorf("the board received %v", got)
	}
	notified := find(t, j, "notified")
	if len(notified) != 5 || notified[0].Data["sent"] != false || notified[4].Data["script_step"] != 2.0 {
		t.Errorf("notifications on the timeline: %+v", notified)
	}
	if r := j.Op("ble.device-notify", `{"characteristic":"2a39"}`); r.Error.Code != "invalid_input" {
		t.Errorf("a characteristic without notify: %s", r.Body)
	}
}

func TestAStoppedScriptSendsNoMore(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	j.Observe("ble.device-script", `{"steps":[{"at_ms":0,"characteristic":"2a37"},{"at_ms":60000,"characteristic":"2a37"}]}`, nil)
	jigtest.Eventually(t, "the first step ran", func() bool { return len(find(t, j, "notified")) == 1 })
	var s struct{ Script bool }
	j.Observe("ble.device-status", "", &s)
	if !s.Script {
		t.Error("no script runs")
	}
	j.Observe("ble.device-stop", "", nil)
	if len(find(t, j, "script_stopped")) != 1 {
		t.Error("the script did not stop")
	}
}

func TestAnInvalidProfileIsRefusedWithItsField(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	for _, c := range []struct{ profile, field string }{
		{`{"name":"","services":[]}`, "profile.name"},
		{`{"name":"x","services":[]}`, "profile.services"},
		{`{"name":"x","services":[{"uuid":"18","characteristics":[{"uuid":"2a37","flags":["read"]}]}]}`, "profile.services[0].uuid"},
		{`{"name":"x","services":[{"uuid":"180d","characteristics":[{"uuid":"2a37","flags":["read","encrypt-read"]}]}]}`,
			"profile.services[0].characteristics[0].flags[1]"},
		{`{"name":"x","services":[{"uuid":"180d","characteristics":[{"uuid":"2a37","flags":[]}]}]}`, "profile.services[0].characteristics[0].flags"},
		{`{"name":"x","services":[{"uuid":"180d","characteristics":[{"uuid":"2a37","flags":["read"]},{"uuid":"2A37","flags":["read"]}]}]}`,
			"profile.services[0].characteristics[1].uuid"},
		{`{"name":"x","services":[{"uuid":"180d","characteristics":[{"uuid":"2a37","flags":["read"],"value_hex":"zz"}]}]}`,
			"profile.services[0].characteristics[0].value_hex"},
		{`{"name":"a name that is far too long for it","services":[{"uuid":"180d","characteristics":[{"uuid":"2a37","flags":["read"]}]}]}`, "profile.name"},
		{`{"name":"jig","advertise":["180f"],"services":[{"uuid":"180d","characteristics":[{"uuid":"2a37","flags":["read"]}]}]}`, "profile.advertise[0]"},
		{`{"name":"jig-with-a-name","advertise":["6e400001-b5a3-f393-e0a9-e50e24dcca9e"],"services":[{"uuid":"6e400001-b5a3-f393-e0a9-e50e24dcca9e",
			"characteristics":[{"uuid":"2a37","flags":["read"]}]}]}`, "profile.advertise"},
	} {
		r := j.Op("ble.device-start", `{"profile":`+c.profile+`}`)
		if r.OK || r.Status != 400 || r.Error.Details["field"] != c.field || !strings.HasPrefix(r.Error.Reason, c.field+": ") {
			t.Errorf("%s: %d %s, want the field %s", c.profile, r.Status, r.Body, c.field)
		}
	}
	if b.bluez.Advertised() != nil || b.bluez.Registered() != nil {
		t.Error("something was advertised")
	}
}

func TestNoPairing(t *testing.T) {
	b := start(t, fakebluez.Options{})
	if !b.bluez.Pairable() {
		t.Fatal("the fake starts pairable")
	}
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	if b.bluez.Pairable() {
		t.Error("the adapter still accepts pairing")
	}
}

func TestBluetoothFaultsAreDifferentJigErrors(t *testing.T) {
	for _, c := range []struct {
		name string
		opts fakebluez.Options
		stop bool
		code string
	}{
		{"blocked radio", fakebluez.Options{Blocked: true}, false, "ble_radio_blocked"},
		{"no adapter", fakebluez.Options{NoAdapter: true}, false, "ble_no_adapter"},
		{"BlueZ stopped", fakebluez.Options{}, true, "ble_bluez_stopped"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := start(t, c.opts)
			if c.stop {
				b.bluez.Stop()
			}
			j := b.Take()
			r := j.Op("ble.device-start", heartRate)
			if r.OK || r.Status != 503 || r.Error.Code != c.code {
				t.Errorf("%d %s, want %s", r.Status, r.Body, c.code)
			}
			var h struct {
				Parts []struct {
					Name   string
					Usable bool
					Reason string
				}
			}
			j.Observe("health", "", &h)
			for _, p := range h.Parts {
				if p.Name == "ble" && (p.Usable || p.Reason != r.Error.Reason) {
					t.Errorf("health %+v, want %q", p, r.Error.Reason)
				}
			}
		})
	}
}

func TestBlueZStoppingEndsTheDevice(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	b.bluez.Restart()
	jigtest.Eventually(t, "the device ended", func() bool {
		var s struct{ Running bool }
		j.Observe("ble.device-status", "", &s)
		return !s.Running
	})
	if len(find(t, j, "failed")) != 1 {
		t.Error("no failure on the timeline")
	}
	j.Observe("ble.device-start", heartRate, nil)
	if b.bluez.Advertised() == nil {
		t.Error("the device did not start again")
	}
}

// esp8266 is a board driver that reports a connected chip.
type chip string

func (chip) Name() string                       { return "fakeboard" }
func (chip) Operations() []core.Operation       { return nil }
func (chip) Health(context.Context) core.Health { return core.Health{Usable: true} }
func (chip) Safe(context.Context) error         { return nil }
func (c chip) Start(_ context.Context, cr *core.Core) error {
	cr.Offer(core.ConnectedBoard(c))
	return nil
}
func (c chip) ConnectedBoard() (string, string, error) { return "d1-mini-" + string(c), string(c), nil }

func TestABoardWithoutBluetoothIsReportedFromTheBenchConfig(t *testing.T) {
	b := start(t, fakebluez.Options{}, chip("esp8266"))
	j := b.Take()
	r := j.Op("ble.device-start", heartRate)
	if r.OK || r.Status != 409 || r.Error.Code != "ble_not_on_chip" || r.Error.Details["chip"] != "esp8266" ||
		!strings.Contains(r.Error.Reason, "bench config") {
		t.Errorf("%d %s", r.Status, r.Body)
	}
	b32 := start(t, fakebluez.Options{}, chip("esp32"))
	b32.Take().Observe("ble.device-start", heartRate, nil)
}

func TestTheSafeStateEndsTheDevice(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	j.Observe("ble.device-start", heartRate, nil)
	b.bluez.Central(board)
	jigtest.Eventually(t, "the board connected", func() bool { return len(find(t, j, "connected")) == 1 })
	j.Observe("hold.release", "", nil)
	if b.bluez.Advertised() != nil || b.bluez.Registered() != nil {
		t.Error("the jig still advertises or offers services")
	}
	if _, err := b.bluez.Read(board, "2a37", 0); err == nil {
		t.Error("the services still answer")
	}
	jigtest.Eventually(t, "the board is disconnected", func() bool {
		var s struct{ Connected []string }
		b.Observe("ble.device-status", "", &s)
		return len(s.Connected) == 0
	})
}

func hex(b []byte) string { return fmt.Sprintf("%x", b) }

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestTheCLIReadsTheProfileFromAFile(t *testing.T) {
	b := start(t, fakebluez.Options{})
	home := t.TempDir()
	env := map[string]string{"HOME": home, "JIG_URL": b.URL, "JIG_TOKEN": b.Token}
	jig := func(args ...string) (string, int) {
		var out bytes.Buffer
		tool := &cli.CLI{Stdin: strings.NewReader(""), Stdout: &out, Getenv: func(k string) string { return env[k] }}
		code := tool.Run(context.Background(), args)
		return out.String(), code
	}
	if out, code := jig("hold", "take"); code != 0 {
		t.Fatal(out)
	}
	profile := filepath.Join(t.TempDir(), "hr.json")
	var in struct{ Profile json.RawMessage }
	if err := json.Unmarshal([]byte(heartRate), &in); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, in.Profile, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := jig("ble", "device-start", "--profile", "@"+profile); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if b.bluez.Advertised()["LocalName"] != "jig-hr" {
		t.Error("not advertised")
	}
	if out, code := jig("ble", "device-start", "--profile", "@"+profile+".missing"); code != 2 {
		t.Errorf("a missing file: exit %d %s", code, out)
	}
}

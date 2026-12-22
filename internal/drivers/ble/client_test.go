package ble_test

import (
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/drivers/ble/fakebluez"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

func TestAScanThatBlueZRefusesIsAJigError(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.RefuseScans("org.bluez.Error.InProgress")
	j := b.Take()
	r := j.Op("ble.scan", `{"timeout_ms":100}`)
	if r.OK || r.Status != 503 || r.Error.Code != "ble_scan_failed" {
		t.Errorf("%d %s", r.Status, r.Body)
	}
}

const peripheral = "24:0A:C4:00:00:02"

func testfwServer(services ...fakebluez.Service) fakebluez.Peripheral {
	if services == nil {
		services = []fakebluez.Service{{UUID: "e1ec7b00-0000-4000-8000-000000000001", Characteristics: []*fakebluez.Char{
			{UUID: "e1ec7b00-0000-4000-8000-000000000002", Flags: []string{"read"}, Value: []byte("counter 1")},
			{UUID: "e1ec7b00-0000-4000-8000-000000000003", Flags: []string{"write", "write-without-response"}},
			{UUID: "e1ec7b00-0000-4000-8000-000000000004", Flags: []string{"read", "notify"}, Value: []byte("n")},
		}}}
	}
	return fakebluez.Peripheral{Address: peripheral, Name: "testfw", RSSI: -48, Services: services}
}

func TestAScanReportsWhatItSaw(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := b.Take()
	var out struct {
		Devices []struct {
			Address, Name string
			RSSI          int
			Services      []string
		}
		ScannedMS int `json:"scanned_ms"`
	}
	r := j.Op("ble.scan", `{"timeout_ms":200}`)
	if !r.OK || !strings.Contains(r.Body, `"devices":[]`) {
		t.Fatalf("an empty scan: %s", r.Body)
	}
	b.bluez.Add(testfwServer())
	j.Observe("ble.scan", `{"timeout_ms":5000,"name":"testfw"}`, &out)
	if len(out.Devices) != 1 || out.Devices[0].Address != peripheral || out.Devices[0].Name != "testfw" || out.Devices[0].RSSI != -48 ||
		jsonString(out.Devices[0].Services) != `["e1ec7b00-0000-4000-8000-000000000001"]` {
		t.Errorf("scan: %+v", out)
	}
	if out.ScannedMS >= 5000 {
		t.Errorf("the scan did not stop when it saw the name: %d ms", out.ScannedMS)
	}
	if b.bluez.Discovering() {
		t.Error("the scan still runs")
	}
}

func connected(t *testing.T, b *bench) *jigtest.Jig {
	t.Helper()
	b.bluez.Add(testfwServer())
	j := b.Take()
	j.Observe("ble.connect", `{"address":"`+peripheral+`","timeout_ms":3000}`, nil)
	return j
}

func TestTheJigConnectsAndUsesTheBoardsServices(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	j := b.Take()
	var s struct {
		Address  string
		Services []struct {
			UUID            string
			Characteristics []struct {
				UUID  string
				Flags []string
			}
		}
	}
	j.Observe("ble.connect", `{"address":"24:0a:c4:00:00:02"}`, &s)
	if s.Address != peripheral || len(s.Services) != 1 || len(s.Services[0].Characteristics) != 3 ||
		jsonString(s.Services[0].Characteristics[1].Flags) != `["write","write-without-response"]` {
		t.Errorf("services %+v", s)
	}
	var read struct{ Value string }
	j.Observe("ble.read", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000002"}`, &read)
	if read.Value != "counter 1" {
		t.Errorf("read %+v", read)
	}
	j.Observe("ble.write", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000003","value_hex":"0102"}`, nil)
	j.Observe("ble.write", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000003","value":"go","without_response":true}`, nil)
	if w := b.bluez.Written(peripheral, "e1ec7b00-0000-4000-8000-000000000003"); hex(w[0]) != "0102" || string(w[1]) != "go" || len(w) != 2 {
		t.Errorf("the board got %q", w)
	}
	if r := j.Op("ble.write", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000002","value":"x"}`); r.OK || r.Error.Code != "ble_gatt_failed" ||
		!strings.Contains(r.Error.Reason, "Write not permitted") {
		t.Errorf("a write the board does not allow: %s", r.Body)
	}

	notify := "e1ec7b00-0000-4000-8000-000000000004"
	j.Observe("ble.subscribe", `{"characteristic":"`+notify+`"}`, nil)
	var w struct {
		Received     bool
		Notification struct {
			Seq            int
			Characteristic string
			Value          string
		}
		Next int
	}
	j.Observe("ble.wait", `{"timeout_ms":50}`, &w)
	if w.Received {
		t.Errorf("a notification before any was sent: %+v", w)
	}
	b.bluez.Notify(peripheral, notify, []byte("one"))
	b.bluez.Notify(peripheral, notify, []byte("two"))
	j.Observe("ble.wait", `{"timeout_ms":2000}`, &w)
	if !w.Received || w.Notification.Value != "one" || w.Notification.Characteristic != notify || w.Next != 1 {
		t.Errorf("first wait %+v", w)
	}
	j.Observe("ble.wait", `{"timeout_ms":2000}`, &w)
	if !w.Received || w.Notification.Value != "two" {
		t.Errorf("second wait %+v", w)
	}
	j.Observe("ble.wait", `{"timeout_ms":2000,"from":0}`, &w)
	if w.Notification.Value != "one" {
		t.Errorf("waiting from 0: %+v", w)
	}
	got := find(t, j, "notification")
	if len(got) != 2 || got[1].Data["value"] != "two" || got[1].Data["device"] != peripheral {
		t.Errorf("notifications on the timeline: %+v", got)
	}
	if c := find(t, j, "connected"); len(c) != 1 || c[0].Data["role"] != "client" {
		t.Errorf("connection on the timeline: %+v", c)
	}
}

// BlueZ changes a characteristic's Value after a read too, as it does for a notification; neither kind of read is a notification.
func TestAReadIsNotANotification(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	j := b.Take()
	j.Observe("ble.connect", `{"address":"24:0a:c4:00:00:02"}`, nil)
	notify := "e1ec7b00-0000-4000-8000-000000000004"
	j.Observe("ble.subscribe", `{"characteristic":"`+notify+`"}`, nil)
	j.Observe("ble.read", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000002"}`, nil)
	j.Observe("ble.read", `{"characteristic":"`+notify+`"}`, nil)
	var w struct {
		Received     bool
		Notification struct{ Value string }
	}
	j.Observe("ble.wait", `{"timeout_ms":300}`, &w)
	if w.Received {
		t.Errorf("a read came back as a notification: %+v", w)
	}
	b.bluez.Notify(peripheral, notify, []byte("sent"))
	j.Observe("ble.wait", `{"timeout_ms":2000}`, &w)
	if !w.Received || w.Notification.Value != "sent" {
		t.Errorf("the notification after the reads: %+v", w)
	}
	// A read before subscribing leaves nothing behind: the same value notified afterwards is a notification.
	unsubscribed := "e1ec7b00-0000-4000-8000-000000000004"
	j.Observe("ble.unsubscribe", `{"characteristic":"`+unsubscribed+`"}`, nil)
	var read struct{ Value string }
	j.Observe("ble.read", `{"characteristic":"`+unsubscribed+`"}`, &read)
	j.Observe("ble.subscribe", `{"characteristic":"`+unsubscribed+`"}`, nil)
	b.bluez.Notify(peripheral, unsubscribed, []byte(read.Value))
	j.Observe("ble.wait", `{"timeout_ms":2000}`, &w)
	if !w.Received || w.Notification.Value != read.Value {
		t.Errorf("a notification with the value of an earlier read: %+v", w)
	}
	if got := find(t, j, "notification"); len(got) != 2 {
		t.Errorf("notifications on the timeline: %+v", got)
	}
	var st struct{ Notifications int }
	j.Observe("ble.client-status", "", &st)
	if st.Notifications != 2 {
		t.Errorf("client-status counts %d notifications", st.Notifications)
	}
}

// A board may notify as soon as the jig subscribes, before BlueZ answers the subscription.
func TestANotificationRightAtTheSubscription(t *testing.T) {
	b := start(t, fakebluez.Options{})
	server := testfwServer()
	notify := "e1ec7b00-0000-4000-8000-000000000004"
	server.Services[0].Characteristics[2].OnSubscribe = []byte("hello")
	b.bluez.Add(server)
	j := b.Take()
	j.Observe("ble.connect", `{"address":"24:0a:c4:00:00:02"}`, nil)
	j.Observe("ble.subscribe", `{"characteristic":"`+notify+`"}`, nil)
	var w struct {
		Received     bool
		Notification struct{ Value string }
	}
	j.Observe("ble.wait", `{"timeout_ms":2000}`, &w)
	if !w.Received || w.Notification.Value != "hello" {
		t.Errorf("the first notification: %+v", w)
	}
}

func TestTheBoardDisconnecting(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := connected(t, b)
	b.bluez.Gone(peripheral)
	jigtest.Eventually(t, "the disconnection is on the timeline", func() bool {
		d := find(t, j, "disconnected")
		return len(d) == 1 && d[0].Data["role"] == "client"
	})
	r := j.Op("ble.read", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000002"}`)
	if r.OK || r.Error.Code != "ble_not_connected" || !strings.Contains(r.Error.Reason, "disconnected at") {
		t.Errorf("a read after the board left: %s", r.Body)
	}
	if r := j.Op("ble.wait", `{"timeout_ms":1000}`); r.OK || r.Error.Code != "ble_not_connected" {
		t.Errorf("a wait after the board left: %s", r.Body)
	}
	var s struct{ Connected bool }
	j.Observe("ble.client-status", "", &s)
	if s.Connected {
		t.Error("still connected")
	}
	// The board comes back.
	j.Observe("ble.connect", `{"address":"`+peripheral+`","timeout_ms":3000}`, nil)
	j.Observe("ble.read", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000002"}`, nil)
}

func TestNewFirmwareMeansNewServicesNotACachedList(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := connected(t, b)
	j.Observe("ble.disconnect", "", nil)
	b.bluez.Add(testfwServer(fakebluez.Service{UUID: "e1ec7b00-0000-4000-8000-0000000000b1", Characteristics: []*fakebluez.Char{
		{UUID: "e1ec7b00-0000-4000-8000-0000000000b2", Flags: []string{"read"}, Value: []byte("b")}}}))
	var s struct {
		Services []struct{ UUID string }
	}
	j.Observe("ble.connect", `{"address":"`+peripheral+`","timeout_ms":3000}`, &s)
	if len(s.Services) != 1 || s.Services[0].UUID != "e1ec7b00-0000-4000-8000-0000000000b1" {
		t.Errorf("services after new firmware: %+v", s)
	}
	j.Observe("ble.services", "", &s)
	if len(s.Services) != 1 || s.Services[0].UUID != "e1ec7b00-0000-4000-8000-0000000000b1" {
		t.Errorf("ble.services: %+v", s)
	}
}

func TestBothRolesAtOnce(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := connected(t, b)
	j.Observe("ble.device-start", heartRate, nil)
	b.bluez.Central(board)
	if v, err := b.bluez.Read(board, "2a37", 0); err != nil || hex(v) != "0048" {
		t.Errorf("the device role: %x %v", v, err)
	}
	j.Observe("ble.read", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000002"}`, nil)
	var s struct{ Connected []string }
	j.Observe("ble.device-status", "", &s)
	if jsonString(s.Connected) != `["`+board+`","`+peripheral+`"]` {
		t.Errorf("connected %v", s.Connected)
	}
	if r := j.Op("ble.connect", `{"address":"24:0A:C4:00:00:09"}`); r.OK || r.Error.Code != "ble_client_connected" {
		t.Errorf("a second client connection: %s", r.Body)
	}
}

func TestTheSafeStateEndsTheClient(t *testing.T) {
	b := start(t, fakebluez.Options{})
	j := connected(t, b)
	scanned := make(chan jigtest.Reply, 1)
	go func() { scanned <- j.Op("ble.scan", `{"timeout_ms":30000}`) }()
	jigtest.Eventually(t, "the scan runs", b.bluez.Discovering)
	j.Observe("hold.release", "", nil)
	<-scanned
	if b.bluez.Discovering() {
		t.Error("the scan still runs")
	}
	var s struct{ Connected []string }
	b.Observe("ble.device-status", "", &s)
	if len(s.Connected) != 0 {
		t.Errorf("still connected: %v", s.Connected)
	}
}

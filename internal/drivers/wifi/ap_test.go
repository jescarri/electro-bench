package wifi_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/jigtest"
)

const apInput = `{"ssid":"bench","password":"s3cret-pass","channel":6}`

type status struct {
	Mode string `json:"mode"`
	AP   *struct {
		SSID     string `json:"ssid"`
		Address  string `json:"address"`
		Internet bool   `json:"internet"`
		Devices  []struct {
			MAC, IP, Hostname string
		} `json:"devices"`
	} `json:"access_point"`
	LastError *struct{ Code, Reason string } `json:"last_error"`
}

func wifiStatus(j *jigtest.Jig) status {
	j.T.Helper()
	var s status
	j.Observe("wifi.status", "", &s)
	return s
}

func TestASecondModeIsRefusedAndNamesTheCurrentMode(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", apInput, nil)

	r := j.Op("wifi.ap-start", `{"ssid":"other"}`)
	if r.OK || r.Status != 409 || r.Error.Code != "wifi_mode" || r.Error.Details["mode"] != "access_point" ||
		!strings.Contains(r.Error.Reason, "access_point") {
		t.Fatalf("got %d %s", r.Status, r.Body)
	}
	if n := len(f.starts("hostapd")); n != 1 {
		t.Fatalf("hostapd started %d times", n)
	}
	if s := wifiStatus(j); s.Mode != "access_point" || s.AP.SSID != "bench" || s.AP.Address != "192.168.50.1" {
		t.Fatalf("status %+v", s)
	}
}

func TestInvalidSettingsAreRefusedBeforeTheRadioIsTouched(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	_, _, _, before := f.sys.state()
	for _, in := range []string{
		`{"ssid":""}`,
		`{"ssid":"123456789012345678901234567890123"}`,
		`{"ssid":"bench","password":"short"}`,
		`{"ssid":"bench","password":"new\nline-in-it"}`,
		`{"ssid":"bench","channel":12}`,
		`{"ssid":"bench","channel":-1}`,
	} {
		if r := j.Op("wifi.ap-start", in); r.Status != 400 || r.Error.Code != "invalid_input" {
			t.Fatalf("%s: got %d %s", in, r.Status, r.Body)
		}
	}
	if _, _, _, after := f.sys.state(); after != before || f.starts("hostapd") != nil {
		t.Fatal("the network was changed for an invalid request")
	}
}

func TestTheFirewallIsLoadedBeforeTheRadioStarts(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", apInput, nil)
	table, addrs, sysctl, _ := f.sys.state()
	if len(addrs) != 1 || addrs[0] != "192.168.50.1/24" || sysctl["net/ipv6/conf/wlan0/disable_ipv6"] != "1" {
		t.Fatalf("addresses %v, sysctl %v", addrs, sysctl)
	}
	f.sys.mu.Lock()
	cmds := strings.Join(f.sys.commands, "\n")
	f.sys.mu.Unlock()
	if i := strings.LastIndex(cmds, "nft -f"); i < 0 || i > strings.LastIndex(cmds, "ip link set wlan0 up") {
		t.Fatalf("the firewall is not loaded before the interface comes up:\n%s", cmds)
	}
	for _, want := range []string{
		`iifname "wlan0" jump from_wifi`,
		"meta nfproto ipv6 drop",
		"udp dport 67 accept",
		"ip daddr 192.168.50.1 udp dport 53 accept",
		"ip daddr 192.168.50.1 tcp dport { 53, 1883 } accept",
		`oifname "wlan0" drop`,
	} {
		if !strings.Contains(table, want) {
			t.Fatalf("the firewall lacks %q:\n%s", want, table)
		}
	}
	if strings.Contains(table, "masquerade") || strings.Contains(table, `oifname "eth0" ip saddr`) {
		t.Fatalf("internet access is on by default:\n%s", table)
	}
	conf := f.starts("hostapd")[0].File
	for _, want := range []string{"interface=wlan0", "ssid2=" + "62656e6368", "channel=6", "country_code=CA", "wpa_passphrase=s3cret-pass"} {
		if !strings.Contains(conf, want) {
			t.Fatalf("hostapd.conf lacks %q:\n%s", want, conf)
		}
	}
	if fi, err := os.Stat(filepath.Join(f.dir, "run", "hostapd.conf")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("hostapd.conf: %v %v", fi.Mode(), err)
	}
}

func TestDevicesJoiningAndLeavingAreOnTheTimeline(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", apInput, nil)

	f.say("hostapd", "wlan0: AP-STA-CONNECTED 94:b9:7e:fa:5a:a8")
	waitEvent(j, "joined")
	f.say("dnsmasq", "dnsmasq-dhcp: DHCPACK(wlan0) 192.168.50.23 94:b9:7e:fa:5a:a8 esp32-fa5aa8")
	if e := waitEvent(j, "address"); e.Data["ip"] != "192.168.50.23" || e.Data["mac"] != "94:b9:7e:fa:5a:a8" || e.Data["hostname"] != "esp32-fa5aa8" {
		t.Fatalf("address event %+v", e)
	}
	if s := wifiStatus(j); len(s.AP.Devices) != 1 || s.AP.Devices[0].IP != "192.168.50.23" {
		t.Fatalf("status %+v", s.AP)
	}
	f.say("hostapd", "wlan0: AP-STA-DISCONNECTED 94:b9:7e:fa:5a:a8")
	if e := waitEvent(j, "left"); e.Data["ip"] != "192.168.50.23" {
		t.Fatalf("left event %+v", e)
	}
	if s := wifiStatus(j); len(s.AP.Devices) != 0 {
		t.Fatalf("status %+v", s.AP)
	}
}

func TestInternetAccessSwitchesWithoutRestartingTheAccessPoint(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", apInput, nil)
	resolv := filepath.Join(f.dir, "run", "resolv.conf")
	if b, _ := os.ReadFile(resolv); len(b) != 0 {
		t.Fatalf("DNS is passed on with internet off: %q", b)
	}

	j.Observe("wifi.internet", `{"on":true}`, nil)
	table, _, sysctl, _ := f.sys.state()
	if !strings.Contains(table, `oifname "eth0" ip saddr 192.168.50.0/24 ip daddr != @private4 accept`) ||
		!strings.Contains(table, `oifname "eth0" ip saddr 192.168.50.0/24 masquerade`) {
		t.Fatalf("internet is not on:\n%s", table)
	}
	if sysctl["net/ipv4/conf/wlan0/forwarding"] != "1" || sysctl["net/ipv4/conf/eth0/forwarding"] != "1" {
		t.Fatalf("forwarding %v", sysctl)
	}
	if b, _ := os.ReadFile(resolv); string(b) != "nameserver 10.10.20.2\n" {
		t.Fatalf("resolv.conf %q", b)
	}
	if s := wifiStatus(j); !s.AP.Internet {
		t.Fatal("status says internet is off")
	}
	waitEvent(j, "internet")

	j.Observe("wifi.internet", `{"on":false}`, nil)
	table, _, sysctl, _ = f.sys.state()
	if strings.Contains(table, "masquerade") || sysctl["net/ipv4/conf/wlan0/forwarding"] != "0" {
		t.Fatalf("internet is still on:\n%s %v", table, sysctl)
	}
	if b, _ := os.ReadFile(resolv); len(b) != 0 {
		t.Fatalf("resolv.conf %q", b)
	}
	if len(f.starts("hostapd")) != 1 || len(f.starts("dnsmasq")) != 1 {
		t.Fatal("a program was restarted")
	}
	if r := j.Op("wifi.off", ""); !r.OK {
		t.Fatal(r.Body)
	}
	if r := j.Op("wifi.internet", `{"on":true}`); r.Status != 409 || r.Error.Details["mode"] != "off" {
		t.Fatalf("internet without an access point: %s", r.Body)
	}
}

func TestTheAccessPointCanStartWithInternet(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", `{"ssid":"open","internet":true}`, nil)
	if s := wifiStatus(j); !s.AP.Internet {
		t.Fatal("internet is off")
	}
	if conf := f.starts("hostapd")[0].File; strings.Contains(conf, "wpa=") {
		t.Fatalf("an open network has WPA:\n%s", conf)
	}
}

func TestHostapdFailingIsAJigErrorAndTheWiFiStaysOff(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	f.fail("hostapd", "Could not determine operating frequency\nwlan0: Unable to setup interface.\n")
	r := j.Op("wifi.ap-start", apInput)
	if r.OK || r.Status != 503 || r.Error.Code != "wifi_failed" || !strings.Contains(r.Error.Reason, "Unable to setup interface") {
		t.Fatalf("got %d %s", r.Status, r.Body)
	}
	if s := wifiStatus(j); s.Mode != "off" {
		t.Fatalf("mode %s", s.Mode)
	}
	if table, addrs, _, _ := f.sys.state(); table != "" || len(addrs) != 0 {
		t.Fatalf("the network was not put back: %q %v", table, addrs)
	}
}

func TestHostapdDyingTurnsTheWiFiOffWithAReason(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", apInput, nil)
	f.say("hostapd", "die")
	e := waitEvent(j, "failed")
	if e.Data["program"] != "hostapd" {
		t.Fatalf("event %+v", e)
	}
	var s status
	jigtest.Eventually(t, "the WiFi is off", func() bool { s = wifiStatus(j); return s.Mode == "off" && s.LastError != nil })
	if s.LastError.Code != "wifi_failed" || !strings.Contains(s.LastError.Reason, "hostapd ended") {
		t.Fatalf("last error %+v", s.LastError)
	}
	if table, _, _, _ := f.sys.state(); table != "" {
		t.Fatal("the firewall table is still loaded")
	}
	// dnsmasq went with it, and a new access point can start.
	j.Observe("wifi.ap-start", apInput, nil)
	if s := wifiStatus(j); s.Mode != "access_point" || s.LastError != nil {
		t.Fatalf("status %+v", s)
	}
}

func TestTheSafeStateTurnsTheWiFiOffAndRemovesTheFirewall(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", apInput, nil)
	j.Observe("wifi.internet", `{"on":true}`, nil)
	j.Observe("hold.release", "", nil)

	table, addrs, sysctl, _ := f.sys.state()
	if table != "" || len(addrs) != 0 || sysctl["net/ipv4/conf/wlan0/forwarding"] != "0" || sysctl["net/ipv4/conf/eth0/forwarding"] != "0" {
		t.Fatalf("table %q, addresses %v, sysctl %v", table, addrs, sysctl)
	}
	if s := wifiStatus(j); s.Mode != "off" {
		t.Fatalf("mode %s", s.Mode)
	}
}

func TestTheServiceStartsWithoutALeftoverFirewall(t *testing.T) {
	f := newFakes(t)
	f.sys.table = "table inet jig { }" // from a service that crashed
	startJig(t, f, nil)
	if table, _, _, _ := f.sys.state(); table != "" {
		t.Fatal("the leftover table is still loaded")
	}
}

func TestPasswordsAreNotInLogsOrRunRecords(t *testing.T) {
	f := newFakes(t)
	j, log := startJig(t, f, nil)
	f.fail("hostapd", "wlan0: invalid passphrase s3cret-pass\n")
	j.Op("wifi.ap-start", apInput)
	if err := os.Remove(filepath.Join(f.dir, "hostapd.fail")); err != nil {
		t.Fatal(err)
	}
	j.Observe("wifi.ap-start", apInput, nil)
	b, err := json.Marshal(timeline(j))
	if err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{"timeline": string(b), "log": log.String()} {
		if strings.Contains(text, "s3cret-pass") {
			t.Fatalf("the %s holds the password:\n%s", what, text)
		}
	}
	if !strings.Contains(string(b), "[secret]") {
		t.Fatalf("the timeline does not show where the password was:\n%s", b)
	}
}

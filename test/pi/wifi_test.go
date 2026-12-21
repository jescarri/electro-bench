//go:build pi

package pi

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/jigtest"
)

// ask sends a command to the test firmware and waits for a line that matches pattern. It returns the groups.
func ask(t *testing.T, j *jigtest.Jig, command, pattern string, timeout time.Duration) []string {
	t.Helper()
	groups, ok := tryAsk(t, j, command, pattern, timeout)
	if !ok {
		t.Fatalf("%s: no %q after %s", command, pattern, timeout)
	}
	return groups
}

func tryAsk(t *testing.T, j *jigtest.Jig, command, pattern string, timeout time.Duration) ([]string, bool) {
	t.Helper()
	var wrote struct{ Position int64 }
	j.Observe("serial.write", fmt.Sprintf(`{"text":%q,"newline":true}`, command), &wrote)
	var w struct {
		Matched bool
		Groups  []string
	}
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":%q,"from":%d,"timeout_ms":%d}`, pattern, wrote.Position, timeout.Milliseconds()), &w)
	return w.Groups, w.Matched
}

var flashedOnce bool

// askSecret sends a command that ends in a password, which the jig keeps out of its log and the timeline.
func askSecret(t *testing.T, j *jigtest.Jig, command, secret, pattern string, timeout time.Duration) []string {
	t.Helper()
	var wrote struct{ Position int64 }
	j.Observe("serial.write", fmt.Sprintf(`{"text":%q}`, command), &wrote)
	j.Observe("serial.write", fmt.Sprintf(`{"secret":%q,"newline":true}`, secret), nil)
	var w struct {
		Matched bool
		Groups  []string
	}
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":%q,"from":%d,"timeout_ms":%d}`, pattern, wrote.Position, timeout.Milliseconds()), &w)
	if !w.Matched {
		t.Fatalf("%s: no %q after %s", command, pattern, timeout)
	}
	return w.Groups
}

// testfw flashes the test firmware of this build, once for all tests, and checks that it knows a command.
func testfw(t *testing.T, j *jigtest.Jig, command string) {
	t.Helper()
	if !flashedOnce {
		flashed(t, j, startFlash(t, j, upload(t, j), ""))
		flashedOnce = true
	}
	ask(t, j, "help", `(?m)^\s+`+regexp.QuoteMeta(command)+` `, 3*time.Second)
}

// tcpTry has the board open a TCP connection. A refused connection ends at once; a dropped one after 1.5 s.
func tcpTry(t *testing.T, j *jigtest.Jig, host string, port int) (connected bool, ms int) {
	t.Helper()
	g := ask(t, j, fmt.Sprintf("tcp-try %s %d", host, port),
		fmt.Sprintf(`tcp-try %s %d (connected|failed) after (\d+) ms`, regexp.QuoteMeta(host), port), 10*time.Second)
	ms, _ = strconv.Atoi(g[1])
	return g[0] == "connected", ms
}

// reachable says whether the Pi let the connection through: it connected, or something answered that nothing listens.
func reachable(t *testing.T, j *jigtest.Jig, host string, port int) bool {
	t.Helper()
	ok, ms := tcpTry(t, j, host, port)
	t.Logf("board to %s:%d: connected %v after %d ms", host, port, ok, ms)
	return ok || ms < 1000
}

func randomSSID() (ssid, password string) {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	p := make([]byte, 8)
	_, _ = rand.Read(p)
	return "jig-test-" + hex.EncodeToString(b), hex.EncodeToString(p)
}

type wifiEvent struct {
	Source, Type string
	Data         map[string]any
}

func wifiEvents(t *testing.T, j *jigtest.Jig) []wifiEvent {
	t.Helper()
	var out struct{ Events []wifiEvent }
	j.Observe("run.timeline", `{"limit":1000}`, &out)
	var list []wifiEvent
	for _, e := range out.Events {
		if e.Source == "wifi" {
			list = append(list, e)
		}
	}
	return list
}

// joinAP starts the jig's access point and has the board join it. It returns the board's address.
func joinAP(t *testing.T, j *jigtest.Jig, internet bool) (ip, ssid, password string) {
	t.Helper()
	ssid, password = randomSSID()
	j.Observe("wifi.ap-start", fmt.Sprintf(`{"ssid":%q,"password":%q,"internet":%v}`, ssid, password, internet), nil)
	g := askSecret(t, j, "wifi-join "+ssid+" ", password, `wifi (joined (\S+)|join failed.*)`, 30*time.Second)
	if g[1] == "" {
		t.Fatalf("the board did not join: %s", g[0])
	}
	return g[1], ssid, password
}

func TestTheBoardJoinsTheAccessPointAndReachesOnlyWhatItMay(t *testing.T) {
	j := connect(t).Take()
	t.Cleanup(func() { j.Op("hold.release", "") }) // the test releases it itself, unless it fails first
	testfw(t, j, "tcp-try")
	ip, _, password := joinAP(t, j, false)

	jigtest.Eventually(t, "the board's address on the timeline", func() bool {
		for _, e := range wifiEvents(t, j) {
			if e.Type == "address" && e.Data["ip"] == ip {
				return true
			}
		}
		return false
	})
	var s struct {
		AP struct{ Devices []struct{ IP string } } `json:"access_point"`
	}
	j.Observe("wifi.status", "", &s)
	if len(s.AP.Devices) != 1 || s.AP.Devices[0].IP != ip {
		t.Fatalf("status %+v", s)
	}
	if out := command(t, "ip", "-6", "addr", "show", "dev", "wlan0"); out != "" {
		t.Errorf("wlan0 has IPv6 addresses: %s", out)
	}

	// Internet off: DNS and the broker port on the Pi, nothing else.
	if !reachable(t, j, "192.168.50.1", 53) || !reachable(t, j, "192.168.50.1", 1883) {
		t.Error("DNS or the broker port on the Pi is blocked")
	}
	for _, to := range []struct {
		host string
		port int
	}{{"192.168.50.1", 8080}, {"192.168.50.1", 8081}, {"192.168.50.1", 22}, {eth0(t), 8080}, {eth0(t), 22}, {"192.168.2.1", 80}, {"1.1.1.1", 80}} {
		if reachable(t, j, to.host, to.port) {
			t.Errorf("the board reaches %s:%d", to.host, to.port)
		}
	}
	if g := ask(t, j, "dns example.com", `dns example.com (\S+)`, 15*time.Second); g[0] != "failed" {
		t.Errorf("example.com resolves with internet off: %s", g[0])
	}
	if out := command(t, "sysctl", "-n", "net.ipv4.conf.wlan0.forwarding", "net.ipv4.conf.eth0.forwarding"); out != "0\n0" {
		t.Errorf("forwarding with internet off: %q", out)
	}

	// Internet on: public addresses, but still nothing private on the Ethernet side, and the board stays connected.
	j.Observe("wifi.internet", `{"on":true}`, nil)
	if g := ask(t, j, "dns example.com", `dns example.com (\S+)`, 15*time.Second); g[0] == "failed" {
		t.Error("example.com does not resolve with internet on")
	}
	if !reachable(t, j, "1.1.1.1", 80) {
		t.Error("the board does not reach 1.1.1.1 with internet on")
	}
	for _, to := range []struct {
		host string
		port int
	}{{"192.168.2.1", 80}, {eth0(t), 8080}, {eth0(t), 22}, {"192.168.50.1", 8080}, {"10.10.20.2", 53}} {
		if reachable(t, j, to.host, to.port) {
			t.Errorf("with internet on, the board reaches %s:%d", to.host, to.port)
		}
	}
	j.Observe("wifi.internet", `{"on":false}`, nil)
	if reachable(t, j, "1.1.1.1", 80) {
		t.Error("the board still reaches 1.1.1.1 after internet was switched off")
	}
	if g := ask(t, j, "wifi-status", `wifi status (\S+) ip (\S+)`, 5*time.Second); g[0] != "connected" || g[1] != ip {
		t.Errorf("the board lost its connection: %v", g)
	}
	for _, e := range wifiEvents(t, j) {
		if e.Type == "left" {
			t.Errorf("the board left: %+v", e)
		}
	}

	// The safe state removes everything.
	j.Observe("hold.release", "", nil)
	if out, _ := exec.Command("nft", "list", "table", "inet", "jig").CombinedOutput(); !strings.Contains(string(out), "No such file") {
		t.Errorf("the firewall table is still there: %s", out)
	}
	if out := command(t, "sysctl", "-n", "net.ipv4.conf.wlan0.forwarding", "net.ipv4.conf.eth0.forwarding"); out != "0\n0" {
		t.Errorf("forwarding after the run: %q", out)
	}
	if exec.Command("pgrep", "-x", "hostapd|dnsmasq").Run() == nil {
		t.Error("hostapd or dnsmasq still runs")
	}
	var record struct{ Events []json.RawMessage }
	j.Observe("run.timeline", fmt.Sprintf(`{"run":%q,"limit":1000}`, j.Run), &record)
	b, _ := json.Marshal(record)
	if !strings.Contains(string(b), `"type":"address"`) {
		t.Errorf("the saved timeline has no address event: %s", b)
	}
	if strings.Contains(string(b), password) || strings.Contains(command(t, "journalctl", "-u", "jigd", "--since", "-10min"), password) {
		t.Error("the password is in the timeline or the log")
	}
}

func TestHostapdDyingTurnsTheWiFiOff(t *testing.T) {
	j := hold(t)
	ssid, password := randomSSID()
	j.Observe("wifi.ap-start", fmt.Sprintf(`{"ssid":%q,"password":%q}`, ssid, password), nil)
	command(t, "pkill", "-9", "-x", "hostapd")
	var s struct {
		Mode      string
		LastError *struct{ Code, Reason string } `json:"last_error"`
	}
	jigtest.Eventually(t, "the WiFi is off", func() bool {
		j.Observe("wifi.status", "", &s)
		return s.Mode == "off" && s.LastError != nil
	})
	if s.LastError.Code != "wifi_failed" || !strings.Contains(s.LastError.Reason, "hostapd") {
		t.Errorf("last error %+v", s.LastError)
	}
	if exec.Command("pgrep", "-x", "dnsmasq").Run() == nil {
		t.Error("dnsmasq still runs")
	}
}

func eth0(t *testing.T) string {
	t.Helper()
	return strings.TrimPrefix(strings.TrimSuffix(connect(t).URL, ":8080"), "http://")
}

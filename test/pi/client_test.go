//go:build pi

package pi

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/jigtest"
)

type httpAnswer struct {
	Answered bool
	Reason   string
	Status   int
	Body     string
	URL      string
}

// boardAP starts the test firmware's own access point and returns its SSID, password and address.
func boardAP(t *testing.T, j *jigtest.Jig, ip string) (ssid, password, address string) {
	t.Helper()
	ssid, password = randomSSID()
	g := askSecret(t, j, "ap-start "+ssid+" ", strings.TrimSpace(password+" "+ip), `ap (started (\S+)|failed)`, 10*time.Second)
	if g[1] == "" {
		t.Fatal("the board's access point did not start")
	}
	t.Cleanup(func() { tryAsk(t, j, "ap-stop", "ap stopped", 5*time.Second) })
	return ssid, password, g[1]
}

func TestTheJigJoinsTheBoardsWiFiAndUsesItsPages(t *testing.T) {
	j := hold(t)
	testfw(t, j, "ap-start")
	route, resolv := command(t, "ip", "route", "show", "default"), readFile(t, "/etc/resolv.conf")
	ssid, password, board := boardAP(t, j, "")

	var scan struct{ Networks []struct{ SSID string } }
	jigtest.Eventually(t, "the board's network in a scan", func() bool {
		j.Observe("wifi.scan", "", &scan)
		for _, n := range scan.Networks {
			if n.SSID == ssid {
				return true
			}
		}
		return false
	})

	if r := j.Op("wifi.join", fmt.Sprintf(`{"ssid":%q,"password":"wrong-password"}`, ssid)); r.Error.Code != "wifi_wrong_password" {
		t.Errorf("a wrong password: %s", r.Body)
	}
	if r := j.Op("wifi.join", `{"ssid":"jig-test-missing","password":"whatever-pass"}`); r.Error.Code != "wifi_network_not_found" {
		t.Errorf("a missing network: %s", r.Body)
	}
	var joined struct{ Address, Network string }
	j.Observe("wifi.join", fmt.Sprintf(`{"ssid":%q,"password":%q}`, ssid, password), &joined)
	t.Logf("joined %s as %s in %s", ssid, joined.Address, joined.Network)
	if command(t, "ip", "route", "show", "default") != route || readFile(t, "/etc/resolv.conf") != resolv {
		t.Error("the Pi's default route or DNS changed")
	}

	var a httpAnswer
	j.Observe("wifi.http", fmt.Sprintf(`{"url":"http://%s/"}`, board), &a)
	if a.Status != 200 || !strings.Contains(a.Body, `<span id="setting">blue</span>`) {
		t.Fatalf("the page: %+v", a)
	}
	j.Observe("wifi.http", fmt.Sprintf(`{"url":"http://%s/setting","method":"POST","headers":{"Content-Type":"application/x-www-form-urlencoded"},"body":"value=green"}`, board), &a)
	if a.Status != 200 || !strings.Contains(a.Body, `<span id="setting">green</span>`) {
		t.Fatalf("after the POST and its redirect: %+v", a)
	}
	var w waited
	j.Observe("serial.wait", `{"pattern":"web setting green"}`, &w)
	if !w.Matched {
		t.Error("the board did not report the new setting")
	}

	for _, url := range []string{"http://192.168.2.1/", "http://" + joined.Address + ":8080/", "http://" + eth0(t) + ":8080/"} {
		if r := j.Op("wifi.http", fmt.Sprintf(`{"url":%q}`, url)); r.Error.Code != "destination_not_allowed" {
			t.Errorf("%s: %s", url, r.Body)
		}
	}
	// The board's network cannot reach the jig's API, the proxy port or SSH.
	for _, port := range []int{8080, 8081, 22} {
		if reachable(t, j, joined.Address, port) {
			t.Errorf("the board reaches the Pi's port %d", port)
		}
	}
	if r := j.Op("wifi.http", `{"url":"http://`+board+`:82/","timeout_ms":3000}`); !r.OK || strings.Contains(r.Body, `"answered":true`) {
		t.Errorf("a port where nothing listens: %s", r.Body)
	}
	j.Observe("wifi.off", "", nil)
	if r := j.Op("wifi.http", fmt.Sprintf(`{"url":"http://%s/"}`, board)); r.Error.Code != "wifi_mode" {
		t.Errorf("with the WiFi off: %s", r.Body)
	}
}

func TestABoardNetworkThatOverlapsEthernetIsRefused(t *testing.T) {
	j := hold(t)
	testfw(t, j, "ap-start")
	ssid, password, _ := boardAP(t, j, "192.168.2.200")
	r := j.Op("wifi.join", fmt.Sprintf(`{"ssid":%q,"password":%q}`, ssid, password))
	if r.Error.Code != "wifi_network_overlap" {
		t.Fatalf("got %s", r.Body)
	}
	if out := command(t, "ip", "-4", "addr", "show", "dev", "wlan0"); out != "" {
		t.Errorf("wlan0 kept an address: %s", out)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

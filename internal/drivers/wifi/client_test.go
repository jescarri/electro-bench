package wifi_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jescarri/electro-bench/internal/drivers/wifi"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// The test WiFi in these tests is 127.0.0.0/24: the Pi is 127.0.0.1, and a board's web server listens on 127.0.0.2.
var loopbackWiFi = func(o *wifi.Options) { o.Network = netip.MustParsePrefix("127.0.0.0/24") }

// board serves HTTP on an address, and counts the requests.
type board struct {
	URL  string
	hits atomic.Int32
}

func serve(t *testing.T, ip string, h http.HandlerFunc) *board {
	t.Helper()
	l, err := net.Listen("tcp", ip+":0")
	if err != nil {
		t.Fatal(err)
	}
	b := &board{URL: "http://" + l.Addr().String()}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b.hits.Add(1); h(w, r) })} //nolint:gosec // a test
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return b
}

type answer struct {
	Answered   bool
	Reason     string
	Status     int
	Headers    map[string][]string
	Body       string
	BodyBase64 string `json:"body_base64"`
	URL        string
}

func TestARequestOutsideTheTestWiFiIsRefused(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, loopbackWiFi)
	j.Observe("wifi.ap-start", apInput, nil)
	pi := serve(t, "127.0.0.1", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "the Pi") })
	outside := serve(t, "127.0.1.5", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "outside") })
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(pi.URL, "http://"))
	redirect := serve(t, "127.0.0.2", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)
	})

	for _, url := range []string{
		outside.URL,
		pi.URL,                          // the Pi itself
		"http://localhost:" + port,      // a name for the Pi
		"http://127.0.0.0:" + port,      // the network's own address
		"http://127.0.0.255:" + port,    // and its broadcast address
		"http://[::1]:" + port,          // IPv6
		redirect.URL + "/?to=" + pi.URL, // a redirect to the Pi
		redirect.URL + "/?to=" + outside.URL,
	} {
		r := j.Op("wifi.http", fmt.Sprintf(`{"url":%q}`, url))
		if r.OK || r.Status != 409 || r.Error.Code != "destination_not_allowed" {
			t.Fatalf("%s: got %d %s", url, r.Status, r.Body)
		}
	}
	if pi.hits.Load() != 0 || outside.hits.Load() != 0 {
		t.Fatalf("requests arrived: the Pi %d, outside %d", pi.hits.Load(), outside.hits.Load())
	}
	if redirect.hits.Load() != 2 {
		t.Fatalf("the board had %d requests", redirect.hits.Load())
	}
}

func TestRequestsReachTheBoardWithAnyMethodHeadersAndBody(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, loopbackWiFi)
	j.Observe("wifi.ap-start", apInput, nil)
	b := serve(t, "127.0.0.2", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Seen", fmt.Sprintf("%s %s %q", r.Method, r.Header.Get("X-Test"), body))
		if r.URL.Path == "/bin" {
			_, _ = w.Write([]byte{0, 1, 2, 0xff})
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "done")
	})

	var a answer
	j.Observe("wifi.http", fmt.Sprintf(`{"url":%q,"method":"PUT","headers":{"X-Test":"yes"},"body":"value=7"}`, b.URL+"/setting"), &a)
	if !a.Answered || a.Status != 202 || a.Body != "done" || a.Headers["X-Seen"][0] != `PUT yes "value=7"` {
		t.Fatalf("%+v", a)
	}
	j.Observe("wifi.http", fmt.Sprintf(`{"url":%q,"method":"POST","body_base64":"AAEC"}`, b.URL+"/bin"), &a)
	if a.BodyBase64 != base64.StdEncoding.EncodeToString([]byte{0, 1, 2, 0xff}) || a.Headers["X-Seen"][0] != `POST  "\x00\x01\x02"` {
		t.Fatalf("%+v", a)
	}
}

func TestABoardThatDoesNotAnswerIsAnObservation(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, loopbackWiFi)
	if r := j.Op("wifi.http", `{"url":"http://127.0.0.2:1/"}`); r.Status != 409 || r.Error.Code != "wifi_mode" || r.Error.Details["mode"] != "off" {
		t.Fatalf("with the WiFi off: %d %s", r.Status, r.Body)
	}
	j.Observe("wifi.ap-start", apInput, nil)
	l, err := net.Listen("tcp", "127.0.0.3:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close() // nothing listens there now
	var a answer
	j.Observe("wifi.http", fmt.Sprintf(`{"url":"http://%s/"}`, addr), &a)
	if a.Answered || !strings.Contains(a.Reason, "connection refused") {
		t.Fatalf("%+v", a)
	}
	silent, err := net.Listen("tcp", "127.0.0.4:0") // takes the connection, never answers
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	j.Observe("wifi.http", fmt.Sprintf(`{"url":"http://%s/","timeout_ms":200}`, silent.Addr()), &a)
	if a.Answered || !strings.Contains(a.Reason, "timeout") {
		t.Fatalf("%+v", a)
	}
}

const scanOutput = `BSS dc:f5:1b:12:27:0a(on wlan0)
	signal: -69.00 dBm
	SSID: TELUS0026
	DS Parameter set: channel 6
	RSN:	 * Version: 1
BSS 94:b9:7e:fa:5a:a9(on wlan0)
	capability: ESS ShortSlotTime (0x0401)
	signal: -31.00 dBm
	SSID: testfw\x20open
	DS Parameter set: channel 1
`

func TestAScanListsNetworksAndNothingFoundOnlyWhenItRan(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	f.once("iw", scanOutput)
	var out struct {
		Networks []struct {
			SSID, BSSID string
			Channel     int
			Signal      float64 `json:"signal_dbm"`
			Secured     bool
		}
	}
	j.Observe("wifi.scan", "", &out)
	if len(out.Networks) != 2 || out.Networks[0].SSID != "testfw open" || out.Networks[0].Secured || out.Networks[0].Channel != 1 ||
		out.Networks[1].SSID != "TELUS0026" || !out.Networks[1].Secured || out.Networks[1].Signal != -69 {
		t.Fatalf("%+v", out)
	}
	if got := f.starts("iw")[0].Args; strings.Join(got, " ") != "dev wlan0 scan" {
		t.Fatalf("iw %v", got)
	}

	f.once("iw", "")
	if r := j.Op("wifi.scan", ""); !r.OK || string(r.Observed) != `{"networks":[]}` {
		t.Fatalf("an empty scan: %s", r.Body)
	}
	f.fail("iw", "command failed: Network is down (-100)\n")
	if r := j.Op("wifi.scan", ""); r.Status != 503 || r.Error.Code != "wifi_scan_failed" || !strings.Contains(r.Error.Reason, "Network is down") {
		t.Fatalf("a scan that did not run: %d %s", r.Status, r.Body)
	}
	j.Observe("wifi.ap-start", apInput, nil)
	if r := j.Op("wifi.scan", ""); r.Status != 409 || r.Error.Details["mode"] != "access_point" {
		t.Fatalf("a scan in access point mode: %s", r.Body)
	}
}

const connected = "<3>CTRL-EVENT-CONNECTED - Connection to 94:b9:7e:fa:5a:a9 completed [id=0 id_str=]"

func TestTheJigJoinsTheBoardsNetworkAndTakesOnlyAnAddress(t *testing.T) {
	f := newFakes(t)
	j, log := startJig(t, f, nil)
	f.script(connected)
	var s struct{ SSID, Address, Network string }
	j.Observe("wifi.join", `{"ssid":"testfw","password":"board-pass"}`, &s)
	if s.SSID != "testfw" || s.Address != "192.168.4.2" || s.Network != "192.168.4.0/24" {
		t.Fatalf("%+v", s)
	}
	if st := wifiStatus(j); st.Mode != "client" {
		t.Fatalf("mode %s", st.Mode)
	}
	f.sys.mu.Lock()
	cmds := strings.Join(f.sys.commands, "\n")
	f.sys.mu.Unlock()
	if !strings.Contains(cmds, "ip addr add 192.168.4.2/24 dev wlan0") || strings.Contains(cmds, "route") {
		t.Fatalf("commands:\n%s", cmds)
	}
	conf := f.starts("wpa_supplicant")[0].File
	if strings.Contains(conf, "board-pass") || !strings.Contains(conf, "ssid=746573746677") || !strings.Contains(conf, "psk=") {
		t.Fatalf("wpa_supplicant.conf:\n%s", conf)
	}
	table, _, _, _ := f.sys.state()
	if !strings.Contains(table, "udp sport 67 udp dport 68 accept") || strings.Contains(table, "dport 53") || strings.Contains(table, "1883") {
		t.Fatalf("the client firewall lets more in:\n%s", table)
	}
	waitEvent(j, "joined_network")
	b, _ := json.Marshal(timeline(j))
	if strings.Contains(string(b)+log.String(), "board-pass") {
		t.Fatal("the password is in the timeline or the log")
	}

	if r := j.Op("wifi.ap-start", apInput); r.Status != 409 || r.Error.Details["mode"] != "client" {
		t.Fatalf("an access point in client mode: %s", r.Body)
	}
	j.Observe("wifi.off", "", nil)
	if table, addrs, _, _ := f.sys.state(); table != "" || len(addrs) != 0 {
		t.Fatalf("after wifi.off: %q %v", table, addrs)
	}
}

func TestStartingClientModeWhileTheAccessPointRunsIsRefused(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", apInput, nil)
	r := j.Op("wifi.join", `{"ssid":"testfw"}`)
	if r.Status != 409 || r.Error.Code != "wifi_mode" || r.Error.Details["mode"] != "access_point" || !strings.Contains(r.Error.Reason, "access_point") {
		t.Fatalf("got %d %s", r.Status, r.Body)
	}
	if f.starts("wpa_supplicant") != nil {
		t.Fatal("wpa_supplicant was started")
	}
}

func TestJoinFailuresAreToldApart(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	for _, c := range []struct {
		name   string
		events []string
		dhcp   error
		uplink string
		code   string
		lease  string
	}{
		{"wrong password", []string{`<3>CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid="testfw" auth_failures=1 duration=10 reason=WRONG_KEY`}, nil, "", "wifi_wrong_password", ""},
		{"no network", []string{"<3>CTRL-EVENT-NETWORK-NOT-FOUND", "<3>CTRL-EVENT-NETWORK-NOT-FOUND", "<3>CTRL-EVENT-NETWORK-NOT-FOUND"}, nil, "", "wifi_network_not_found", ""},
		{"no DHCP", []string{connected}, errors.New("timed out while listening for replies"), "", "wifi_no_dhcp", ""},
		{"overlap", []string{connected}, nil, "192.168.4.10/24", "wifi_network_overlap", ""},
		{"no answer at all", nil, nil, "", "wifi_join_timeout", ""},
		// A wide network would put a route on the WiFi that takes the Pi's own traffic: 0.0.0.0/1 beats the default route.
		{"a network wider than a /16", []string{connected}, nil, "", "wifi_network_refused", "10.1.2.3/1"},
		{"a /15 in a private range", []string{connected}, nil, "", "wifi_network_refused", "10.2.0.5/15"},
		{"a public network", []string{connected}, nil, "", "wifi_network_refused", "8.8.4.2/24"},
	} {
		lease := netip.MustParsePrefix("192.168.4.2/24")
		if c.lease != "" {
			lease = netip.MustParsePrefix(c.lease)
		}
		f.script(c.events...)
		f.dhcp = func(context.Context, string) (netip.Prefix, error) {
			return lease, c.dhcp
		}
		f.sys.uplink = []netip.Prefix{netip.MustParsePrefix("192.168.2.97/24")}
		if c.uplink != "" {
			f.sys.uplink = append(f.sys.uplink, netip.MustParsePrefix(c.uplink))
		}
		r := j.Op("wifi.join", `{"ssid":"testfw","password":"board-pass","timeout_ms":1000}`)
		if r.OK || r.Error.Code != c.code || r.Status != 503 {
			t.Fatalf("%s: got %d %s", c.name, r.Status, r.Body)
		}
		if s := wifiStatus(j); s.Mode != "off" {
			t.Fatalf("%s: mode %s", c.name, s.Mode)
		}
		if table, addrs, _, _ := f.sys.state(); table != "" || len(addrs) != 0 {
			t.Fatalf("%s: the network was not put back: %q %v", c.name, table, addrs)
		}
	}
}

func TestRequestsWorkInClientModeOnlyToTheBoardsNetwork(t *testing.T) {
	f := newFakes(t)
	f.dhcp = func(context.Context, string) (netip.Prefix, error) { return netip.MustParsePrefix("127.0.0.5/24"), nil }
	j, _ := startJig(t, f, nil)
	f.script(connected)
	j.Observe("wifi.join", `{"ssid":"testfw"}`, nil)
	b := serve(t, "127.0.0.2", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "board page") })
	var a answer
	j.Observe("wifi.http", fmt.Sprintf(`{"url":%q}`, b.URL), &a)
	if a.Body != "board page" {
		t.Fatalf("%+v", a)
	}
	own := serve(t, "127.0.0.5", func(http.ResponseWriter, *http.Request) {})
	if r := j.Op("wifi.http", fmt.Sprintf(`{"url":%q}`, own.URL)); r.Status != 409 || r.Error.Code != "destination_not_allowed" {
		t.Fatalf("the Pi's own address: %s", r.Body)
	}
	if r := j.Op("wifi.http", `{"url":"http://192.168.2.1/"}`); r.Status != 409 || r.Error.Code != "destination_not_allowed" {
		t.Fatalf("the Ethernet side: %s", r.Body)
	}
}

func TestWpaSupplicantDyingTurnsTheWiFiOff(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	f.script(connected)
	j.Observe("wifi.join", `{"ssid":"testfw"}`, nil)
	f.say("wpa_supplicant", "die")
	var s status
	jigtest.Eventually(t, "the WiFi is off", func() bool { s = wifiStatus(j); return s.Mode == "off" && s.LastError != nil })
	if !strings.Contains(s.LastError.Reason, "wpa_supplicant ended") {
		t.Fatalf("%+v", s.LastError)
	}
	if _, err := os.Stat(filepath.Join(f.run, "wpa-jig")); !os.IsNotExist(err) {
		t.Fatal("the jig's control socket is left behind")
	}
}

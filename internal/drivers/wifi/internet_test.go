package wifi_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/drivers/wifi"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// What an error says about the board's way to the internet.
const (
	still   = "The board can still reach the internet."
	cannot  = "The board cannot reach the internet."
	unclear = "The jig cannot tell whether the board can still reach the internet"
)

func quick(o *wifi.Options) { o.StepLimit = 100 * time.Millisecond }

type path struct{ firewall, wlan0, eth0, dns bool }

// open says which parts of the way to the internet are open on the fake Pi.
func (f *fakes) open() path {
	table, _, sysctl, _ := f.sys.state()
	b, _ := os.ReadFile(filepath.Join(f.run, "resolv.conf"))
	return path{strings.Contains(table, "masquerade"), sysctl["net/ipv4/conf/wlan0/forwarding"] == "1",
		sysctl["net/ipv4/conf/eth0/forwarding"] == "1", len(b) > 0}
}

var allOpen = path{true, true, true, true}

// breakDNS makes every write of resolv.conf fail. What was in it stays known to dnsmasq.
func (f *fakes) breakDNS() {
	f.t.Helper()
	p := filepath.Join(f.run, "resolv.conf")
	if err := os.Remove(p); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o700); err != nil {
		f.t.Fatal(err)
	}
}

type internetStatus struct {
	Internet bool
	Unknown  bool `json:"internet_unknown"`
}

func internetOf(j *jigtest.Jig) internetStatus {
	j.T.Helper()
	var s struct {
		AP *internetStatus `json:"access_point"`
	}
	j.Observe("wifi.status", "", &s)
	if s.AP == nil {
		j.T.Fatal("no access point")
	}
	return *s.AP
}

// steps are the ways in which a step of switching can fail.
var steps = map[string]func(*fakes){
	"firewall": func(f *fakes) { f.sys.plan("nft -f", "fail") },
	"wlan0":    func(f *fakes) { f.sys.plan("net/ipv4/conf/wlan0/forwarding", "fail") },
	"eth0":     func(f *fakes) { f.sys.plan("net/ipv4/conf/eth0/forwarding", "fail") },
	"DNS":      func(f *fakes) { f.breakDNS() },
}

func failsWith(t *testing.T, r jigtest.Reply, reach string) {
	t.Helper()
	if r.OK || r.Error.Code != "wifi_failed" || !strings.Contains(r.Error.Reason, reach) {
		t.Errorf("got %s\nwant %q", r.Body, reach)
	}
}

func TestSwitchingInternetOnThatFailsLeavesNothingOpen(t *testing.T) {
	for name, fail := range steps {
		t.Run(name, func(t *testing.T) {
			f := newFakes(t)
			j, _ := startJig(t, f, quick)
			j.Observe("wifi.ap-start", apInput, nil)
			fail(f)
			failsWith(t, j.Op("wifi.internet", `{"on":true}`), cannot)
			if got := f.open(); got != (path{}) {
				t.Errorf("open: %+v", got)
			}
			if s := internetOf(j); s != (internetStatus{}) {
				t.Errorf("status %+v", s)
			}
		})
	}
}

func TestSwitchingOnAgainThatFailsKeepsWhatWorked(t *testing.T) {
	for name, fail := range steps {
		t.Run(name, func(t *testing.T) {
			f := newFakes(t)
			j, _ := startJig(t, f, quick)
			j.Observe("wifi.ap-start", `{"ssid":"bench","internet":true}`, nil)
			fail(f)
			failsWith(t, j.Op("wifi.internet", `{"on":true}`), still)
			want := allOpen
			want.dns = name != "DNS" // a folder is in its place
			if got := f.open(); got != want {
				t.Errorf("open: %+v", got)
			}
			if s := internetOf(j); s != (internetStatus{Internet: true}) {
				t.Errorf("status %+v", s)
			}
		})
	}
}

func TestSwitchingOffThatFailsStillClosesTheRest(t *testing.T) {
	for name, c := range map[string]struct {
		open  path
		reach string
		after internetStatus
	}{
		"firewall": {path{firewall: true}, unclear, internetStatus{true, true}},
		"wlan0":    {path{wlan0: true}, cannot, internetStatus{true, false}},
		"eth0":     {path{eth0: true}, cannot, internetStatus{true, false}},
		"DNS":      {path{}, still, internetStatus{true, false}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakes(t)
			j, _ := startJig(t, f, quick)
			j.Observe("wifi.ap-start", `{"ssid":"bench","internet":true}`, nil)
			steps[name](f)
			failsWith(t, j.Op("wifi.internet", `{"on":false}`), c.reach)
			if got := f.open(); got != c.open {
				t.Errorf("open: %+v", got)
			}
			if s := internetOf(j); s != c.after {
				t.Errorf("status %+v", s)
			}
			if name == "DNS" {
				return
			}
			j.Observe("wifi.internet", `{"on":false}`, nil) // it can be tried again
			if s := internetOf(j); s != (internetStatus{}) || f.open() != (path{}) {
				t.Errorf("after another try: status %+v, open %+v", s, f.open())
			}
		})
	}
}

func TestAFailedUndoIsReported(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, quick)
	j.Observe("wifi.ap-start", apInput, nil)
	f.sys.plan("net/ipv4/conf/eth0/forwarding", "fail")
	f.sys.plan("nft -f", "ok", "fail")
	failsWith(t, j.Op("wifi.internet", `{"on":true}`), unclear)
	if s := internetOf(j); s != (internetStatus{true, true}) {
		t.Errorf("status %+v", s)
	}
	for _, e := range timeline(j) {
		if e.Type == "internet" && e.Data["on"] == true && e.Data["unknown"] == true {
			return
		}
	}
	t.Error("the timeline does not have the change")
}

func TestAFirewallCommandThatIsKilledLeavesTheJigUnsure(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, quick)
	j.Observe("wifi.ap-start", apInput, nil)
	f.sys.plan("nft -f", "killed", "killed")
	failsWith(t, j.Op("wifi.internet", `{"on":true}`), unclear)
	if s := internetOf(j); s != (internetStatus{true, true}) {
		t.Errorf("status %+v", s)
	}
	f.sys.plan("nft -f", "killed") // the undo works
	failsWith(t, j.Op("wifi.internet", `{"on":true}`), cannot)
	if s := internetOf(j); s != (internetStatus{}) {
		t.Errorf("status %+v", s)
	}
}

// leaving starts an operation as a client that goes away when leave is called.
func leaving(j *jigtest.Jig, name, input string) (leave func()) {
	j.T.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.URL+"/v1/ops/"+name, strings.NewReader(input))
	if err != nil {
		j.T.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+j.Token)
	req.Header.Set("Jig-Run", j.Run)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	j.T.Cleanup(func() { cancel(); <-done })
	return func() {
		cancel()
		<-done
		time.Sleep(100 * time.Millisecond) // the server notices that the connection is closed
	}
}

func TestAClientThatLeavesDoesNotInterruptTheSwitch(t *testing.T) {
	for _, on := range []bool{true, false} {
		f := newFakes(t)
		j, _ := startJig(t, f, nil)
		input, want := `{"on":true}`, allOpen
		if !on {
			input, want = `{"on":false}`, path{}
		}
		j.Observe("wifi.ap-start", apInput, nil)
		j.Observe("wifi.internet", map[bool]string{true: `{"on":false}`, false: `{"on":true}`}[on], nil)
		p := f.sys.plan("nft -f", "wait")
		leave := leaving(j, "wifi.internet", input)
		<-p.used
		leave()
		close(p.freed)
		jigtest.Eventually(t, "the switch is complete", func() bool { return f.open() == want && internetOf(j) == internetStatus{Internet: on} })
	}
}

func TestAClientThatLeavesDoesNotInterruptWiFiOff(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", apInput, nil)
	p := f.sys.plan("nft list", "wait")
	leave := leaving(j, "wifi.off", "")
	<-p.used
	leave()
	close(p.freed)
	jigtest.Eventually(t, "the network is back", func() bool {
		table, addrs, _, _ := f.sys.state()
		return wifiStatus(j).Mode == "off" && table == "" && len(addrs) == 0
	})
	for _, e := range timeline(j) {
		if e.Type == "result" && e.Data["operation"] == "wifi.off" && e.Data["ok"] != true {
			t.Errorf("%+v", e)
		}
	}
}

func TestAnAccessPointWhoseInternetFailsReportsThatTheNetworkIsNotBack(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, quick)
	f.sys.plan("net/ipv4/conf/wlan0/forwarding", "fail")
	f.sys.plan("nft delete", "fail")
	r := j.Op("wifi.ap-start", `{"ssid":"bench","internet":true}`)
	failsWith(t, r, "could not put the Pi's network back")
	if !strings.Contains(r.Error.Reason, "forwarding") || wifiStatus(j).Mode != "off" {
		t.Errorf("%s; mode %s", r.Body, wifiStatus(j).Mode)
	}
}

func TestAScanWhoseRunEndsStopsWaitingForTheRadio(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	f.fail("iw", "command failed: Device or resource busy (-16)\n")
	got := make(chan jigtest.Reply, 1)
	go func() { got <- j.Op("wifi.scan", "") }()
	jigtest.Eventually(t, "a scan", func() bool { return len(f.starts("iw")) == 1 })
	time.Sleep(50 * time.Millisecond) // it waits before its next try
	start := time.Now()
	j.Op("hold.release", "")
	r := <-got
	if took := time.Since(start); took > 500*time.Millisecond || r.Error.Code != "run_ended" {
		t.Errorf("after %s: %s", took, r.Body)
	}
}

func TestWhileTheFirewallOpensTheStatusDoesNotSayOff(t *testing.T) {
	f := newFakes(t)
	j, _ := startJig(t, f, nil)
	j.Observe("wifi.ap-start", apInput, nil)
	p := f.sys.plan("nft -f", "wait")
	done := make(chan jigtest.Reply, 1)
	go func() { done <- j.Op("wifi.internet", `{"on":true}`) }()
	<-p.used
	if s := internetOf(j); s != (internetStatus{true, true}) {
		t.Errorf("status %+v", s)
	}
	close(p.freed)
	if r := <-done; !r.OK {
		t.Errorf("%s", r.Body)
	}
	if s := internetOf(j); s != (internetStatus{Internet: true}) {
		t.Errorf("status %+v", s)
	}
}

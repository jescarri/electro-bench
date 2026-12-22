package wifi

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4/nclient4"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/proc"
)

// station is the running client mode: the Pi on the board's own network.
type station struct {
	ssid     string
	address  netip.Prefix // the Pi's address on the board's network, and that network
	wpa      *proc.Child
	ctrl     *wpaCtrl
	stopping atomic.Bool

	mu        sync.Mutex
	connected bool
}

func (s *station) stop() {
	s.stopping.Store(true)
	s.ctrl.close()
	s.wpa.Stop()
}

type clientStatus struct {
	SSID      string `json:"ssid"`
	Address   string `json:"address" jsonschema:"the Pi's address on the board's network"`
	Network   string `json:"network" jsonschema:"the board's network: the jig sends requests only here"`
	Connected bool   `json:"connected"`
}

func (s *station) status() clientStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clientStatus{SSID: s.ssid, Address: s.address.Addr().String(), Network: s.address.Masked().String(), Connected: s.connected}
}

type joinIn struct {
	SSID      string `json:"ssid" jsonschema:"the board's network, 1 to 32 bytes"`
	Password  string `json:"password,omitempty" jig:"secret" jsonschema:"8 to 63 printable ASCII characters; none for an open network"`
	TimeoutMS int    `json:"timeout_ms,omitempty" jsonschema:"give up joining after this time, up to 120000; default 30000"`
}

func (in *joinIn) check() error {
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 30000
	}
	if in.TimeoutMS < 1000 || in.TimeoutMS > 120000 {
		return core.BadInput("timeout_ms must be 1000 to 120000.")
	}
	ap := apIn{SSID: in.SSID, Password: in.Password, Channel: 1}
	return ap.check()
}

func (d *Driver) join(ctx context.Context, _ *core.Call, in joinIn) (clientStatus, error) {
	if err := in.check(); err != nil {
		return clientStatus{}, err
	}
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	mode := d.mode
	d.mu.Unlock()
	if mode != modeOff {
		return clientStatus{}, refuse(mode, modeOff)
	}
	if err := d.claimRadio(modeClient); err != nil {
		return clientStatus{}, err
	}
	st, err := d.startClient(ctx, in)
	if err != nil {
		if st != nil {
			st.stop()
		}
		_ = d.restoreNetwork(context.WithoutCancel(ctx))
		d.freeRadio()
		return clientStatus{}, err
	}
	d.mu.Lock()
	d.mode, d.station, d.lastError = modeClient, st, nil
	d.mu.Unlock()
	s := st.status()
	d.event("joined_network", map[string]any{"ssid": s.SSID, "address": s.Address, "network": s.Network})
	return s, nil
}

// startClient joins the board's network and takes an address there, and nothing else: no route, no DNS server.
func (d *Driver) startClient(ctx context.Context, in joinIn) (*station, error) {
	failed := func(err error) error {
		return core.Fail("wifi_failed", "The jig could not join %q: %s", in.SSID, scrub(err.Error(), in.Password))
	}
	if err := d.prepare(); err != nil {
		return nil, err
	}
	if err := d.loadFirewall(ctx, rules{Mode: modeClient, Interface: d.opts.Interface, Uplink: d.opts.Uplink}); err != nil {
		return nil, failed(err)
	}
	if err := d.prepareInterface(ctx, netip.Prefix{}); err != nil {
		return nil, failed(err)
	}
	conf, err := d.wpaConf(in)
	if err != nil {
		return nil, failed(err)
	}
	_ = os.RemoveAll(filepath.Join(d.opts.Dir, "wpa")) // a socket left by a wpa_supplicant that was killed
	path := filepath.Join(d.opts.Dir, "wpa_supplicant.conf")
	if err := os.WriteFile(path, []byte(conf), 0o600); err != nil {
		return nil, failed(err)
	}
	st := &station{ssid: in.SSID}
	st.wpa = proc.Start(d.ctx, "wpa_supplicant", d.opts.WpaSupplicant, []string{"-i", d.opts.Interface, "-D", "nl80211", "-c", path},
		nil, func(l string) bool { return strings.Contains(l, "Successfully initialized") })
	if err := st.wpa.Wait(ctx, 10*time.Second); err != nil {
		return st, failed(err)
	}
	if st.ctrl, err = dialWPA(ctx, filepath.Join(d.opts.Dir, "wpa", d.opts.Interface), filepath.Join(d.opts.Dir, "wpa-jig"), 5*time.Second); err != nil {
		return st, failed(err)
	}

	// The network is disabled in the file, so that no event comes before the jig listens.
	result := make(chan error, 1)
	notFound := 0
	tell := func(err error) {
		select {
		case result <- err:
		default:
		}
	}
	handle := func(ev string) {
		switch {
		case strings.HasPrefix(ev, "CTRL-EVENT-CONNECTED"):
			st.mu.Lock()
			was := st.connected
			st.connected = true
			st.mu.Unlock()
			tell(nil)
			if !was && !st.stopping.Load() {
				d.event("connected", map[string]any{"ssid": st.ssid})
			}
		case strings.HasPrefix(ev, "CTRL-EVENT-DISCONNECTED"):
			st.mu.Lock()
			was := st.connected
			st.connected = false
			st.mu.Unlock()
			if was && !st.stopping.Load() {
				d.event("disconnected", map[string]any{"ssid": st.ssid})
			}
		case strings.HasPrefix(ev, "CTRL-EVENT-SSID-TEMP-DISABLED") && strings.Contains(ev, "reason=WRONG_KEY"):
			tell(core.Fail("wifi_wrong_password", "%q refused the password.", in.SSID))
		case strings.HasPrefix(ev, "CTRL-EVENT-NETWORK-NOT-FOUND"):
			if notFound++; notFound >= 3 {
				tell(core.Fail("wifi_network_not_found", "The Pi does not see the network %q after 3 scans.", in.SSID))
			}
		}
	}
	reply, early, err := st.ctrl.request("ENABLE_NETWORK 0")
	if err != nil || reply != "OK" {
		return st, failed(fmt.Errorf("wpa_supplicant did not take ENABLE_NETWORK: %q %w", reply, err))
	}
	for _, ev := range early {
		handle(ev)
	}
	go st.ctrl.events(handle)
	timer := time.NewTimer(time.Duration(in.TimeoutMS) * time.Millisecond)
	defer timer.Stop()
	select {
	case err := <-result:
		if err != nil {
			return st, err
		}
	case <-st.wpa.Done():
		return st, failed(fmt.Errorf("wpa_supplicant ended: %s", st.wpa.Why()))
	case <-timer.C:
		return st, core.Fail("wifi_join_timeout", "The jig had not joined %q after %d ms.", in.SSID, in.TimeoutMS)
	case <-ctx.Done():
		return st, ctx.Err()
	}

	address, err := d.opts.DHCP(ctx, d.opts.Interface)
	if err != nil {
		return st, core.Fail("wifi_no_dhcp", "The jig joined %q but got no address by DHCP: %v", in.SSID, err)
	}
	if err := d.checkOverlap(address); err != nil {
		return st, err
	}
	if out, err := d.opts.System.Command(ctx, "ip", "addr", "add", address.String(), "dev", d.opts.Interface); err != nil {
		return st, failed(fmt.Errorf("ip addr add: %w %s", err, out))
	}
	st.address = address
	go d.watchStation(st)
	return st, nil
}

// smallestBoardNetwork is the widest network a board may hand out: the jig puts a route to it on the WiFi, so a wider one
// would take over the Pi's own traffic to addresses beyond the board.
const smallestBoardNetwork = 16

// checkOverlap refuses a board network that shares addresses with the Ethernet side, where requests could not be told
// apart, and one outside BoardNetworks or wider than a /16, whose route would send the Pi's own traffic to the board.
func (d *Driver) checkOverlap(address netip.Prefix) error {
	inside := false
	for _, n := range d.opts.BoardNetworks {
		inside = inside || (n.Bits() <= address.Bits() && n.Contains(address.Addr()))
	}
	if !inside || address.Bits() < smallestBoardNetwork || !address.Addr().Is4() {
		return core.Fail("wifi_network_refused", "The board handed out %s; the jig takes a board network only inside %v and no wider than /%d, "+
			"because it routes the whole network to the WiFi.", address, d.opts.BoardNetworks, smallestBoardNetwork).
			With("network", address.Masked().String())
	}
	uplink, err := d.opts.System.Addresses(d.opts.Uplink)
	if err != nil {
		return core.Fail("wifi_failed", "The jig cannot read the addresses of %s: %v", d.opts.Uplink, err)
	}
	for _, p := range uplink {
		if p.Overlaps(address) {
			return core.Fail("wifi_network_overlap", "The board's network %s overlaps the Ethernet network %s; the jig cannot tell them apart.",
				address.Masked(), p.Masked()).With("network", address.Masked().String())
		}
	}
	return nil
}

// wpaConf holds the key derived from the password, not the password.
func (d *Driver) wpaConf(in joinIn) (string, error) {
	key := "key_mgmt=NONE"
	if in.Password != "" {
		psk, err := pbkdf2.Key(sha1.New, in.Password, []byte(in.SSID), 4096, 32)
		if err != nil {
			return "", err
		}
		key = "psk=" + hex.EncodeToString(psk)
	}
	return strings.Join([]string{
		"ctrl_interface=" + filepath.Join(d.opts.Dir, "wpa"),
		"country=" + d.opts.Country,
		"network={",
		"\tssid=" + hex.EncodeToString([]byte(in.SSID)),
		"\t" + key,
		"\tscan_ssid=1",
		"\tdisabled=1",
		"}",
	}, "\n") + "\n", nil
}

// watchStation turns the WiFi off when wpa_supplicant ends by itself.
func (d *Driver) watchStation(st *station) {
	<-st.wpa.Done()
	if st.stopping.Load() {
		return
	}
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	current := d.station == st
	d.mu.Unlock()
	if !current || st.stopping.Load() {
		return
	}
	e := core.Fail("wifi_failed", "wpa_supplicant ended by itself, so the WiFi is off: %s", st.wpa.Why())
	d.event("failed", map[string]any{"program": "wpa_supplicant", "reason": e.Reason})
	_ = d.off(d.ctx, "failed")
	d.mu.Lock()
	d.lastError = e
	d.mu.Unlock()
}

// dhcpAddress asks for an address on an interface and takes only the address and its network from the answer.
func dhcpAddress(ctx context.Context, iface string) (netip.Prefix, error) {
	c, err := nclient4.New(iface, nclient4.WithTimeout(4*time.Second), nclient4.WithRetry(3))
	if err != nil {
		return netip.Prefix{}, err
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	lease, err := c.Request(ctx)
	if err != nil {
		return netip.Prefix{}, err
	}
	ip, ok := netip.AddrFromSlice(lease.ACK.YourIPAddr.To4())
	mask := lease.ACK.SubnetMask()
	if !ok || mask == nil {
		return netip.Prefix{}, fmt.Errorf("the answer has no address or no network mask")
	}
	bits, _ := mask.Size()
	return netip.PrefixFrom(ip, bits), nil
}

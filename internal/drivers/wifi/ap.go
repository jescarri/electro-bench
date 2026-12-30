package wifi

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/proc"
)

// accessPoint is the running access point mode.
type accessPoint struct {
	ssid     string
	channel  int
	address  netip.Addr
	hostapd  *proc.Child
	dnsmasq  *proc.Child
	stopping atomic.Bool
	ended    chan struct{} // closed when this access point ends

	mu       sync.Mutex
	internet bool
	devices  map[string]*device // by MAC address
}

type device struct {
	MAC      string    `json:"mac"`
	IP       string    `json:"ip,omitempty" jsonschema:"the address it was given, once it asked for one"`
	Hostname string    `json:"hostname,omitempty"`
	Since    core.Time `json:"since"`
}

type apStatus struct {
	SSID     string   `json:"ssid"`
	Channel  int      `json:"channel"`
	Address  string   `json:"address" jsonschema:"the Pi's address on the access point"`
	Network  string   `json:"network"`
	Internet bool     `json:"internet"`
	Devices  []device `json:"devices"`
}

func (ap *accessPoint) status() apStatus {
	ap.mu.Lock()
	defer ap.mu.Unlock()
	s := apStatus{SSID: ap.ssid, Channel: ap.channel, Address: ap.address.String(), Internet: ap.internet, Devices: []device{}}
	for _, dev := range ap.devices {
		s.Devices = append(s.Devices, *dev)
	}
	slices.SortFunc(s.Devices, func(a, b device) int { return strings.Compare(a.MAC, b.MAC) })
	return s
}

func (ap *accessPoint) stop() {
	ap.stopping.Store(true)
	ap.dnsmasq.Stop()
	ap.hostapd.Stop()
}

type apIn struct {
	SSID     string `json:"ssid" jsonschema:"the network's name, 1 to 32 bytes"`
	Password string `json:"password,omitempty" jig:"secret" jsonschema:"8 to 63 printable ASCII characters; without one the network is open"`
	Channel  int    `json:"channel,omitempty" jsonschema:"1 to 11; default 6"`
	Internet bool   `json:"internet,omitempty" jsonschema:"give devices internet access from the start"`
}

// check refuses a setting before the radio is touched.
func (in *apIn) check() error {
	if in.Channel == 0 {
		in.Channel = 6
	}
	if l := len(in.SSID); l < 1 || l > 32 {
		return core.BadInput("ssid must be 1 to 32 bytes, not %d.", l)
	}
	if in.Password != "" {
		if l := len(in.Password); l < 8 || l > 63 {
			return core.BadInput("password must be 8 to 63 characters, not %d.", l)
		}
		for _, r := range in.Password {
			if r < 0x20 || r > 0x7e {
				return core.BadInput("password may only hold printable ASCII characters.")
			}
		}
	}
	if in.Channel < 1 || in.Channel > 11 {
		return core.BadInput("channel must be 1 to 11, the channels allowed in Canada, not %d.", in.Channel)
	}
	return nil
}

type apOut struct {
	apStatus
}

func (d *Driver) apStart(ctx context.Context, _ *core.Call, in apIn) (apOut, error) {
	if err := in.check(); err != nil {
		return apOut{}, err
	}
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	mode := d.mode
	d.mu.Unlock()
	if mode != modeOff {
		return apOut{}, refuse(mode, modeOff)
	}
	if err := d.claimRadio(modeAP); err != nil {
		return apOut{}, err
	}
	ap, err := d.startAP(ctx, in)
	if err != nil {
		_ = d.restoreNetwork(context.WithoutCancel(ctx))
		d.freeRadio()
		return apOut{}, core.Fail("wifi_failed", "The access point did not start: %s", scrub(err.Error(), in.Password))
	}
	d.mu.Lock()
	d.mode, d.ap, d.lastError = modeAP, ap, nil
	d.mu.Unlock()
	d.event("access_point_started", map[string]any{"ssid": ap.ssid, "channel": ap.channel, "address": ap.address.String(),
		"network": d.opts.Network.String()})
	if in.Internet {
		if err := d.setInternet(ctx, ap, true); err != nil {
			_ = d.off(context.WithoutCancel(ctx), "failed")
			return apOut{}, err
		}
	}
	return apOut{ap.status()}, nil
}

// addresses returns the Pi's address on the access point and the range it hands out.
func (d *Driver) addresses() (pi, first, last netip.Addr) {
	n := d.opts.Network
	base := binary.BigEndian.Uint32(n.Addr().AsSlice())
	size := uint32(1) << (32 - n.Bits())
	at := func(i uint32) netip.Addr {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], base+i)
		return netip.AddrFrom4(b)
	}
	return at(1), at(min(10, size/4)), at(size - 2)
}

var (
	staConnected    = regexp.MustCompile(`AP-STA-CONNECTED ([0-9a-f:]{17})`)
	staDisconnected = regexp.MustCompile(`AP-STA-DISCONNECTED ([0-9a-f:]{17})`)
	dhcpAck         = regexp.MustCompile(`DHCPACK\(\S+\) ([0-9.]+) ([0-9a-f:]{17})(?: (\S+))?`)
)

// startAP loads the firewall, then starts the radio and DHCP. Called with change held; on an error the caller
// puts the network back.
func (d *Driver) startAP(ctx context.Context, in apIn) (*accessPoint, error) {
	if err := d.prepare(); err != nil {
		return nil, err
	}
	pi, first, last := d.addresses()
	ap := &accessPoint{ssid: in.SSID, channel: in.Channel, address: pi, ended: make(chan struct{}), devices: map[string]*device{}}
	if err := d.loadFirewall(ctx, d.apRules(ap, false)); err != nil {
		return nil, err
	}
	if err := d.prepareInterface(ctx, netip.PrefixFrom(pi, d.opts.Network.Bits())); err != nil {
		return nil, err
	}

	conf := filepath.Join(d.opts.Dir, "hostapd.conf")
	if err := os.WriteFile(conf, []byte(d.hostapdConf(in)), 0o600); err != nil {
		return nil, err
	}
	ap.hostapd = proc.Start(d.ctx, "hostapd", d.opts.Hostapd, []string{conf}, ap.hostapdLine(d),
		func(l string) bool { return strings.Contains(l, "AP-ENABLED") })
	if err := ap.hostapd.Wait(ctx, 15*time.Second); err != nil {
		ap.stop()
		return nil, err
	}

	resolv := filepath.Join(d.opts.Dir, "resolv.conf")
	if err := os.WriteFile(resolv, nil, 0o644); err != nil {
		ap.stop()
		return nil, err
	}
	ap.dnsmasq = proc.Start(d.ctx, "dnsmasq", d.opts.Dnsmasq, []string{
		"--keep-in-foreground", "--conf-file=/dev/null", "--log-facility=-", "--pid-file=",
		"--interface=" + d.opts.Interface, "--bind-interfaces", "--except-interface=lo", "--listen-address=" + pi.String(),
		"--dhcp-range=" + first.String() + "," + last.String() + ",1h", "--dhcp-authoritative", "--leasefile-ro",
		"--dhcp-option=option:router," + pi.String(), "--dhcp-option=option:dns-server," + pi.String(),
		// No cache, no hosts file: with internet off, no outside name resolves. resolv.conf lists the Pi's own
		// DNS servers while internet is on; dnsmasq reads it again when it changes.
		"--no-hosts", "--cache-size=0", "--resolv-file=" + resolv,
	}, ap.dnsmasqLine(d), func(l string) bool { return strings.Contains(l, "started, version") })
	if err := ap.dnsmasq.Wait(ctx, 10*time.Second); err != nil {
		ap.stop()
		return nil, err
	}
	go d.watch(ap, ap.hostapd)
	go d.watch(ap, ap.dnsmasq)
	return ap, nil
}

// prepareInterface gives the WiFi interface one address, if addr is valid, and no IPv6, so that no IPv6 path gets around the firewall.
func (d *Driver) prepareInterface(ctx context.Context, addr netip.Prefix) error {
	iface := d.opts.Interface
	if _, err := d.opts.System.Sysctl("net/ipv6/conf/"+iface+"/disable_ipv6", "1"); err != nil {
		return fmt.Errorf("cannot turn IPv6 off on %s: %w", iface, err)
	}
	steps := [][]string{{"addr", "flush", "dev", iface}}
	if addr.IsValid() {
		steps = append(steps, []string{"addr", "add", addr.String(), "dev", iface})
	}
	for _, args := range append(steps, []string{"link", "set", iface, "up"}) {
		if out, err := d.opts.System.Command(ctx, "ip", args...); err != nil {
			return fmt.Errorf("ip %s: %w %s", strings.Join(args, " "), err, out)
		}
	}
	return nil
}

func (d *Driver) hostapdConf(in apIn) string {
	lines := []string{
		"interface=" + d.opts.Interface, "driver=nl80211", "ssid2=" + hex.EncodeToString([]byte(in.SSID)),
		"hw_mode=g", fmt.Sprintf("channel=%d", in.Channel), "country_code=" + d.opts.Country, "ieee80211d=1",
		"ieee80211n=1", "wmm_enabled=1", "auth_algs=1",
	}
	if in.Password != "" {
		lines = append(lines, "wpa=2", "wpa_key_mgmt=WPA-PSK", "rsn_pairwise=CCMP", "wpa_passphrase="+in.Password)
	}
	return strings.Join(lines, "\n") + "\n"
}

func (ap *accessPoint) hostapdLine(d *Driver) func(string) {
	return func(line string) {
		if m := staConnected.FindStringSubmatch(line); m != nil {
			ap.mu.Lock()
			ap.devices[m[1]] = &device{MAC: m[1], Since: d.now()}
			ap.mu.Unlock()
			d.event("joined", map[string]any{"mac": m[1]})
		} else if m := staDisconnected.FindStringSubmatch(line); m != nil {
			ap.mu.Lock()
			ip := ""
			if dev := ap.devices[m[1]]; dev != nil {
				ip = dev.IP
			}
			delete(ap.devices, m[1])
			ap.mu.Unlock()
			d.event("left", map[string]any{"mac": m[1], "ip": ip})
		}
	}
}

func (ap *accessPoint) dnsmasqLine(d *Driver) func(string) {
	return func(line string) {
		m := dhcpAck.FindStringSubmatch(line)
		if m == nil {
			return
		}
		ap.mu.Lock()
		dev := ap.devices[m[2]]
		if dev == nil {
			dev = &device{MAC: m[2], Since: d.now()}
			ap.devices[m[2]] = dev
		}
		changed := dev.IP != m[1] || dev.Hostname != m[3]
		dev.IP, dev.Hostname = m[1], m[3]
		ap.mu.Unlock()
		if changed {
			d.event("address", map[string]any{"mac": m[2], "ip": m[1], "hostname": m[3]})
		}
	}
}

func (d *Driver) now() core.Time {
	if d.core != nil {
		return d.core.Now()
	}
	return core.Time{Time: time.Now()}
}

// watch turns the WiFi off when a program of the access point ends by itself.
func (d *Driver) watch(ap *accessPoint, c *proc.Child) {
	<-c.Done()
	if ap.stopping.Load() {
		return
	}
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	current := d.ap == ap
	d.mu.Unlock()
	if !current || ap.stopping.Load() {
		return
	}
	e := core.Fail("wifi_failed", "%s ended by itself, so the WiFi is off: %s", c.Name, c.Why())
	d.event("failed", map[string]any{"program": c.Name, "reason": e.Reason})
	_ = d.off(d.ctx, "failed")
	d.mu.Lock()
	d.lastError = e
	d.mu.Unlock()
}

func (d *Driver) apRules(ap *accessPoint, internet bool) rules {
	return rules{Mode: modeAP, Interface: d.opts.Interface, Uplink: d.opts.Uplink, Address: ap.address, Network: d.opts.Network,
		BrokerPort: d.opts.BrokerPort, Internet: internet}
}

type internetIn struct {
	On bool `json:"on" jsonschema:"whether devices on the access point reach the internet"`
}

type internetOut struct {
	Internet bool `json:"internet"`
}

func (d *Driver) internet(ctx context.Context, _ *core.Call, in internetIn) (internetOut, error) {
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	mode, ap := d.mode, d.ap
	d.mu.Unlock()
	if mode != modeAP {
		return internetOut{}, refuse(mode, modeAP)
	}
	return internetOut{in.On}, d.setInternet(ctx, ap, in.On)
}

// setInternet changes the firewall, forwarding and DNS without touching the radio, so devices stay connected.
// Called with change held.
func (d *Driver) setInternet(ctx context.Context, ap *accessPoint, on bool) error {
	var servers []string
	if on {
		var err error
		if servers, err = d.opts.Resolvers(); err != nil || len(servers) == 0 {
			return core.Fail("wifi_failed", "The Pi has no DNS server to pass on (%v), so internet access stays off.", err)
		}
	}
	resolv := ""
	for _, s := range servers {
		resolv += "nameserver " + s + "\n"
	}
	fail := func(err error) error {
		return core.Fail("wifi_failed", "The jig could not switch internet access: %v", err)
	}
	if !on {
		if err := os.WriteFile(filepath.Join(d.opts.Dir, "resolv.conf"), nil, 0o644); err != nil {
			return fail(err)
		}
	}
	if err := d.loadFirewall(ctx, d.apRules(ap, on)); err != nil {
		return fail(err)
	}
	value := "0"
	if on {
		value = "1"
	}
	for _, iface := range []string{d.opts.Interface, d.opts.Uplink} {
		if _, err := d.opts.System.Sysctl("net/ipv4/conf/"+iface+"/forwarding", value); err != nil {
			return fail(err)
		}
	}
	if on {
		if err := os.WriteFile(filepath.Join(d.opts.Dir, "resolv.conf"), []byte(resolv), 0o644); err != nil {
			return fail(err)
		}
	}
	ap.mu.Lock()
	changed := ap.internet != on
	ap.internet = on
	ap.mu.Unlock()
	if changed {
		d.event("internet", map[string]any{"on": on})
	}
	return nil
}

// scrub hides a password in a program's message.
func scrub(text string, secrets ...string) string {
	for _, s := range secrets {
		if s != "" {
			text = strings.ReplaceAll(text, s, "[secret]")
		}
	}
	return text
}

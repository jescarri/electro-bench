// Package wifi is the driver for the test WiFi: the Pi as access point for the board, or as client of the board's
// own network, with a firewall that keeps that WiFi away from the jig and the home network.
package wifi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
)

// The three modes of the WiFi.
const (
	modeOff    = "off"
	modeAP     = "access_point"
	modeClient = "client"
)

// Options configure the driver. Every field has a default for the Pi.
type Options struct {
	Interface     string       // the test WiFi; default wlan0
	Uplink        string       // the Ethernet side, for internet access; default eth0
	Network       netip.Prefix // of the access point; default 192.168.50.0/24, the Pi has its first address
	BrokerPort    int          // that boards may reach on the Pi; default 1883
	Country       string       // default CA
	Dir           string       // for the programs' configuration; default /run/jig/wifi
	Hostapd       string       // program paths; default from PATH
	Dnsmasq       string
	WpaSupplicant string
	Iw            string
	System        System
	Resolvers     func() ([]string, error) // the Pi's DNS servers, for internet access; default from /etc/resolv.conf
	// DHCP asks for an address in client mode; default a DHCP client in the jig that takes only the address.
	DHCP func(ctx context.Context, iface string) (netip.Prefix, error)
	// BoardNetworks are where a board network may be in client mode; default the private ranges of RFC 1918.
	BoardNetworks []netip.Prefix
	// Bind is the interface that requests to the board are bound to; default Interface. "-" binds to none.
	Bind string
	// ProxyListen is the web proxy's address, such as eth0:8081; empty for no proxy. Tokens checks its logins.
	ProxyListen string
	Tokens      Tokens
	Log         *slog.Logger
	// Lookup finds the IPv4 addresses of a device's name; default the Pi's resolver.
	Lookup func(ctx context.Context, name string) ([]netip.Addr, error)
	// Connect opens a connection to a device with the dialer that is set up for it; default the dialer itself.
	Connect func(ctx context.Context, dialer *net.Dialer, address string) (net.Conn, error)
	// StepLimit is how long one step of a change to the Pi's network may take; default 5 s.
	StepLimit time.Duration
}

// Driver implements core.Driver.
type Driver struct {
	opts  Options
	core  *core.Core
	ctx   context.Context // ends when the service stops
	proxy *proxy
	quit  context.CancelFunc

	change sync.Mutex // held while the mode changes; taken before mu

	mu        sync.Mutex
	mode      string
	ap        *accessPoint
	station   *station
	lastError *core.Error // why the WiFi went off by itself
}

// New returns the driver.
func New(opts Options) *Driver {
	if opts.Interface == "" {
		opts.Interface = "wlan0"
	}
	if opts.Uplink == "" {
		opts.Uplink = "eth0"
	}
	if !opts.Network.IsValid() {
		opts.Network = netip.MustParsePrefix("192.168.50.0/24")
	}
	opts.Network = opts.Network.Masked()
	if opts.BrokerPort == 0 {
		opts.BrokerPort = 1883
	}
	if opts.Country == "" {
		opts.Country = "CA"
	}
	if opts.Dir == "" {
		opts.Dir = "/run/jig/wifi"
	}
	if opts.Hostapd == "" {
		opts.Hostapd = "hostapd"
	}
	if opts.Dnsmasq == "" {
		opts.Dnsmasq = "dnsmasq"
	}
	if opts.WpaSupplicant == "" {
		opts.WpaSupplicant = "wpa_supplicant"
	}
	if opts.Iw == "" {
		opts.Iw = "iw"
	}
	if opts.System == nil {
		opts.System = Host{}
	}
	if opts.DHCP == nil {
		opts.DHCP = dhcpAddress
	}
	if opts.BoardNetworks == nil {
		for _, p := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
			opts.BoardNetworks = append(opts.BoardNetworks, netip.MustParsePrefix(p))
		}
	}
	if opts.Bind == "" {
		opts.Bind = opts.Interface
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.Resolvers == nil {
		opts.Resolvers = func() ([]string, error) { return resolvers("/etc/resolv.conf") }
	}
	if opts.Lookup == nil {
		opts.Lookup = func(ctx context.Context, name string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip4", name)
		}
	}
	if opts.Connect == nil {
		opts.Connect = func(ctx context.Context, dialer *net.Dialer, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", address)
		}
	}
	if opts.StepLimit == 0 {
		opts.StepLimit = 5 * time.Second
	}
	return &Driver{opts: opts, mode: modeOff}
}

// Name implements core.Driver.
func (*Driver) Name() string { return "wifi" }

// Start implements core.Starter.
func (d *Driver) Start(ctx context.Context, c *core.Core) error {
	d.core = c
	d.ctx, d.quit = context.WithCancel(context.WithoutCancel(ctx))
	c.Offer(core.AccessPoint(d))
	if d.opts.ProxyListen != "" {
		if d.opts.Tokens == nil {
			return errors.New("the web proxy needs Tokens")
		}
		d.startProxy(d.ctx)
	}
	return nil
}

// Stop implements core.Stopper. The safe state has already turned the WiFi off.
func (d *Driver) Stop() error {
	if d.proxy != nil {
		d.proxy.stop()
	}
	if d.quit != nil {
		d.quit()
	}
	return nil
}

func (d *Driver) event(typ string, data map[string]any) {
	if d.core != nil {
		d.core.Event("wifi", typ, data)
	}
}

// Health implements core.Driver.
func (d *Driver) Health(context.Context) core.Health {
	var missing []string
	for _, p := range []string{d.opts.Hostapd, d.opts.Dnsmasq, d.opts.WpaSupplicant, d.opts.Iw, "nft", "ip"} {
		if _, err := exec.LookPath(p); err != nil {
			missing = append(missing, p)
		}
	}
	d.mu.Lock()
	detail := map[string]any{"mode": d.mode, "interface": d.opts.Interface, "network": d.opts.Network.String()}
	d.mu.Unlock()
	proxyDown := ""
	if d.proxy != nil {
		select {
		case <-d.proxy.ready:
			if d.proxy.err != nil {
				proxyDown = fmt.Sprintf("The web proxy does not listen on %s: %v", d.opts.ProxyListen, d.proxy.err)
			} else {
				detail["proxy"] = d.proxy.addr
			}
		default:
			proxyDown = fmt.Sprintf("The web proxy waits for an address on %s.", d.opts.ProxyListen)
		}
	}
	switch {
	case proxyDown != "":
		return core.Health{Reason: proxyDown, Detail: detail}
	case !d.opts.System.HasInterface(d.opts.Interface):
		return core.Health{Reason: fmt.Sprintf("The Pi has no WiFi interface %s.", d.opts.Interface), Detail: detail}
	case len(missing) > 0:
		return core.Health{Reason: "Programs are missing on the Pi: " + strings.Join(missing, ", ") + ". Run the install again.", Detail: detail}
	}
	return core.Health{Usable: true, Detail: detail}
}

// Safe turns the WiFi off and removes the firewall table and forwarding.
func (d *Driver) Safe(ctx context.Context) error {
	d.change.Lock()
	defer d.change.Unlock()
	return d.off(ctx, "safe_state")
}

// off ends any mode and puts the network back. Called with change held.
func (d *Driver) off(ctx context.Context, why string) error {
	d.mu.Lock()
	mode, ap, st := d.mode, d.ap, d.station
	d.mode, d.ap, d.station = modeOff, nil, nil
	if ap != nil {
		close(ap.ended)
	}
	d.mu.Unlock()
	if ap != nil {
		ap.stop()
	}
	if st != nil {
		st.stop()
	}
	err := d.restoreNetwork(ctx)
	d.freeRadio()
	if mode != modeOff {
		d.event("off", map[string]any{"mode": mode, "why": why})
	}
	return err
}

// AccessPoint implements core.AccessPoint.
func (d *Driver) AccessPoint() (netip.Addr, <-chan struct{}, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ap == nil {
		return netip.Addr{}, nil, refuse(d.mode, modeAP)
	}
	return d.ap.address, d.ap.ended, nil
}

// step runs one command of a change to the Pi's network, for a limited time.
func (d *Driver) step(ctx context.Context, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, d.opts.StepLimit)
	defer cancel()
	return d.opts.System.Command(ctx, program, args...)
}

// restoreNetwork removes what the modes changed in the Pi's network, also after a crash of the service.
func (d *Driver) restoreNetwork(ctx context.Context) error {
	sys := d.opts.System
	var errs []error
	if err := d.removeFirewall(ctx); err != nil {
		errs = append(errs, err)
	}
	// Forwarding is off unless the access point gives internet access. After a crash the old value is unknown,
	// and the Pi forwards nothing else.
	for _, iface := range []string{d.opts.Interface, d.opts.Uplink} {
		if _, err := sys.Sysctl("net/ipv4/conf/"+iface+"/forwarding", "0"); err != nil && sys.HasInterface(iface) {
			errs = append(errs, err)
		}
	}
	if sys.HasInterface(d.opts.Interface) {
		for _, args := range [][]string{{"addr", "flush", "dev", d.opts.Interface}, {"link", "set", d.opts.Interface, "down"}} {
			if out, err := d.step(ctx, "ip", args...); err != nil {
				errs = append(errs, fmt.Errorf("ip %s: %w %s", strings.Join(args, " "), err, out))
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return core.Fail("wifi_failed", "The jig could not put the Pi's network back: %v", err)
	}
	return nil
}

// The Pi 4's WiFi and Bluetooth share one radio (R35). The WiFi claims it in either mode and while it scans; a Bluetooth
// driver with a radio of its own never claims it.
const radioWhy = "the Pi's WiFi and Bluetooth share one radio"

func (d *Driver) claimRadio(use string) error {
	free := "wifi.off"
	if use == "scan" {
		free = "" // it ends by itself
	}
	return d.core.Claim(core.Claim{Resource: "radio", Driver: "wifi", Use: use, Free: free, Why: radioWhy})
}

func (d *Driver) freeRadio() { d.core.Unclaim("radio", "wifi") }

// refuse is the answer to a request that does not fit the current mode.
func refuse(mode, want string) *core.Error {
	next := "Turn it off first with wifi.off."
	switch {
	case mode == modeOff && want == modeAP:
		next = "Start an access point with wifi.ap-start."
	case mode == modeOff:
		next = "Start one with wifi.ap-start or wifi.join."
	}
	return core.Refuse("wifi_mode", false, "The WiFi is in mode %s; this needs mode %s. %s", mode, want, next).With("mode", mode)
}

// prepare makes the folder for the programs' configuration. Only root can list it; files that hold no secret
// are readable by the programs after they drop their rights.
func (d *Driver) prepare() error {
	if err := os.MkdirAll(d.opts.Dir, 0o711); err != nil {
		return core.Fail("wifi_failed", "The jig cannot make its folder %s: %v", d.opts.Dir, err)
	}
	return os.Chmod(d.opts.Dir, 0o711)
}

// resolvers reads the name servers of a resolv.conf.
func resolvers(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []string
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "nameserver" {
			if a, err := netip.ParseAddr(f[1]); err == nil && a.Is4() && !a.IsLoopback() {
				list = append(list, a.String())
			}
		}
	}
	return list, nil
}

type statusOut struct {
	Mode      string        `json:"mode" enum:"off,access_point,client"`
	AP        *apStatus     `json:"access_point,omitempty"`
	Client    *clientStatus `json:"client,omitempty"`
	LastError *core.Error   `json:"last_error,omitempty" jsonschema:"why the WiFi went off by itself, if it did"`
}

func (d *Driver) status(context.Context, *core.Call, struct{}) (statusOut, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := statusOut{Mode: d.mode, LastError: d.lastError}
	if d.ap != nil {
		s := d.ap.status()
		out.AP = &s
	}
	if d.station != nil {
		s := d.station.status()
		out.Client = &s
	}
	return out, nil
}

type offOut struct {
	Mode string `json:"mode" jsonschema:"the mode before"`
}

func (d *Driver) turnOff(ctx context.Context, _ *core.Call, _ struct{}) (offOut, error) {
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	mode := d.mode
	d.mu.Unlock()
	return offOut{mode}, d.off(context.WithoutCancel(ctx), "requested") // also when the client leaves
}

// Operations implements core.Driver.
func (d *Driver) Operations() []core.Operation {
	return []core.Operation{
		core.Op("wifi.status", "Report the WiFi's mode, its network and the devices on it.", d.status),
		core.Op("wifi.off", "Turn the WiFi off, whatever its mode.", d.turnOff, core.Hold),
		core.Op("wifi.ap-start", "Start an access point for the board. Internet access is off unless asked for.", d.apStart, core.Hold),
		core.Op("wifi.internet", "Switch internet access for the access point on or off. The devices stay connected.", d.internet, core.Hold),
		core.Op("wifi.scan", "List the WiFi networks the Pi sees. Not in access point mode.", d.scan, core.Hold),
		core.Op("wifi.join", "Join the board's own WiFi network as a client, and take an address there.", d.join, core.Hold),
		core.Op("wifi.http", "Send an HTTP request to a device on the test WiFi, in either mode, and return its answer.", d.request, core.Hold),
	}
}

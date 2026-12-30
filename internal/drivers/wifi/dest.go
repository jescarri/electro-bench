package wifi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
)

// Destination is the one rule for traffic the jig sends to the board, for wifi.http and the web proxy: only devices
// on the test WiFi's current network, never the Pi itself. It is checked on the address actually connected to, so a
// name, a redirect or a second DNS answer cannot get around it.
func (d *Driver) Destination(ip netip.Addr) *core.Error {
	ip = ip.Unmap()
	d.mu.Lock()
	mode, network, own := d.mode, netip.Prefix{}, netip.Addr{}
	switch {
	case d.ap != nil:
		network, own = d.opts.Network, d.ap.address
	case d.station != nil:
		network, own = d.station.address.Masked(), d.station.address.Addr()
	}
	d.mu.Unlock()
	if mode == modeOff {
		return core.Refuse("wifi_mode", true, "The WiFi is off; start an access point with wifi.ap-start or join the board's network with wifi.join.").
			With("mode", mode)
	}
	last := lastAddr(network)
	if !ip.Is4() || !network.Contains(ip) || ip == own || ip == network.Addr() || ip == last {
		return core.Refuse("destination_not_allowed", false, "%s is not a device on the test WiFi (%s); the jig sends requests only there.",
			ip, network).With("network", network.String())
	}
	return nil
}

func lastAddr(p netip.Prefix) netip.Addr {
	if !p.IsValid() {
		return netip.Addr{}
	}
	b := p.Masked().Addr().As4()
	host := uint32(1)<<(32-p.Bits()) - 1
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]) | host
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// errRefused carries the rule's refusal through the dialer, which wraps every error.
type errRefused struct{ e *core.Error }

func (r errRefused) Error() string { return r.e.Error() }

// refusal finds the rule's refusal in an error from a dial.
func refusal(err error) *core.Error {
	var r errRefused
	if errors.As(err, &r) {
		return r.e
	}
	return nil
}

// Dialer connects only where Destination allows, bound to the test WiFi's interface so that an overlapping route
// on another interface cannot take the connection.
func (d *Driver) Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{
		Timeout: timeout,
		Control: func(_, address string, c syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if e := d.Destination(ap.Addr()); e != nil {
				return errRefused{e}
			}
			if d.opts.Bind == "-" {
				return nil
			}
			var serr error
			if err := c.Control(func(fd uintptr) {
				serr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, d.opts.Bind)
			}); err != nil {
				return err
			}
			return serr
		},
	}
}

// dial is DialContext for HTTP transports.
func (d *Driver) dial(timeout time.Duration) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, _, address string) (net.Conn, error) {
		return d.dialChecked(ctx, address, timeout)
	}
}

// dialChecked connects to host:port on the test WiFi. An address the dialer could not even try, such as IPv6, is
// refused by the rule too.
func (d *Driver) dialChecked(ctx context.Context, address string, timeout time.Duration) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errRefused{core.BadInput("%q is not a host and a port.", address)}
	}
	if port == "" {
		return nil, errRefused{core.BadInput("%q has no port.", address)}
	}
	var bad *core.Error
	if errors.As(checkPort(port), &bad) {
		return nil, errRefused{bad}
	}
	deadline := time.Now().Add(timeout)
	addrs := []netip.Addr{}
	if ip, err := netip.ParseAddr(host); err == nil {
		if e := d.Destination(ip); e != nil {
			return nil, errRefused{e}
		}
		addrs = append(addrs, ip)
	} else if addrs, err = d.lookup(ctx, host, timeout); err != nil {
		return nil, errLookup{err}
	}
	var first error
	for i, ip := range addrs { // each gets its share of the time
		conn, err := d.opts.Connect(ctx, d.Dialer(time.Until(deadline)/time.Duration(len(addrs)-i)), net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		if first == nil {
			first = errDial{err}
		}
	}
	return nil, first
}

// lookup finds the addresses of a device's name. Whoever waits for the attempt sees that it is at this step.
func (d *Driver) lookup(ctx context.Context, name string, limit time.Duration) ([]netip.Addr, error) {
	a, _ := ctx.Value(attemptKey{}).(*attempt)
	if a != nil {
		a.looking.Store(true)
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	addrs, err := d.opts.Lookup(ctx, name)
	if err == nil && len(addrs) == 0 {
		err = fmt.Errorf("%s has no address", name)
	}
	if err == nil && a != nil { // a lookup that ran out of time was the last step
		a.looking.Store(false)
	}
	return addrs, err
}

func mustAddr(s string) netip.Addr {
	a, _ := netip.ParseAddr(s)
	return a
}

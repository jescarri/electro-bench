// Package listen opens the jig's listening addresses: the API and the web proxy, on one interface only.
package listen

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sync"
	"time"
)

// Listen opens an address such as eth0:8080. A host that is an interface name stands for that interface's IPv4
// address, and is waited for, because the network may come up after the service. An empty host is refused:
// it would listen on every interface.
func Listen(ctx context.Context, address string, log *slog.Logger) (net.Listener, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if host == "" {
		return nil, fmt.Errorf("listen address %q names no interface or IP address", address)
	}
	if net.ParseIP(host) != nil {
		return net.Listen("tcp", address)
	}
	return listenOn(ctx, host, port, log, 2*time.Second, interfaceIPs)
}

var errNoAddress = errors.New("no address")

// listenOn listens on an interface's IPv4 address, and moves along when the interface gets another one.
func listenOn(ctx context.Context, name, port string, log *slog.Logger, every time.Duration,
	addresses func(string) ([]net.IP, error)) (net.Listener, error) {
	var ip net.IP
	open := func() (net.Listener, error) {
		ips, err := addresses(name)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errNoAddress, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: %s has no IPv4 address", errNoAddress, name)
		}
		if slices.ContainsFunc(ips, ip.Equal) {
			return nil, nil
		}
		l, err := net.Listen("tcp", net.JoinHostPort(ips[0].String(), port))
		if err == nil {
			ip = ips[0]
		}
		return l, err
	}
	for told := false; ; {
		l, err := open()
		if err == nil {
			ctx, cancel := context.WithCancel(ctx)
			m := &moving{l: l, cancel: cancel}
			go func() {
				told := ""
				for {
					select {
					case <-ctx.Done():
						return
					case <-time.After(every):
					}
					// Without an address, such as while the cable is out, the old listener stays.
					l, err := open()
					switch {
					case err != nil && err.Error() != told:
						log.Warn("the jig keeps its old address", "interface", name, "reason", err)
					case l != nil:
						log.Info("the interface has a new address", "interface", name, "listen", l.Addr().String())
						m.move(l)
					}
					told = ""
					if err != nil {
						told = err.Error()
					}
				}
			}()
			return m, nil
		}
		if !errors.Is(err, errNoAddress) {
			return nil, err // such as a port that is taken
		}
		if !told {
			log.Warn("waiting for the network", "interface", name, "reason", err)
			told = true
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(every, time.Second)):
		}
	}
}

// moving is a listener whose address can change. Connections that are open stay open.
type moving struct {
	cancel context.CancelFunc

	mu     sync.Mutex
	l      net.Listener
	closed bool
}

func (m *moving) now() (net.Listener, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.l, m.closed
}

// Accept implements net.Listener.
func (m *moving) Accept() (net.Conn, error) {
	for {
		l, _ := m.now()
		conn, err := l.Accept()
		if now, closed := m.now(); err != nil && now != l && !closed {
			continue
		}
		return conn, err
	}
}

// Addr implements net.Listener.
func (m *moving) Addr() net.Addr { l, _ := m.now(); return l.Addr() }

// Close implements net.Listener.
func (m *moving) Close() error {
	m.cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return m.l.Close()
}

func (m *moving) move(to net.Listener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		_ = to.Close()
		return
	}
	_ = m.l.Close()
	m.l = to
}

func interfaceIPs(name string) ([]net.IP, error) {
	i, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	addrs, err := i.Addrs()
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			ips = append(ips, n.IP)
		}
	}
	return ips, nil
}

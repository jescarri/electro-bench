// Command jigd is the jig's service. It runs as root on the Raspberry Pi.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/pflag"

	"github.com/jescarri/electro-bench/internal/auth"
	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers"
	"github.com/jescarri/electro-bench/internal/httpapi"
)

// version is set by the Makefile.
var version = "dev"

const usage = `jigd: the jig's service

  jigd serve [flags]          run the service
  jigd token create <name>    create a token and show it once
  jigd token list             list the tokens' names
  jigd token revoke <name>    revoke a token at once

`

type config struct {
	listen, data, bench, esptool string
	wifi, uplink, wifiNetwork    string
	idle                         time.Duration
	diskLimit                    size
	uploadLimit                  size
}

// size is a number of bytes, written like 64MB.
type size int64

func (s *size) String() string { return fmt.Sprintf("%dMB", int64(*s)/1e6) }
func (*size) Type() string     { return "size" }
func (s *size) Set(text string) error {
	var n int64
	var unit string
	if _, err := fmt.Sscanf(text, "%d%s", &n, &unit); err != nil || n <= 0 {
		return errors.New("write it like 64MB or 5GB")
	}
	switch unit {
	case "MB":
		*s = size(n * 1e6)
	case "GB":
		*s = size(n * 1e9)
	default:
		return errors.New("write it like 64MB or 5GB")
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil {
		if !errors.Is(err, pflag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "jigd:", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	cfg := config{diskLimit: 5e9, uploadLimit: 64e6}
	fs := pflag.NewFlagSet("jigd", pflag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage+"Flags:\n"+fs.FlagUsages()) }
	fs.StringVar(&cfg.listen, "listen", "eth0:8080", "address to listen on: <interface or IP address>:<port>")
	fs.StringVar(&cfg.data, "data", "/var/lib/jig", "folder for tokens, bundles, runs and jobs")
	fs.StringVar(&cfg.bench, "bench", "/etc/jig/bench.yaml", "bench config: the known boards and their wiring")
	fs.StringVar(&cfg.esptool, "esptool", "/opt/jig/esptool", "path of esptool")
	fs.StringVar(&cfg.wifi, "wifi", "wlan0", "interface of the test WiFi")
	fs.StringVar(&cfg.uplink, "uplink", "eth0", "interface of the Ethernet side, for internet access on the test WiFi")
	fs.StringVar(&cfg.wifiNetwork, "wifi-network", "192.168.50.0/24", "IPv4 network of the jig's access point, /16 to /28")
	fs.DurationVar(&cfg.idle, "idle", 10*time.Minute, "a hold without operations expires after this time")
	fs.Var(&cfg.diskLimit, "disk-limit", "old runs and bundles are deleted above this size")
	fs.Var(&cfg.uploadLimit, "upload-limit", "larger uploads are refused")
	if err := fs.Parse(args); err != nil {
		return err
	}
	tokens := auth.Store{Path: filepath.Join(cfg.data, "tokens.json")}
	args = fs.Args()
	switch {
	case len(args) == 1 && args[0] == "serve":
		return serve(ctx, cfg, tokens)
	case len(args) == 3 && args[0] == "token" && args[1] == "create":
		token, err := tokens.Create(args[2])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, token)
		return err
	case len(args) == 3 && args[0] == "token" && args[1] == "revoke":
		return tokens.Revoke(args[2])
	case len(args) == 2 && args[0] == "token" && args[1] == "list":
		list, err := tokens.List()
		if err != nil {
			return err
		}
		for _, t := range list {
			_, _ = fmt.Fprintf(out, "%s\tcreated %s\n", t.Name, t.Created.Format(time.RFC3339))
		}
		return nil
	}
	fs.Usage()
	return errors.New("unknown command")
}

func serve(ctx context.Context, cfg config, tokens auth.Store) error {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	bench, err := benchconfig.Load(cfg.bench)
	if err != nil {
		return err
	}
	network, err := netip.ParsePrefix(cfg.wifiNetwork)
	if err != nil || !network.Addr().Is4() || network.Bits() < 16 || network.Bits() > 28 {
		return fmt.Errorf("--wifi-network %q is not an IPv4 network from /16 to /28", cfg.wifiNetwork)
	}
	c, err := core.New(core.Options{
		Log: log, Version: version, DataDir: cfg.data, IdleTimeout: cfg.idle, DiskLimit: int64(cfg.diskLimit),
		UploadLimit: int64(cfg.uploadLimit),
	}, drivers.All(drivers.Config{Bench: bench, Esptool: cfg.esptool, WiFi: cfg.wifi, Uplink: cfg.uplink, WiFiNetwork: network})...)
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	defer c.Close()
	l, err := listen(ctx, cfg.listen, log)
	if err != nil {
		return err
	}
	srv := httpapi.NewServer(httpapi.New(httpapi.Config{Core: c, Tokens: tokens, Log: log}), log)
	log.Info("the jig is ready", "listen", l.Addr().String(), "version", version)
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(l) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	c.Close() // ends the run and all streams, so that the server can finish
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(stop); err != nil && !errors.Is(err, http.ErrServerClosed) {
		_ = srv.Close()
	}
	return nil
}

// listen opens the API's address. A host that is an interface name stands for that interface's IPv4
// address, and is waited for, because the network may come up after the service.
func listen(ctx context.Context, address string, log *slog.Logger) (net.Listener, error) {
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

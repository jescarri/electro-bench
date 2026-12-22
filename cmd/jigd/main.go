// Command jigd is the jig's service. It runs as root on the Raspberry Pi.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/pflag"

	"github.com/jescarri/electro-bench/internal/auth"
	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers"
	"github.com/jescarri/electro-bench/internal/httpapi"
	"github.com/jescarri/electro-bench/internal/listen"
	"github.com/jescarri/electro-bench/internal/reference"
)

// version is set by the Makefile.
var version = "dev"

const usage = `jigd: the jig's service

  jigd serve [flags]          run the service
  jigd token create <name>    create a token and show it once
  jigd token list             list the tokens' names
  jigd token revoke <name>    revoke a token at once
  jigd reference              print the operation reference (docs/reference.md)

`

type config struct {
	listen, data, bench, esptool string
	wifi, uplink, wifiNetwork    string
	proxy, mqtt                  string
	bleAdapter                   string
	bleOwnRadio                  bool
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
	fs.StringVar(&cfg.proxy, "proxy-listen", "eth0:8081", "address of the web proxy to the board: <interface or IP address>:<port>")
	fs.StringVar(&cfg.mqtt, "mqtt-listen", "eth0:1883", "the agent's side of the MQTT broker: <interface or IP address>:<port>")
	fs.StringVar(&cfg.wifi, "wifi", "wlan0", "interface of the test WiFi")
	fs.StringVar(&cfg.uplink, "uplink", "eth0", "interface of the Ethernet side, for internet access on the test WiFi")
	fs.StringVar(&cfg.wifiNetwork, "wifi-network", "192.168.50.0/24", "IPv4 network of the jig's access point, /16 to /28")
	fs.StringVar(&cfg.bleAdapter, "ble-adapter", "hci0", "Bluetooth adapter of the jig")
	fs.BoolVar(&cfg.bleOwnRadio, "ble-own-radio", false, "the Bluetooth adapter has a radio of its own, such as a USB adapter, so Bluetooth LE and WiFi may run at once")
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
	case len(args) == 1 && args[0] == "reference":
		c, err := core.New(core.Options{}, drivers.All(drivers.Config{Bench: &benchconfig.Config{}})...)
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, reference.Markdown(c.Operations()))
		return err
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
	}, drivers.All(drivers.Config{Bench: bench, Esptool: cfg.esptool, WiFi: cfg.wifi, Uplink: cfg.uplink, WiFiNetwork: network,
		ProxyListen: cfg.proxy, MQTTListen: cfg.mqtt, BLEAdapter: cfg.bleAdapter, BLEOwnRadio: cfg.bleOwnRadio, Tokens: tokens,
		Log: log})...)
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	defer c.Close()
	l, err := listen.Listen(ctx, cfg.listen, log)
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

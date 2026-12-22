// Package drivers is the one list of the jig's drivers.
package drivers

import (
	"log/slog"
	"net/netip"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/ble"
	"github.com/jescarri/electro-bench/internal/drivers/board"
	"github.com/jescarri/electro-bench/internal/drivers/gpio"
	"github.com/jescarri/electro-bench/internal/drivers/mqtt"
	"github.com/jescarri/electro-bench/internal/drivers/wifi"
)

// Config is what the drivers need from the service's flags.
type Config struct {
	Bench       *benchconfig.Config
	Esptool     string
	WiFi        string       // interface of the test WiFi
	Uplink      string       // the Ethernet side
	WiFiNetwork netip.Prefix // of the access point
	ProxyListen string       // address of the web proxy
	MQTTListen  string       // the agent's side of the broker
	BLEAdapter  string       // Bluetooth adapter, such as hci0
	BLEOwnRadio bool         // the adapter does not share the WiFi's radio
	Tokens      wifi.Tokens
	Log         *slog.Logger
}

// All returns every driver, in the order they start. They reach their safe state in the opposite order.
func All(cfg Config) []core.Driver {
	return []core.Driver{
		board.New(board.Options{Boards: cfg.Bench.Boards, Esptool: cfg.Esptool}),
		wifi.New(wifi.Options{Interface: cfg.WiFi, Uplink: cfg.Uplink, Network: cfg.WiFiNetwork, ProxyListen: cfg.ProxyListen,
			Tokens: cfg.Tokens, Log: cfg.Log}),
		mqtt.New(mqtt.Options{AgentListen: cfg.MQTTListen, Log: cfg.Log}),
		ble.New(ble.Options{Adapter: cfg.BLEAdapter, OwnRadio: cfg.BLEOwnRadio, Log: cfg.Log}),
		gpio.New(gpio.Options{Boards: cfg.Bench.Boards}),
	}
}

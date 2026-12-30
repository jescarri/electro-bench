package wifi

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/proc"
)

type network struct {
	SSID    string  `json:"ssid" jsonschema:"empty for a hidden network"`
	BSSID   string  `json:"bssid"`
	Channel int     `json:"channel,omitempty"`
	Signal  float64 `json:"signal_dbm"`
	Secured bool    `json:"secured" jsonschema:"whether it needs a password"`
}

type scanOut struct {
	Networks []network `json:"networks" jsonschema:"strongest first; empty only when the scan ran and found nothing"`
}

func (d *Driver) scan(ctx context.Context, _ *core.Call, _ struct{}) (scanOut, error) {
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	mode := d.mode
	d.mu.Unlock()
	if mode == modeAP {
		return scanOut{}, refuse(mode, "off or client")
	}
	iface := d.opts.Interface
	if mode == modeOff {
		if err := d.claimRadio("scan"); err != nil {
			return scanOut{}, err
		}
		defer d.freeRadio()
		if out, err := d.opts.System.Command(ctx, "ip", "link", "set", iface, "up"); err != nil {
			if ctx.Err() != nil {
				return scanOut{}, ctx.Err() // the core says why
			}
			return scanOut{}, core.Fail("wifi_scan_failed", "The jig could not turn %s on to scan: %v %s", iface, err, out)
		}
		defer func() { _, _ = d.opts.System.Command(context.WithoutCancel(ctx), "ip", "link", "set", iface, "down") }()
	}
	var lines []string
	var err error
	// The radio may be busy for a moment, such as while wpa_supplicant scans by itself.
	for try := 0; try < 5; try++ {
		lines = lines[:0]
		err = proc.Run(ctx, d.opts.Iw, []string{"dev", iface, "scan"}, func(l string) { lines = append(lines, l) })
		if err == nil || !strings.Contains(strings.Join(lines, " "), "busy") {
			break
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
	}
	if ctx.Err() != nil {
		return scanOut{}, ctx.Err()
	}
	if err != nil {
		return scanOut{}, core.Fail("wifi_scan_failed", "The scan did not run: %v", err)
	}
	return scanOut{Networks: parseScan(lines)}, nil
}

var bssLine = regexp.MustCompile(`^BSS ([0-9a-f:]{17})`)

// parseScan reads the output of iw dev <interface> scan.
func parseScan(lines []string) []network {
	list := []network{}
	var cur *network
	for _, l := range lines {
		if m := bssLine.FindStringSubmatch(l); m != nil {
			list = append(list, network{BSSID: m[1]})
			cur = &list[len(list)-1]
			continue
		}
		if cur == nil {
			continue
		}
		key, value, _ := strings.Cut(l, ":")
		value = strings.TrimSpace(value)
		switch key {
		case "SSID":
			cur.SSID = unescapeSSID(value)
		case "signal":
			cur.Signal, _ = strconv.ParseFloat(strings.TrimSuffix(value, " dBm"), 64)
		case "DS Parameter set":
			cur.Channel, _ = strconv.Atoi(strings.TrimPrefix(value, "channel "))
		case "RSN", "WPA":
			cur.Secured = true
		case "capability":
			cur.Secured = cur.Secured || strings.Contains(value, "Privacy")
		}
	}
	slices.SortStableFunc(list, func(a, b network) int { return int(b.Signal*100) - int(a.Signal*100) })
	return list
}

// unescapeSSID undoes iw's \xNN escapes.
func unescapeSSID(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && s[i+1] == 'x' {
			if v, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

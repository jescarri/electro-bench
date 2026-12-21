package wifi

import (
	"bytes"
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

// table is the jig's own nftables table. It is replaced as a whole, in one transaction, at every change, and
// removed in the safe state. Other tables are never touched.
const table = "jig"

// rules describe what the test WiFi may reach.
type rules struct {
	Mode       string // modeAP or modeClient
	Interface  string // the test WiFi, such as wlan0
	Uplink     string // the Ethernet side, such as eth0
	Address    netip.Addr
	Network    netip.Prefix
	BrokerPort int
	Internet   bool
}

// private lists the addresses that no device on the test WiFi may reach through the Pi, also with internet on.
var private = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
	"192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3",
}

// The input chain lets devices on the test WiFi reach DHCP, DNS and the broker on the Pi's address there, and nothing
// else: not the API, the web proxy or SSH, on any of the Pi's addresses. IPv6 is dropped everywhere on that side.
var ruleset = template.Must(template.New("nft").Funcs(template.FuncMap{"join": strings.Join}).Parse(`
table inet {{.Table}} {}
delete table inet {{.Table}}
table inet {{.Table}} {
	set private4 {
		type ipv4_addr
		flags interval
		elements = { {{join .Private ", "}} }
	}
	chain input {
		type filter hook input priority filter - 10; policy accept;
		iifname "{{.R.Interface}}" jump from_wifi
	}
	chain from_wifi {
		meta nfproto ipv6 drop
		ct state established,related accept
{{- if eq .R.Mode "access_point"}}
		udp dport 67 accept
		ip daddr {{.R.Address}} udp dport 53 accept
		ip daddr {{.R.Address}} tcp dport { 53, {{.R.BrokerPort}} } accept
{{- else}}
		udp sport 67 udp dport 68 accept
{{- end}}
		drop
	}
	chain forward {
		type filter hook forward priority filter - 10; policy accept;
		iifname "{{.R.Interface}}" jump wifi_out
		oifname "{{.R.Interface}}" meta nfproto ipv4 ct state established,related accept
		oifname "{{.R.Interface}}" drop
	}
	chain wifi_out {
{{- if .R.Internet}}
		meta nfproto ipv4 oifname "{{.R.Uplink}}" ip saddr {{.R.Network}} ip daddr != @private4 accept
{{- end}}
		drop
	}
	chain postrouting {
		type nat hook postrouting priority srcnat; policy accept;
{{- if .R.Internet}}
		oifname "{{.R.Uplink}}" ip saddr {{.R.Network}} masquerade
{{- end}}
	}
}
`))

// text returns the ruleset that nft loads.
func (r rules) text() (string, error) {
	var b bytes.Buffer
	err := ruleset.Execute(&b, map[string]any{"Table": table, "Private": private, "R": r})
	return b.String(), err
}

// loadFirewall replaces the jig's table with one for r.
func (d *Driver) loadFirewall(ctx context.Context, r rules) error {
	text, err := r.text()
	if err != nil {
		return err
	}
	path := filepath.Join(d.opts.Dir, "firewall.nft")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return err
	}
	if out, err := d.opts.System.Command(ctx, "nft", "-f", path); err != nil {
		return fmt.Errorf("nft: %w %s", err, out)
	}
	return nil
}

// removeFirewall deletes the jig's table, if there is one.
func (d *Driver) removeFirewall(ctx context.Context) error {
	out, err := d.opts.System.Command(ctx, "nft", "list", "tables", "inet")
	if err != nil {
		return fmt.Errorf("nft: %w %s", err, out)
	}
	if !strings.Contains(out+"\n", "table inet "+table+"\n") {
		return nil
	}
	if out, err := d.opts.System.Command(ctx, "nft", "delete", "table", "inet", table); err != nil {
		return fmt.Errorf("nft: %w %s", err, out)
	}
	return nil
}

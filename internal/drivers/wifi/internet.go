package wifi

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jescarri/electro-bench/internal/core"
)

// state is what the jig knows of one part of the board's way to the internet.
type state int

const (
	closed state = iota
	open
	unknown // the step that changes it was killed
)

// The parts of the way, in the order in which they are opened.
const (
	partFirewall = iota
	partBoardSide
	partUplink
	partDNS
	parts
)

// way is the board's way to the internet through the Pi.
type way [parts]state

// maybeOpen says whether any part may be open.
func (w way) maybeOpen() bool { return w != way{} }

// reach says whether the board reaches the internet. DNS alone is a way out; forwarding without the firewall's leave is not.
func (w way) reach() state {
	switch {
	case w[partFirewall] == closed && w[partDNS] == closed:
		return closed
	case w[partDNS] == open, w[partFirewall] == open && w[partBoardSide] == open && w[partUplink] == open:
		return open
	}
	return unknown
}

func (w way) String() string {
	switch w.reach() {
	case closed:
		return "The board cannot reach the internet."
	case open:
		return "The board can still reach the internet."
	}
	return "The jig cannot tell whether the board can still reach the internet; wifi.off ends the access point."
}

// setPart opens or closes one part, and notes what is known of it then. servers are for DNS. Called with change held.
func (d *Driver) setPart(ctx context.Context, ap *accessPoint, part int, want state, servers string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), d.opts.StepLimit)
	defer cancel()
	was, after := ap.way[part], want
	if want == open { // it may be open before the step returns
		ap.set(part, unknown)
	}
	var err error
	switch part {
	case partFirewall:
		if err = d.loadFirewall(ctx, d.apRules(ap, want == open)); err != nil {
			after = was // nft changes everything or nothing
			var exit *exec.ExitError
			if ctx.Err() != nil || (errors.As(err, &exit) && !exit.Exited()) {
				after = unknown
			}
		}
	case partBoardSide, partUplink:
		iface, value := d.opts.Interface, "0"
		if part == partUplink {
			iface = d.opts.Uplink
		}
		if want == open {
			value = "1"
		}
		if _, err = d.opts.System.Sysctl("net/ipv4/conf/"+iface+"/forwarding", value); err != nil {
			err = fmt.Errorf("forwarding on %s: %w", iface, err)
			after = was
		}
	case partDNS:
		path := filepath.Join(d.opts.Dir, "resolv.conf")
		if want == closed {
			servers = ""
		}
		if err = os.WriteFile(path, []byte(servers), 0o644); err != nil {
			after = was
			if b, e := os.ReadFile(path); e == nil { // dnsmasq keeps its servers when it cannot read the file
				after = closed
				if len(b) > 0 {
					after = open
				}
			}
		}
	}
	ap.set(part, after)
	return err
}

func (ap *accessPoint) set(part int, s state) {
	ap.mu.Lock()
	defer ap.mu.Unlock()
	ap.way[part] = s
}

// setInternet changes the firewall, forwarding and DNS without touching the radio, so devices stay connected. It goes on
// when the client leaves. When opening fails, what was closed before is closed again; closing does every step it can.
// Called with change held.
func (d *Driver) setInternet(ctx context.Context, ap *accessPoint, on bool) error {
	before := ap.way
	var err error
	if on {
		err = d.openWay(ctx, ap)
	} else {
		var errs []error
		for part := parts - 1; part >= 0; part-- {
			errs = append(errs, d.setPart(ctx, ap, part, closed, ""))
		}
		err = errors.Join(errs...)
	}
	after := ap.way
	if before.maybeOpen() != after.maybeOpen() || before.reach() != after.reach() {
		data := map[string]any{"on": after.maybeOpen()}
		if after.reach() == unknown {
			data["unknown"] = true
		}
		d.event("internet", data)
	}
	return err
}

func (d *Driver) openWay(ctx context.Context, ap *accessPoint) error {
	servers, err := d.opts.Resolvers()
	if err != nil {
		return fmt.Errorf("the Pi's DNS servers: %w", err)
	}
	if len(servers) == 0 {
		return errors.New("the Pi has no DNS server to pass on")
	}
	resolv := "nameserver " + strings.Join(servers, "\nnameserver ") + "\n"
	before := ap.way
	old, _ := os.ReadFile(filepath.Join(d.opts.Dir, "resolv.conf"))
	for part := range parts {
		err := d.setPart(ctx, ap, part, open, resolv)
		if err == nil {
			continue
		}
		errs := []error{err}
		for ; part >= 0; part-- {
			back := closed
			if before[part] == open {
				back = open
			}
			if ap.way[part] != back {
				if err := d.setPart(ctx, ap, part, back, string(old)); err != nil {
					errs = append(errs, fmt.Errorf("undoing it: %w", err))
				}
			}
		}
		return errors.Join(errs...)
	}
	return nil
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
	if err := d.setInternet(ctx, ap, in.On); err != nil {
		to := "off"
		if in.On {
			to = "on"
		}
		return internetOut{}, core.Fail("wifi_failed", "The jig could not switch internet access %s: %s. %s", to, oneLine(err), ap.way)
	}
	return internetOut{in.On}, nil
}

// oneLine puts the errors that errors.Join puts on lines of their own on one line.
func oneLine(err error) string {
	return strings.TrimRight(strings.ReplaceAll(err.Error(), "\n", "; "), " .")
}

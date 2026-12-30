// Package ble is the driver for Bluetooth LE. The jig is a device that the board connects to, or a client that
// connects to the board, or both. It talks to BlueZ over D-Bus and serves the GATT calls itself, so that every
// read, write and subscription of the board is on the timeline.
package ble

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
)

const (
	bluez     = "org.bluez"
	iAdapter  = "org.bluez.Adapter1"
	iDevice   = "org.bluez.Device1"
	iService  = "org.bluez.GattService1"
	iChar     = "org.bluez.GattCharacteristic1"
	iAdvert   = "org.bluez.LEAdvertisement1"
	iProps    = "org.freedesktop.DBus.Properties"
	iObjects  = "org.freedesktop.DBus.ObjectManager"
	callLimit = 10 * time.Second
)

// Options configure the driver.
type Options struct {
	Bus     string // D-Bus address; default the system bus
	Adapter string // default hci0
	// OwnRadio says that the adapter has a radio of its own, such as a USB adapter. Without it, the adapter shares the
	// Pi 4's radio with the WiFi, and Bluetooth LE is refused while the WiFi uses it (R35).
	OwnRadio bool
	Log      *slog.Logger
}

// Driver implements core.Driver.
type Driver struct {
	opts Options
	core *core.Core
	ctx  context.Context

	change  sync.Mutex // held while a role starts or stops; taken before mu
	radio   sync.Mutex // held while the driver works out and claims what it uses the radio for; taken before mu
	scanner sync.Mutex // one scan at a time
	turns   *turns     // the requests of a board, in order
	dialing sync.Mutex // held while a connection to D-Bus is made; taken before mu

	mu        sync.Mutex
	conn      *dbus.Conn
	device    *device
	client    *client
	gone      chan struct{}            // closed, and replaced, when BlueZ leaves the bus
	connected map[dbus.ObjectPath]bool // devices BlueZ reports connected
	starting  map[string]int           // scans, connections and device starts that run, for the radio
}

// New returns the driver.
func New(opts Options) *Driver {
	if opts.Adapter == "" {
		opts.Adapter = "hci0"
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	return &Driver{opts: opts, turns: newTurns(), gone: make(chan struct{}), connected: map[dbus.ObjectPath]bool{}, starting: map[string]int{}}
}

// Name implements core.Driver.
func (*Driver) Name() string { return "ble" }

// Start implements core.Starter.
func (d *Driver) Start(ctx context.Context, c *core.Core) error {
	d.core = c
	d.ctx = context.WithoutCancel(ctx)
	return nil
}

// Stop implements core.Stopper.
func (d *Driver) Stop() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn != nil {
		return d.conn.Close()
	}
	return nil
}

func (d *Driver) event(typ string, data map[string]any) { d.core.Event("ble", typ, data) }

func (d *Driver) adapterPath() dbus.ObjectPath {
	return dbus.ObjectPath("/org/bluez/" + d.opts.Adapter)
}

// bus returns the connection to D-Bus, and makes one when there is none.
func (d *Driver) bus() (*dbus.Conn, error) {
	d.dialing.Lock()
	defer d.dialing.Unlock()
	d.mu.Lock()
	conn := d.conn
	d.mu.Unlock()
	if conn != nil && conn.Connected() {
		return conn, nil
	}
	// mu is not held from here on: received takes it, and the replies to the calls below come after what received handles.
	var err error
	if d.opts.Bus == "" {
		conn, err = dbus.ConnectSystemBus(dbus.WithIncomingInterceptor(d.received))
	} else {
		conn, err = dbus.Connect(d.opts.Bus, dbus.WithIncomingInterceptor(d.received))
	}
	if err != nil {
		return nil, core.Broken("ble_no_dbus", "The jig cannot reach D-Bus, through which it talks to BlueZ: %v", err)
	}
	for _, m := range [][]dbus.MatchOption{
		{dbus.WithMatchSender(bluez), dbus.WithMatchInterface(iProps), dbus.WithMatchMember("PropertiesChanged")},
		{dbus.WithMatchSender(bluez), dbus.WithMatchInterface(iObjects)},
		{dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, bluez)},
	} {
		if err := conn.AddMatchSignal(m...); err != nil {
			_ = conn.Close()
			return nil, core.Broken("ble_no_dbus", "The jig cannot follow BlueZ on D-Bus: %v", err)
		}
	}
	ch := make(chan *dbus.Signal, 1000)
	conn.Signal(ch)
	go d.signals(ch)
	d.mu.Lock()
	d.conn = conn
	d.mu.Unlock()
	return conn, nil
}

func callCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), callLimit)
}

// call calls a BlueZ method. It never starts bluetoothd through D-Bus activation: a stopped BlueZ is reported as such.
func call(conn *dbus.Conn, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	ctx, cancel := callCtx()
	defer cancel()
	return conn.Object(bluez, path).CallWithContext(ctx, method, dbus.FlagNoAutoStart, args...)
}

type managed = map[dbus.ObjectPath]map[string]map[string]dbus.Variant

// objects returns what BlueZ has: adapters, devices and their GATT objects.
func objects(conn *dbus.Conn) (managed, error) {
	var objs managed
	if err := call(conn, "/", iObjects+".GetManagedObjects").Store(&objs); err != nil {
		return nil, bluezError(err)
	}
	return objs, nil
}

// bluezError turns a failed call to BlueZ into a jig error. BlueZ not running is its own error.
func bluezError(err error) *core.Error {
	var e dbus.Error
	if errors.As(err, &e) {
		switch e.Name {
		case "org.freedesktop.DBus.Error.ServiceUnknown", "org.freedesktop.DBus.Error.NameHasNoOwner":
			return core.Fail("ble_bluez_stopped", "BlueZ (bluetoothd) does not run on the Pi. Start it with systemctl start bluetooth.")
		case "org.freedesktop.DBus.Error.NoReply": // from the bus, when BlueZ goes before it answers; the jig's own limit is DeadlineExceeded
			return core.Fail("ble_bluez_stopped", "BlueZ (bluetoothd) stopped before it answered the jig. If it does not run, start it with systemctl start bluetooth.")
		}
		if blocked(e) {
			return blockedError()
		}
		return core.Fail("ble_failed", "BlueZ: %s", dbusText(e))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return core.Fail("ble_failed", "BlueZ did not answer within %s.", callLimit)
	}
	return core.Fail("ble_failed", "BlueZ: %v", err)
}

// jigError returns the jig error in err, which the driver's own helpers always return.
func jigError(err error) *core.Error {
	var e *core.Error
	if errors.As(err, &e) {
		return e
	}
	return core.Fail("ble_failed", "%v", err)
}

func dbusText(e dbus.Error) string {
	short := strings.TrimPrefix(strings.TrimPrefix(e.Name, "org.bluez.Error."), "org.freedesktop.DBus.Error.")
	if len(e.Body) > 0 {
		if s, ok := e.Body[0].(string); ok && s != "" {
			return short + ": " + s
		}
	}
	return short
}

func blocked(e dbus.Error) bool {
	return strings.HasSuffix(e.Name, ".Blocked") || strings.Contains(strings.ToLower(dbusText(e)), "rfkill")
}

func blockedError() *core.Error {
	return core.Fail("ble_radio_blocked", "The Pi's Bluetooth radio is blocked (rfkill). Unblock it on the Pi with rfkill unblock bluetooth, or run the install again.")
}

// ready checks that BlueZ runs and has the adapter, and powers the adapter on with pairing off. It returns the
// connection to use.
func (d *Driver) ready() (*dbus.Conn, error) {
	conn, err := d.bus()
	if err != nil {
		return nil, err
	}
	objs, err := objects(conn)
	if err != nil {
		return nil, err
	}
	a, ok := objs[d.adapterPath()][iAdapter]
	if !ok {
		return nil, core.Broken("ble_no_adapter", "BlueZ has no Bluetooth adapter %s on the Pi.", d.opts.Adapter)
	}
	if state, _ := a["PowerState"].Value().(string); state == "off-blocked" {
		return nil, blockedError()
	}
	if on, _ := a["Powered"].Value().(bool); !on {
		if err := call(conn, d.adapterPath(), iProps+".Set", iAdapter, "Powered", dbus.MakeVariant(true)).Err; err != nil {
			return nil, bluezError(err)
		}
	}
	// No pairing is asked for or accepted: the board talks to the jig without bonding.
	if p, _ := a["Pairable"].Value().(bool); p {
		if err := call(conn, d.adapterPath(), iProps+".Set", iAdapter, "Pairable", dbus.MakeVariant(false)).Err; err != nil {
			return nil, bluezError(err)
		}
	}
	return conn, nil
}

// onChip refuses when the connected board's chip has no Bluetooth, as the bench config says. With no board known,
// the jig's radio works all the same.
func (d *Driver) onChip() error {
	b, ok := core.Capability[core.ConnectedBoard](d.core)
	if !ok {
		return nil
	}
	id, chip, err := b.ConnectedBoard()
	if err != nil || benchconfig.Bluetooth(chip) {
		return nil
	}
	return core.Refuse("ble_not_on_chip", false, "Board %s is an %s, which has no Bluetooth (from the bench config).", id, chip).
		With("board", id).With("chip", chip)
}

// Health implements core.Driver.
func (d *Driver) Health(context.Context) core.Health {
	d.mu.Lock()
	detail := map[string]any{"device": d.device != nil, "client": d.client != nil}
	d.mu.Unlock()
	conn, err := d.bus()
	if err != nil {
		return core.Health{Reason: jigError(err).Reason, Detail: detail}
	}
	objs, err := objects(conn)
	if err != nil {
		return core.Health{Reason: jigError(err).Reason, Detail: detail}
	}
	a, ok := objs[d.adapterPath()][iAdapter]
	if !ok {
		return core.Health{Reason: fmt.Sprintf("BlueZ has no Bluetooth adapter %s on the Pi.", d.opts.Adapter), Detail: detail}
	}
	detail["address"], _ = a["Address"].Value().(string)
	detail["power"], _ = a["PowerState"].Value().(string)
	if detail["power"] == "off-blocked" {
		return core.Health{Reason: blockedError().Reason, Detail: detail}
	}
	return core.Health{Usable: true, Detail: detail}
}

// Safe implements core.Driver: no advertising, no scan, no connection, no services.
func (d *Driver) Safe(context.Context) error {
	d.change.Lock()
	defer d.change.Unlock()
	d.stopDevice("safe_state")
	d.stopClient("safe_state")
	defer d.settleRadio()
	d.mu.Lock()
	conn := d.conn
	d.mu.Unlock()
	if conn == nil {
		return nil
	}
	objs, err := objects(conn)
	if err != nil {
		if jigError(err).Code == "ble_bluez_stopped" {
			return nil // nothing is advertised or connected without BlueZ
		}
		return err
	}
	var errs []error
	if on, _ := objs[d.adapterPath()][iAdapter]["Discovering"].Value().(bool); on {
		if err := call(conn, d.adapterPath(), iAdapter+".StopDiscovery").Err; err != nil {
			errs = append(errs, fmt.Errorf("stop the scan: %w", bluezError(err)))
		}
	}
	for path, ifaces := range objs {
		if on, _ := ifaces[iDevice]["Connected"].Value().(bool); on && d.ours(path) {
			if err := call(conn, path, iDevice+".Disconnect").Err; err != nil {
				errs = append(errs, fmt.Errorf("disconnect %s: %w", address(path), bluezError(err)))
			}
		}
	}
	return errors.Join(errs...)
}

// ours says whether a BlueZ object belongs to the jig's adapter.
func (d *Driver) ours(path dbus.ObjectPath) bool {
	return strings.HasPrefix(string(path), string(d.adapterPath())+"/dev_")
}

// address turns a device path, such as /org/bluez/hci0/dev_24_0A_C4_00_00_01, into its address.
func address(path dbus.ObjectPath) string {
	s := string(path)
	i := strings.LastIndex(s, "/dev_")
	if i < 0 {
		return s
	}
	s = s[i+5:]
	if j := strings.IndexByte(s, '/'); j >= 0 {
		s = s[:j]
	}
	return strings.ReplaceAll(s, "_", ":")
}

// received puts what BlueZ reports on the timeline: connections, disconnections and notifications. godbus calls it for each message
// in the order of arrival, before it passes the message on, so what a board does comes after its connection. It must not call
// D-Bus, whose replies wait for it, or take a lock that is held during such a call.
func (d *Driver) received(m *dbus.Message) {
	iface, _ := m.Headers[dbus.FieldInterface].Value().(string)
	member, _ := m.Headers[dbus.FieldMember].Value().(string)
	if m.Type == dbus.TypeMethodCall && iface == iChar && slices.Contains(requests, member) {
		d.turns.join(m)
	}
	if m.Type != dbus.TypeSignal {
		return
	}
	from, _ := m.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)
	switch iface + "." + member {
	case "org.freedesktop.DBus.NameOwnerChanged":
		if bluezStopped(m.Body) {
			d.mu.Lock()
			d.connected = map[dbus.ObjectPath]bool{}
			close(d.gone)
			d.gone = make(chan struct{})
			d.mu.Unlock()
		}
	case iObjects + ".InterfacesAdded":
		if len(m.Body) == 2 {
			path, _ := m.Body[0].(dbus.ObjectPath)
			ifaces, _ := m.Body[1].(map[string]map[string]dbus.Variant)
			if on, _ := ifaces[iDevice]["Connected"].Value().(bool); on && d.ours(path) {
				d.linked(path, true)
			}
		}
	case iObjects + ".InterfacesRemoved":
		if len(m.Body) == 2 {
			path, _ := m.Body[0].(dbus.ObjectPath)
			ifaces, _ := m.Body[1].([]string)
			if slices.Contains(ifaces, iDevice) {
				d.linked(path, false)
			}
		}
	case iProps + ".PropertiesChanged":
		if len(m.Body) < 2 || !d.ours(from) {
			return
		}
		of, _ := m.Body[0].(string)
		changed, _ := m.Body[1].(map[string]dbus.Variant)
		switch of {
		case iDevice:
			if v, ok := changed["Connected"]; ok {
				on, _ := v.Value().(bool)
				d.linked(from, on)
			}
		case iChar:
			if v, ok := changed["Value"]; ok {
				value, _ := v.Value().([]byte)
				d.notified(from, value)
			}
		}
	}
}

// bluezStopped says whether the body of a NameOwnerChanged signal means that BlueZ stopped.
func bluezStopped(body []any) bool {
	return len(body) == 3 && body[0] == bluez && body[2] == ""
}

// signals ends the roles when BlueZ stops. That calls D-Bus, which received may not do.
func (d *Driver) signals(ch chan *dbus.Signal) {
	for s := range ch {
		if s.Name == "org.freedesktop.DBus.NameOwnerChanged" && bluezStopped(s.Body) {
			d.bluezGone()
		}
	}
}

// linked notes a device connecting or disconnecting, once for each change.
func (d *Driver) linked(path dbus.ObjectPath, on bool) {
	if !on {
		d.turns.drain() // what the board did before it went comes first
	}
	d.mu.Lock()
	was := d.connected[path]
	if on {
		d.connected[path] = true
	} else {
		delete(d.connected, path)
	}
	dev, cl := d.device, d.client
	d.mu.Unlock()
	if was == on {
		return
	}
	data := map[string]any{"device": address(path)}
	if cl != nil && cl.has(path) {
		data["role"] = "client"
	} else if dev != nil {
		data["role"] = "device"
	}
	if on {
		d.event("connected", data)
	} else {
		d.event("disconnected", data)
		if cl != nil {
			cl.lost(path, d.core.Now())
		}
	}
}

// bluezGone notes BlueZ stopping: the roles end, because BlueZ forgot them.
func (d *Driver) bluezGone() {
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	active := d.device != nil || d.client != nil
	d.mu.Unlock()
	if active {
		d.event("failed", map[string]any{"reason": "BlueZ (bluetoothd) stopped."})
	}
	d.stopDevice("bluez_stopped")
	d.stopClient("bluez_stopped")
}

// radioWhy says why the radio cannot be shared, in a refusal.
const radioWhy = "the Pi's WiFi and Bluetooth share one radio"

// useRadio claims the shared radio before Bluetooth LE starts something: a scan, a connection ("client") or the device
// role ("device"), as what says. The returned function ends that start, whether it worked or not; the radio stays
// claimed while any start runs or a role is left, and is freed when nothing is.
func (d *Driver) useRadio(what string) (done func(), err error) {
	if d.opts.OwnRadio {
		return func() {}, nil
	}
	d.radio.Lock()
	defer d.radio.Unlock()
	d.mu.Lock()
	d.starting[what]++
	d.mu.Unlock()
	if err := d.claimRadio(); err != nil {
		d.mu.Lock()
		d.starting[what]--
		d.mu.Unlock()
		return nil, err
	}
	return func() {
		d.radio.Lock()
		defer d.radio.Unlock()
		d.mu.Lock()
		d.starting[what]--
		d.mu.Unlock()
		_ = d.claimRadio()
	}, nil
}

// settleRadio claims the radio for what Bluetooth LE still does, and frees it when that is nothing. A role that ends
// calls it after the role is gone.
func (d *Driver) settleRadio() {
	if d.opts.OwnRadio {
		return
	}
	d.radio.Lock()
	defer d.radio.Unlock()
	_ = d.claimRadio()
}

// claimRadio claims the radio for what Bluetooth LE does now, or frees it when that is nothing. Called with radio held,
// so that what it reads and what it claims are the same. Only a new start can be refused: while anything runs, the
// driver holds the radio already and a claim only updates what for.
func (d *Driver) claimRadio() error {
	use, free := d.radioUse()
	if use == "" {
		d.core.Unclaim("radio", "ble")
		return nil
	}
	return d.core.Claim(core.Claim{Resource: "radio", Driver: "ble", Use: use, Free: free, Why: radioWhy})
}

// radioUse says what Bluetooth LE uses the radio for now, and the operations that end it; empty for nothing. A scan
// ends by itself, so it names no operation.
func (d *Driver) radioUse() (use, free string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var uses, frees []string
	if d.device != nil || d.starting["device"] > 0 {
		uses, frees = append(uses, "device"), append(frees, "ble.device-stop")
	}
	if d.client != nil || d.starting["client"] > 0 {
		uses, frees = append(uses, "client"), append(frees, "ble.disconnect")
	}
	if d.starting["scan"] > 0 {
		uses = append(uses, "scan")
	}
	return strings.Join(uses, " and "), strings.Join(frees, " and ")
}

// Operations implements core.Driver.
func (d *Driver) Operations() []core.Operation {
	return append(d.deviceOps(), d.clientOps()...)
}

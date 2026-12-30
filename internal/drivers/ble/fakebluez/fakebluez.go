// Package fakebluez is a fake BlueZ on a private D-Bus, for the tests of the Bluetooth LE driver. It plays the
// adapter, and the board on the other side of the radio: a central that connects to the jig's GATT application,
// and peripherals that the jig scans for and connects to.
package fakebluez

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	adapterPath = dbus.ObjectPath("/org/bluez/hci0")
	iAdapter    = "org.bluez.Adapter1"
	iDevice     = "org.bluez.Device1"
	iService    = "org.bluez.GattService1"
	iChar       = "org.bluez.GattCharacteristic1"
	iProps      = "org.freedesktop.DBus.Properties"
	iObjects    = "org.freedesktop.DBus.ObjectManager"
)

// Bus starts a private dbus-daemon and returns its address. It stops when the test ends.
func Bus(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "jig-dbus-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	conf := filepath.Join(dir, "bus.conf")
	err = os.WriteFile(conf, []byte(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>custom</type>
  <listen>unix:path=`+filepath.Join(dir, "bus")+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("dbus-daemon", "--config-file="+conf, "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("dbus-daemon, which the Bluetooth tests need: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("dbus-daemon gave no address: %v", err)
	}
	return strings.TrimSpace(line)
}

// Options shape the fake.
type Options struct {
	NoAdapter bool // BlueZ runs, but there is no hci0
	Blocked   bool // the radio is blocked by rfkill
}

// BlueZ is the fake.
type BlueZ struct {
	t       testing.TB
	address string
	opts    Options

	mu          sync.Mutex
	conn        *dbus.Conn
	objects     map[dbus.ObjectPath]*object
	powered     bool
	discovering bool
	app         *registration
	adv         *registration
	peripherals map[string]*Peripheral        // by address
	cache       map[dbus.ObjectPath][]Service // what a device had when it was last connected, as BlueZ keeps it
	received    []Notification
	scanError   string
	scanDelay   time.Duration
	links       []Link
	loseListing dbus.ObjectPath // the device that is lost when the objects are listed next
	connects    int
	slow        time.Duration // how long Disconnect takes
	calls       []Call
	ends        map[dbus.ObjectPath]chan struct{} // closed to end a Connect that blocks
	stopped     chan struct{}                     // closed when this bluetoothd stops
}

// Call is a call of Connect or Disconnect by the jig.
type Call struct {
	Method string
	At     time.Time
}

// Calls lists the jig's calls of Connect and Disconnect, in order.
func (b *BlueZ) Calls() []Call {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

// SlowDisconnects makes Disconnect take this long. The device stays connected until then, as with a board that does not answer.
func (b *BlueZ) SlowDisconnects(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.slow = d
}

// Linked says whether a peripheral has a link.
func (b *BlueZ) Linked(address string) bool {
	on, _ := b.get(DevicePath(address), iDevice, "Connected").(bool)
	return on
}

// Link is how a connection of the jig to a peripheral goes.
type Link int

// The ways a link goes wrong. A link that is not told otherwise holds.
const (
	Holds Link = iota
	// Drops comes up and is lost at once, as on the Pi 4 when the first packets of a link are lost.
	Drops
	// Hangs comes up, but its services are never resolved.
	Hangs
	// DropsLate is lost right after its services were resolved. ServicesResolved still says true, as it does in the moment before
	// BlueZ clears it.
	DropsLate
	// DropsListing is lost while the jig lists the services, after it saw them resolved.
	DropsListing
	// Refused is no link at all: BlueZ refuses to connect, as with the adapter off.
	Refused
	// Blocks is no link for as long as the jig waits: Connect returns when the jig calls Disconnect, or never when BlueZ stops.
	Blocks
)

// NextLinks sets how the next connections to a peripheral go, in order; those after them hold.
func (b *BlueZ) NextLinks(links ...Link) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.links = links
}

// Connects returns how often the jig asked for a connection.
func (b *BlueZ) Connects() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.connects
}

// RefuseScans makes StartDiscovery return this D-Bus error; empty lets it scan again.
func (b *BlueZ) RefuseScans(dbusError string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scanError = dbusError
}

// DelayScans makes StartDiscovery answer only after this long.
func (b *BlueZ) DelayScans(delay time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scanDelay = delay
}

type registration struct {
	sender  string
	path    dbus.ObjectPath
	objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
}

// Notification is a value that a characteristic sent, as the fake received it.
type Notification struct {
	From  string // the jig, or a peripheral's address
	UUID  string
	Value []byte
}

// Peripheral is a board that advertises, for the jig as a client.
type Peripheral struct {
	Address  string
	Name     string
	RSSI     int16
	Services []Service
}

// Service is a GATT service of a peripheral.
type Service struct {
	UUID            string
	Characteristics []*Char
}

// Char is a characteristic of a peripheral. Writes go to Written.
type Char struct {
	UUID    string
	Flags   []string
	Value   []byte
	Written [][]byte
	// OnSubscribe, if set, is notified as soon as the jig subscribes, before StartNotify returns, as a board may.
	OnSubscribe []byte

	notifying bool
	path      dbus.ObjectPath
}

// object is a D-Bus object of the fake, with its properties.
type object struct {
	path  dbus.ObjectPath
	props map[string]map[string]dbus.Variant
}

// Start connects the fake to the bus as org.bluez.
func Start(t testing.TB, address string, opts Options) *BlueZ {
	t.Helper()
	b := &BlueZ{t: t, address: address, opts: opts, peripherals: map[string]*Peripheral{}, cache: map[dbus.ObjectPath][]Service{}}
	if err := b.connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Stop)
	return b
}

func (b *BlueZ) connect() error {
	conn, err := dbus.Connect(b.address)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.conn = conn
	b.objects = map[dbus.ObjectPath]*object{}
	b.ends = map[dbus.ObjectPath]chan struct{}{}
	b.stopped = make(chan struct{})
	b.powered = !b.opts.Blocked
	b.mu.Unlock()
	if err := conn.Export(root{b}, "/", iObjects); err != nil {
		return err
	}
	if !b.opts.NoAdapter {
		state := "on"
		if b.opts.Blocked {
			state = "off-blocked"
		}
		b.add(adapterPath, map[string]map[string]dbus.Variant{iAdapter: {
			"Address": dbus.MakeVariant("DC:A6:32:00:00:01"), "Powered": dbus.MakeVariant(!b.opts.Blocked),
			"PowerState": dbus.MakeVariant(state), "Pairable": dbus.MakeVariant(true), "Discovering": dbus.MakeVariant(false),
		}, "org.bluez.GattManager1": {}, "org.bluez.LEAdvertisingManager1": {}})
		for iface, v := range map[string]any{iAdapter: adapter{b}, "org.bluez.GattManager1": gattManager{b}, "org.bluez.LEAdvertisingManager1": advManager{b}} {
			if err := conn.Export(v, adapterPath, iface); err != nil {
				return err
			}
		}
	}
	if err := conn.AddMatchSignal(dbus.WithMatchInterface(iProps), dbus.WithMatchMember("PropertiesChanged")); err != nil {
		return err
	}
	ch := make(chan *dbus.Signal, 100)
	conn.Signal(ch)
	go b.signals(ch)
	// The name comes last: godbus may not export an object while it answers calls to it, and a jig calls as soon as BlueZ is back.
	reply, err := conn.RequestName("org.bluez", dbus.NameFlagDoNotQueue)
	if err != nil {
		return fmt.Errorf("org.bluez: %w", err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return fmt.Errorf("org.bluez is taken: %v", reply)
	}
	return nil
}

// Stop is bluetoothd stopping: the name goes away.
func (b *BlueZ) Stop() {
	b.mu.Lock()
	conn := b.conn
	if b.conn != nil {
		close(b.stopped)
	}
	b.conn = nil
	b.app, b.adv = nil, nil
	b.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// Restart is bluetoothd starting again, with no registrations and no devices.
func (b *BlueZ) Restart() {
	b.Stop()
	if err := b.connect(); err != nil {
		b.t.Fatal(err)
	}
}

// signals collects the notifications that the jig's characteristics, as a device, send.
func (b *BlueZ) signals(ch chan *dbus.Signal) {
	for s := range ch {
		if len(s.Body) < 2 || s.Body[0] != iChar {
			continue
		}
		changed, _ := s.Body[1].(map[string]dbus.Variant)
		v, ok := changed["Value"]
		if !ok {
			continue
		}
		b.mu.Lock()
		if b.app != nil && s.Sender == b.app.sender {
			uuid, _ := b.app.objects[s.Path][iChar]["UUID"].Value().(string)
			value, _ := v.Value().([]byte)
			b.received = append(b.received, Notification{From: "jig", UUID: uuid, Value: value})
		}
		b.mu.Unlock()
	}
}

func (b *BlueZ) add(path dbus.ObjectPath, props map[string]map[string]dbus.Variant) {
	b.mu.Lock()
	o := &object{path: path, props: props}
	b.objects[path] = o
	conn := b.conn
	b.mu.Unlock()
	_ = conn.Export(properties{b, path}, path, iProps)
	_ = conn.Emit("/", iObjects+".InterfacesAdded", path, props)
}

func (b *BlueZ) remove(path dbus.ObjectPath) {
	b.mu.Lock()
	o := b.objects[path]
	delete(b.objects, path)
	conn := b.conn
	b.mu.Unlock()
	if o == nil {
		return
	}
	var ifaces []string
	for i := range o.props {
		ifaces = append(ifaces, i)
		_ = conn.Export(nil, path, i)
	}
	_ = conn.Export(nil, path, iProps)
	_ = conn.Emit("/", iObjects+".InterfacesRemoved", path, ifaces)
}

func (b *BlueZ) set(path dbus.ObjectPath, iface, name string, v any) {
	b.mu.Lock()
	o := b.objects[path]
	conn := b.conn
	if o != nil {
		o.props[iface][name] = dbus.MakeVariant(v)
	}
	b.mu.Unlock()
	if o != nil && conn != nil {
		_ = conn.Emit(path, iProps+".PropertiesChanged", iface, map[string]dbus.Variant{name: dbus.MakeVariant(v)}, []string{})
	}
}

func (b *BlueZ) get(path dbus.ObjectPath, iface, name string) any {
	b.mu.Lock()
	defer b.mu.Unlock()
	if o := b.objects[path]; o != nil {
		if v, ok := o.props[iface][name]; ok {
			return v.Value()
		}
	}
	return nil
}

// DevicePath is where BlueZ keeps a device with this address.
func DevicePath(address string) dbus.ObjectPath {
	return adapterPath + "/dev_" + dbus.ObjectPath(strings.ReplaceAll(strings.ToUpper(address), ":", "_"))
}

type root struct{ b *BlueZ }

func (r root) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	r.b.mu.Lock()
	lose := r.b.loseListing
	r.b.loseListing = ""
	r.b.mu.Unlock()
	if lose != "" {
		r.b.set(lose, iDevice, "Connected", false)
	}
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	out := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{}
	for p, o := range r.b.objects {
		ifaces := map[string]map[string]dbus.Variant{}
		for i, props := range o.props {
			ifaces[i] = maps(props)
		}
		out[p] = ifaces
	}
	return out, nil
}

func maps(in map[string]dbus.Variant) map[string]dbus.Variant {
	out := make(map[string]dbus.Variant, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

type properties struct {
	b    *BlueZ
	path dbus.ObjectPath
}

func (p properties) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	if o := p.b.objects[p.path]; o != nil {
		if v, ok := o.props[iface][name]; ok {
			return v, nil
		}
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{"No such property " + name})
}

func (p properties) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	if o := p.b.objects[p.path]; o != nil {
		if props, ok := o.props[iface]; ok {
			return maps(props), nil
		}
	}
	return nil, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{"No such interface " + iface})
}

func (p properties) Set(iface, name string, v dbus.Variant) *dbus.Error {
	if p.path == adapterPath && iface == iAdapter {
		switch name {
		case "Powered":
			on, _ := v.Value().(bool)
			if on && p.b.opts.Blocked {
				return dbus.NewError("org.bluez.Error.Failed", []any{"Blocked through rfkill"})
			}
			p.b.mu.Lock()
			p.b.powered = on
			p.b.mu.Unlock()
			p.b.set(p.path, iface, name, on)
			p.b.set(p.path, iface, "PowerState", map[bool]string{true: "on", false: "off"}[on])
			return nil
		case "Pairable":
			p.b.set(p.path, iface, name, v.Value())
			return nil
		}
	}
	return dbus.NewError("org.freedesktop.DBus.Error.PropertyReadOnly", []any{name})
}

// Pairable is the adapter's Pairable property.
func (b *BlueZ) Pairable() bool { v, _ := b.get(adapterPath, iAdapter, "Pairable").(bool); return v }

// Powered is the adapter's Powered property.
func (b *BlueZ) Powered() bool { v, _ := b.get(adapterPath, iAdapter, "Powered").(bool); return v }

// Discovering says whether a scan runs.
func (b *BlueZ) Discovering() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.discovering
}

// ---- the jig as a device ----

type gattManager struct{ b *BlueZ }

func (g gattManager) RegisterApplication(sender dbus.Sender, path dbus.ObjectPath, _ map[string]dbus.Variant) *dbus.Error {
	g.b.mu.Lock()
	if g.b.app != nil {
		g.b.mu.Unlock()
		return dbus.NewError("org.bluez.Error.AlreadyExists", []any{"Already Exists"})
	}
	conn := g.b.conn
	g.b.mu.Unlock()
	var objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := conn.Object(string(sender), path).Call(iObjects+".GetManagedObjects", 0).Store(&objects); err != nil {
		return dbus.NewError("org.bluez.Error.Failed", []any{err.Error()})
	}
	for p, ifaces := range objects {
		if c, ok := ifaces[iChar]; ok {
			if _, ok := c["Flags"].Value().([]string); !ok {
				return dbus.NewError("org.bluez.Error.Failed", []any{"characteristic " + string(p) + " has no Flags"})
			}
		}
	}
	g.b.mu.Lock()
	g.b.app = &registration{sender: string(sender), path: path, objects: objects}
	g.b.mu.Unlock()
	return nil
}

func (g gattManager) UnregisterApplication(sender dbus.Sender, path dbus.ObjectPath) *dbus.Error {
	g.b.mu.Lock()
	defer g.b.mu.Unlock()
	if g.b.app == nil || g.b.app.path != path || g.b.app.sender != string(sender) {
		return dbus.NewError("org.bluez.Error.DoesNotExist", []any{"Does Not Exist"})
	}
	g.b.app = nil
	return nil
}

type advManager struct{ b *BlueZ }

func (a advManager) RegisterAdvertisement(sender dbus.Sender, path dbus.ObjectPath, _ map[string]dbus.Variant) *dbus.Error {
	a.b.mu.Lock()
	conn, powered := a.b.conn, a.b.powered
	a.b.mu.Unlock()
	if !powered {
		return dbus.NewError("org.bluez.Error.NotReady", []any{"Not Ready"})
	}
	var props map[string]dbus.Variant
	if err := conn.Object(string(sender), path).Call(iProps+".GetAll", 0, "org.bluez.LEAdvertisement1").Store(&props); err != nil {
		return dbus.NewError("org.bluez.Error.Failed", []any{err.Error()})
	}
	a.b.mu.Lock()
	a.b.adv = &registration{sender: string(sender), path: path, objects: map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		path: {"org.bluez.LEAdvertisement1": props}}}
	a.b.mu.Unlock()
	return nil
}

func (a advManager) UnregisterAdvertisement(sender dbus.Sender, path dbus.ObjectPath) *dbus.Error {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	if a.b.adv == nil || a.b.adv.path != path || a.b.adv.sender != string(sender) {
		return dbus.NewError("org.bluez.Error.DoesNotExist", []any{"Does Not Exist"})
	}
	a.b.adv = nil
	return nil
}

// Advertised returns what the jig advertises, or nil.
func (b *BlueZ) Advertised() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.adv == nil {
		return nil
	}
	out := map[string]any{}
	for k, v := range b.adv.objects[b.adv.path]["org.bluez.LEAdvertisement1"] {
		out[k] = v.Value()
	}
	return out
}

// Registered lists the services and characteristics of the jig's application, as "service/characteristic flags".
func (b *BlueZ) Registered() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.app == nil {
		return nil
	}
	var out []string
	for _, ifaces := range b.app.objects {
		if c, ok := ifaces[iChar]; ok {
			service := b.app.objects[c["Service"].Value().(dbus.ObjectPath)][iService]["UUID"].Value().(string)
			out = append(out, service+"/"+c["UUID"].Value().(string)+" "+strings.Join(c["Flags"].Value().([]string), ","))
		}
	}
	slices.Sort(out)
	return out
}

func (b *BlueZ) charPath(uuid string) (string, dbus.ObjectPath, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.app == nil {
		return "", "", fmt.Errorf("no application is registered")
	}
	for p, ifaces := range b.app.objects {
		if c, ok := ifaces[iChar]; ok && strings.EqualFold(c["UUID"].Value().(string), uuid) {
			return b.app.sender, p, nil
		}
	}
	return "", "", fmt.Errorf("the application has no characteristic %s", uuid)
}

// Central is the board connecting to the jig as a device.
func (b *BlueZ) Central(address string) dbus.ObjectPath {
	path := DevicePath(address)
	b.add(path, map[string]map[string]dbus.Variant{iDevice: {"Address": dbus.MakeVariant(address), "Connected": dbus.MakeVariant(true),
		"Adapter": dbus.MakeVariant(adapterPath)}})
	_ = b.conn.Export(device{b, path}, path, iDevice)
	return path
}

// Gone is the board disconnecting, in either role.
func (b *BlueZ) Gone(address string) {
	path := DevicePath(address)
	b.dropGATT(path)
	b.set(path, iDevice, "ServicesResolved", false)
	b.set(path, iDevice, "Connected", false)
}

func (b *BlueZ) call(address, uuid, method string, args ...any) *dbus.Call {
	sender, path, err := b.charPath(uuid)
	if err != nil {
		return &dbus.Call{Err: err}
	}
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if address != "" {
		for i, a := range args {
			if opts, ok := a.(map[string]dbus.Variant); ok {
				opts["device"] = dbus.MakeVariant(DevicePath(address))
				args[i] = opts
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return conn.Object(sender, path).CallWithContext(ctx, iChar+"."+method, 0, args...)
}

// Read is the board reading a characteristic of the jig.
func (b *BlueZ) Read(address, uuid string, offset uint16) ([]byte, error) {
	var v []byte
	err := b.call(address, uuid, "ReadValue", map[string]dbus.Variant{"offset": dbus.MakeVariant(offset)}).Store(&v)
	return v, err
}

// Write is the board writing a characteristic of the jig.
func (b *BlueZ) Write(address, uuid string, value []byte, withResponse bool) error {
	typ := "request"
	if !withResponse {
		typ = "command"
	}
	return b.call(address, uuid, "WriteValue", value, map[string]dbus.Variant{"type": dbus.MakeVariant(typ), "offset": dbus.MakeVariant(uint16(0))}).Err
}

// Command is the board writing without response, and not waiting until the jig has handled it.
func (b *BlueZ) Command(address, uuid string, value []byte) error {
	return b.send(uuid, value, map[string]dbus.Variant{
		"type": dbus.MakeVariant("command"), "offset": dbus.MakeVariant(uint16(0)), "device": dbus.MakeVariant(DevicePath(address))})
}

// Malformed is a write whose arguments the jig's D-Bus library refuses.
func (b *BlueZ) Malformed(uuid string) error { return b.send(uuid, "no bytes") }

func (b *BlueZ) send(uuid string, args ...any) error {
	sender, path, err := b.charPath(uuid)
	if err != nil {
		return err
	}
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	return conn.Object(sender, path).Go(iChar+".WriteValue", dbus.FlagNoReplyExpected, nil, args...).Err
}

// Subscribe is the board subscribing to a characteristic of the jig, or unsubscribing.
func (b *BlueZ) Subscribe(uuid string, on bool) error {
	if on {
		return b.call("", uuid, "StartNotify").Err
	}
	return b.call("", uuid, "StopNotify").Err
}

// Received returns the notifications received so far.
func (b *BlueZ) Received() []Notification {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.received)
}

// ---- the jig as a client ----

// Add makes a peripheral advertise. Adding one with the same address again replaces its services, as flashing
// other firmware does.
func (b *BlueZ) Add(p Peripheral) {
	b.mu.Lock()
	b.peripherals[strings.ToUpper(p.Address)] = &p
	b.mu.Unlock()
}

// Remove makes a peripheral stop advertising.
func (b *BlueZ) Remove(address string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.peripherals, strings.ToUpper(address))
}

type adapter struct{ b *BlueZ }

func (a adapter) SetDiscoveryFilter(map[string]dbus.Variant) *dbus.Error { return nil }

func (a adapter) StartDiscovery() *dbus.Error {
	a.b.mu.Lock()
	delay := a.b.scanDelay
	a.b.mu.Unlock()
	time.Sleep(delay)
	a.b.mu.Lock()
	if a.b.scanError != "" {
		defer a.b.mu.Unlock()
		return dbus.NewError(a.b.scanError, []any{"refused by the fake"})
	}
	if !a.b.powered {
		a.b.mu.Unlock()
		return dbus.NewError("org.bluez.Error.NotReady", []any{"Resource Not Ready"})
	}
	a.b.discovering = true
	var found []*Peripheral
	for _, p := range a.b.peripherals {
		if a.b.objects[DevicePath(p.Address)] == nil {
			found = append(found, p)
		}
	}
	a.b.mu.Unlock()
	a.b.set(adapterPath, iAdapter, "Discovering", true)
	for _, p := range found {
		var uuids []string
		for _, s := range p.Services {
			uuids = append(uuids, s.UUID)
		}
		path := DevicePath(p.Address)
		a.b.add(path, map[string]map[string]dbus.Variant{iDevice: {"Address": dbus.MakeVariant(strings.ToUpper(p.Address)),
			"Name": dbus.MakeVariant(p.Name), "RSSI": dbus.MakeVariant(p.RSSI), "UUIDs": dbus.MakeVariant(uuids),
			"Connected": dbus.MakeVariant(false), "ServicesResolved": dbus.MakeVariant(false), "Adapter": dbus.MakeVariant(adapterPath)}})
		_ = a.b.conn.Export(device{a.b, path}, path, iDevice)
	}
	return nil
}

func (a adapter) StopDiscovery() *dbus.Error {
	a.b.mu.Lock()
	on := a.b.discovering
	a.b.discovering = false
	a.b.mu.Unlock()
	if !on {
		return dbus.NewError("org.bluez.Error.Failed", []any{"No discovery started"})
	}
	a.b.set(adapterPath, iAdapter, "Discovering", false)
	return nil
}

func (a adapter) RemoveDevice(path dbus.ObjectPath) *dbus.Error {
	a.b.mu.Lock()
	_, ok := a.b.objects[path]
	a.b.mu.Unlock()
	if !ok {
		return dbus.NewError("org.bluez.Error.DoesNotExist", []any{"Does Not Exist"})
	}
	a.b.dropGATT(path)
	a.b.remove(path)
	a.b.mu.Lock()
	delete(a.b.cache, path)
	a.b.mu.Unlock()
	return nil
}

type device struct {
	b    *BlueZ
	path dbus.ObjectPath
}

func (d device) Connect() *dbus.Error {
	address, _ := d.b.get(d.path, iDevice, "Address").(string)
	d.b.mu.Lock()
	p := d.b.peripherals[strings.ToUpper(address)]
	link := Holds
	d.b.connects++
	d.b.calls = append(d.b.calls, Call{"Connect", time.Now()})
	if len(d.b.links) > 0 {
		link, d.b.links = d.b.links[0], d.b.links[1:]
	}
	d.b.mu.Unlock()
	if p == nil {
		return dbus.NewError("org.bluez.Error.Failed", []any{"le-connection-abort-by-local"})
	}
	if c, _ := d.b.get(d.path, iDevice, "Connected").(bool); c {
		return dbus.NewError("org.bluez.Error.AlreadyConnected", []any{"Already Connected"})
	}
	if link == Refused {
		return dbus.NewError("org.bluez.Error.NotReady", []any{"Resource Not Ready"})
	}
	if link == Blocks {
		end := make(chan struct{})
		d.b.mu.Lock()
		d.b.ends[d.path] = end
		stopped := d.b.stopped
		d.b.mu.Unlock()
		select {
		case <-end:
		case <-stopped:
		}
		return dbus.NewError("org.bluez.Error.Failed", []any{"le-connection-abort-by-local"})
	}
	d.b.set(d.path, iDevice, "Connected", true)
	switch link {
	case Drops:
		d.b.set(d.path, iDevice, "Connected", false)
		return dbus.NewError("org.bluez.Error.Failed", []any{"le-connection-abort-by-local"})
	case Hangs:
		return nil
	}
	// Like BlueZ, the fake keeps the services of a device it has seen until the device is removed.
	d.b.mu.Lock()
	services, cached := d.b.cache[d.path]
	if !cached {
		services = p.Services
		d.b.cache[d.path] = services
	}
	d.b.mu.Unlock()
	for i, s := range services {
		sp := d.path + dbus.ObjectPath(fmt.Sprintf("/service%04x", i+1))
		d.b.add(sp, map[string]map[string]dbus.Variant{iService: {"UUID": dbus.MakeVariant(s.UUID), "Primary": dbus.MakeVariant(true),
			"Device": dbus.MakeVariant(d.path)}})
		for j, c := range s.Characteristics {
			cp := sp + dbus.ObjectPath(fmt.Sprintf("/char%04x", j+1))
			c.path = cp
			d.b.add(cp, map[string]map[string]dbus.Variant{iChar: {"UUID": dbus.MakeVariant(c.UUID), "Service": dbus.MakeVariant(sp),
				"Flags": dbus.MakeVariant(c.Flags), "Value": dbus.MakeVariant([]byte{}), "Notifying": dbus.MakeVariant(false)}})
			_ = d.b.conn.Export(remoteChar{d.b, c, address}, cp, iChar)
		}
	}
	d.b.set(d.path, iDevice, "ServicesResolved", true)
	switch link {
	case DropsLate:
		d.b.set(d.path, iDevice, "Connected", false)
	case DropsListing:
		d.b.mu.Lock()
		d.b.loseListing = d.path
		d.b.mu.Unlock()
	}
	return nil
}

func (d device) Disconnect() *dbus.Error {
	d.b.mu.Lock()
	d.b.calls = append(d.b.calls, Call{"Disconnect", time.Now()})
	slow, end := d.b.slow, d.b.ends[d.path]
	delete(d.b.ends, d.path)
	d.b.mu.Unlock()
	if end != nil {
		time.Sleep(slow)
		close(end)
		return nil
	}
	if c, _ := d.b.get(d.path, iDevice, "Connected").(bool); !c {
		return dbus.NewError("org.bluez.Error.NotConnected", []any{"Not Connected"})
	}
	time.Sleep(slow)
	d.b.dropGATT(d.path)
	d.b.set(d.path, iDevice, "ServicesResolved", false)
	d.b.set(d.path, iDevice, "Connected", false)
	return nil
}

// dropGATT removes the GATT objects under a device, as BlueZ does when it disconnects.
func (b *BlueZ) dropGATT(path dbus.ObjectPath) {
	b.mu.Lock()
	var under []dbus.ObjectPath
	for p := range b.objects {
		if strings.HasPrefix(string(p), string(path)+"/") {
			under = append(under, p)
		}
	}
	b.mu.Unlock()
	slices.Sort(under)
	for _, p := range slices.Backward(under) {
		b.remove(p)
	}
}

type remoteChar struct {
	b       *BlueZ
	c       *Char
	address string
}

func (r remoteChar) connected() *dbus.Error {
	if c, _ := r.b.get(DevicePath(r.address), iDevice, "Connected").(bool); !c {
		return dbus.NewError("org.bluez.Error.Failed", []any{"Not connected"})
	}
	return nil
}

func (r remoteChar) ReadValue(map[string]dbus.Variant) ([]byte, *dbus.Error) {
	if err := r.connected(); err != nil {
		return nil, err
	}
	if !slices.Contains(r.c.Flags, "read") {
		return nil, dbus.NewError("org.bluez.Error.NotPermitted", []any{"Read not permitted"})
	}
	r.b.mu.Lock()
	v := slices.Clone(r.c.Value)
	r.b.mu.Unlock()
	// As BlueZ does: the value read is stored in the Value property, which changes before the reply is sent.
	r.b.set(r.c.path, iChar, "Value", v)
	return v, nil
}

func (r remoteChar) WriteValue(v []byte, opts map[string]dbus.Variant) *dbus.Error {
	if err := r.connected(); err != nil {
		return err
	}
	typ, _ := opts["type"].Value().(string)
	need := "write"
	if typ == "command" {
		need = "write-without-response"
	}
	if !slices.Contains(r.c.Flags, need) {
		return dbus.NewError("org.bluez.Error.NotPermitted", []any{"Write not permitted"})
	}
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	r.c.Written = append(r.c.Written, slices.Clone(v))
	r.c.Value = slices.Clone(v)
	return nil
}

func (r remoteChar) StartNotify() *dbus.Error {
	if err := r.connected(); err != nil {
		return err
	}
	if !slices.Contains(r.c.Flags, "notify") && !slices.Contains(r.c.Flags, "indicate") {
		return dbus.NewError("org.bluez.Error.NotSupported", []any{"Operation is not supported"})
	}
	r.b.mu.Lock()
	r.c.notifying = true
	r.b.mu.Unlock()
	r.b.set(r.c.path, iChar, "Notifying", true)
	if r.c.OnSubscribe != nil {
		r.b.set(r.c.path, iChar, "Value", r.c.OnSubscribe)
	}
	return nil
}

func (r remoteChar) StopNotify() *dbus.Error {
	r.b.mu.Lock()
	r.c.notifying = false
	r.b.mu.Unlock()
	r.b.set(r.c.path, iChar, "Notifying", false)
	return nil
}

// Notify is a peripheral sending a notification. It reports whether the jig had subscribed.
func (b *BlueZ) Notify(address, uuid string, value []byte) bool {
	b.mu.Lock()
	p := b.peripherals[strings.ToUpper(address)]
	var c *Char
	if p != nil {
		for _, s := range p.Services {
			for _, ch := range s.Characteristics {
				if strings.EqualFold(ch.UUID, uuid) {
					c = ch
				}
			}
		}
	}
	on := c != nil && c.notifying
	b.mu.Unlock()
	if on {
		b.set(c.path, iChar, "Value", value)
	}
	return on
}

// Written returns what the jig wrote to a peripheral's characteristic.
func (b *BlueZ) Written(address, uuid string) [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.peripherals[strings.ToUpper(address)]; p != nil {
		for _, s := range p.Services {
			for _, c := range s.Characteristics {
				if strings.EqualFold(c.UUID, uuid) {
					return slices.Clone(c.Written)
				}
			}
		}
	}
	return nil
}

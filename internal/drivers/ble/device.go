package ble

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"

	"github.com/jescarri/electro-bench/internal/core"
)

const (
	appPath    = dbus.ObjectPath("/org/electrobench/jig/gatt")
	advertPath = dbus.ObjectPath("/org/electrobench/jig/advertisement")
)

// device is the jig as a Bluetooth LE device: a GATT application and an advertisement registered with BlueZ.
type device struct {
	conn    *dbus.Conn
	profile Profile
	chars   map[string]*char // by UUID
	objects managed
	paths   []dbus.ObjectPath

	mu         sync.Mutex
	stopScript context.CancelFunc
	scriptDone chan struct{}
}

// char is a characteristic that the jig serves.
type char struct {
	d       *Driver
	conn    *dbus.Conn
	uuid    string
	service string
	path    dbus.ObjectPath
	flags   []string

	mu         sync.Mutex
	value      []byte
	subscribed bool
}

func (c *char) can(flags ...string) bool {
	return slices.ContainsFunc(flags, func(f string) bool { return slices.Contains(c.flags, f) })
}

// gattChar has the methods BlueZ calls when the board uses a characteristic. Each call is on the timeline.
type gattChar struct{ c *char }

func optOffset(opts map[string]dbus.Variant) int {
	o, _ := opts["offset"].Value().(uint16)
	return int(o)
}

func optDevice(opts map[string]dbus.Variant) string {
	p, _ := opts["device"].Value().(dbus.ObjectPath)
	return address(p)
}

// requests are the methods of gattChar that BlueZ calls for the board. Each takes its turn.
var requests = []string{"ReadValue", "WriteValue", "StartNotify", "StopNotify", "Confirm"}

func (g gattChar) ReadValue(m dbus.Message, opts map[string]dbus.Variant) ([]byte, *dbus.Error) {
	defer g.c.d.turns.begin(&m)()
	c := g.c
	if !c.can("read") {
		return nil, dbus.NewError("org.bluez.Error.NotPermitted", []any{"Read not permitted"})
	}
	c.mu.Lock()
	v := slices.Clone(c.value)
	c.mu.Unlock()
	offset := optOffset(opts)
	if offset > len(v) {
		return nil, dbus.NewError("org.bluez.Error.InvalidOffset", []any{"Invalid offset"})
	}
	v = v[offset:]
	data := map[string]any{"characteristic": c.uuid, "service": c.service, "device": optDevice(opts)}
	if offset > 0 {
		data["offset"] = offset
	}
	c.d.event("read", shown(v, data))
	return v, nil
}

func (g gattChar) WriteValue(m dbus.Message, v []byte, opts map[string]dbus.Variant) *dbus.Error {
	defer g.c.d.turns.begin(&m)()
	c := g.c
	typ, _ := opts["type"].Value().(string)
	if !c.can("write", "write-without-response") {
		return dbus.NewError("org.bluez.Error.NotPermitted", []any{"Write not permitted"})
	}
	offset := optOffset(opts)
	c.mu.Lock()
	if offset > len(c.value) || offset+len(v) > maxValue {
		c.mu.Unlock()
		return dbus.NewError("org.bluez.Error.InvalidOffset", []any{"Invalid offset"})
	}
	c.value = append(c.value[:offset:offset], v...)
	c.mu.Unlock()
	data := map[string]any{"characteristic": c.uuid, "service": c.service, "device": optDevice(opts), "with_response": typ != "command"}
	if offset > 0 {
		data["offset"] = offset
	}
	c.d.event("write", shown(v, data))
	return nil
}

func (g gattChar) StartNotify(m dbus.Message) *dbus.Error {
	defer g.c.d.turns.begin(&m)()
	c := g.c
	if !c.can("notify", "indicate") {
		return dbus.NewError("org.bluez.Error.NotSupported", []any{"Operation is not supported"})
	}
	c.mu.Lock()
	c.subscribed = true
	c.mu.Unlock()
	c.d.event("subscribed", map[string]any{"characteristic": c.uuid, "service": c.service})
	return nil
}

func (g gattChar) StopNotify(m dbus.Message) *dbus.Error {
	defer g.c.d.turns.begin(&m)()
	c := g.c
	c.mu.Lock()
	was := c.subscribed
	c.subscribed = false
	c.mu.Unlock()
	if was {
		c.d.event("unsubscribed", map[string]any{"characteristic": c.uuid, "service": c.service})
	}
	return nil
}

// Confirm is BlueZ telling that the board confirmed an indication.
func (g gattChar) Confirm(m dbus.Message) *dbus.Error {
	defer g.c.d.turns.begin(&m)()
	g.c.d.event("confirmed", map[string]any{"characteristic": g.c.uuid, "service": g.c.service})
	return nil
}

// notify sends the value to the subscribed board. It reports false when nobody subscribed.
func (c *char) notify() (bool, error) {
	c.mu.Lock()
	v, on := slices.Clone(c.value), c.subscribed
	c.mu.Unlock()
	if !on {
		return false, nil
	}
	if err := c.conn.Emit(c.path, iProps+".PropertiesChanged", iChar, map[string]dbus.Variant{"Value": dbus.MakeVariant(v)}, []string{}); err != nil {
		return false, core.Fail("ble_failed", "The notification did not reach BlueZ: %v", err)
	}
	return true, nil
}

// props serves org.freedesktop.DBus.Properties for an object of the jig. Values are read through get, so a
// characteristic's value is current.
type props struct {
	get func(iface string) map[string]dbus.Variant
}

func (p props) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	if v, ok := p.get(iface)[name]; ok {
		return v, nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{"No such property " + name})
}

func (p props) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	m := p.get(iface)
	if m == nil {
		return nil, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{"No such interface " + iface})
	}
	return m, nil
}

func (p props) Set(_, name string, _ dbus.Variant) *dbus.Error {
	return dbus.NewError("org.freedesktop.DBus.Error.PropertyReadOnly", []any{name})
}

type objectManager struct{ objects func() managed }

func (o objectManager) GetManagedObjects() (managed, *dbus.Error) { return o.objects(), nil }

type advert struct{ d *Driver }

// Release is BlueZ dropping the advertisement by itself.
func (a advert) Release() *dbus.Error {
	a.d.event("advertising_released", nil)
	return nil
}

func introspection(path dbus.ObjectPath, ifaces map[string]map[string]dbus.Variant, methods map[string][]introspect.Method) string {
	n := &introspect.Node{Name: string(path), Interfaces: []introspect.Interface{introspect.IntrospectData,
		{Name: iProps, Methods: introspect.Methods(props{})}}}
	for name := range ifaces {
		n.Interfaces = append(n.Interfaces, introspect.Interface{Name: name, Methods: methods[name]})
	}
	return string(introspect.NewIntrospectable(n))
}

// build makes the D-Bus objects of a profile.
func (d *Driver) build(conn *dbus.Conn, p Profile) *device {
	dev := &device{conn: conn, profile: p, chars: map[string]*char{}, objects: managed{}}
	for i, s := range p.Services {
		sp := appPath + dbus.ObjectPath(fmt.Sprintf("/service%d", i))
		dev.objects[sp] = map[string]map[string]dbus.Variant{iService: {"UUID": dbus.MakeVariant(s.UUID), "Primary": dbus.MakeVariant(true)}}
		for j, ch := range s.Characteristics {
			v, _ := value("", ch.Value, ch.ValueHex) // checked with the profile
			c := &char{d: d, conn: conn, uuid: ch.UUID, service: s.UUID, path: sp + dbus.ObjectPath(fmt.Sprintf("/char%d", j)),
				flags: ch.Flags, value: v}
			dev.chars[c.uuid] = c
			dev.objects[c.path] = map[string]map[string]dbus.Variant{iChar: {"UUID": dbus.MakeVariant(c.uuid),
				"Service": dbus.MakeVariant(sp), "Flags": dbus.MakeVariant(c.flags)}}
		}
	}
	return dev
}

// export puts the device's objects on the bus.
func (dev *device) export(d *Driver) error {
	conn := dev.conn
	add := func(v any, path dbus.ObjectPath, iface string) error {
		if !slices.Contains(dev.paths, path) {
			dev.paths = append(dev.paths, path)
		}
		return conn.Export(v, path, iface)
	}
	charMethods := introspect.Methods(gattChar{})
	for path, ifaces := range dev.objects {
		path, ifaces := path, ifaces
		get := func(iface string) map[string]dbus.Variant {
			m, ok := ifaces[iface]
			if !ok {
				return nil
			}
			out := map[string]dbus.Variant{}
			for k, v := range m {
				out[k] = v
			}
			if iface == iChar {
				for _, c := range dev.chars {
					if c.path == path {
						c.mu.Lock()
						out["Value"] = dbus.MakeVariant(slices.Clone(c.value))
						c.mu.Unlock()
					}
				}
			}
			return out
		}
		if err := add(props{get}, path, iProps); err != nil {
			return err
		}
		if err := add(introspection(path, ifaces, map[string][]introspect.Method{iChar: charMethods}), path, "org.freedesktop.DBus.Introspectable"); err != nil {
			return err
		}
	}
	for _, c := range dev.chars {
		if err := add(gattChar{c}, c.path, iChar); err != nil {
			return err
		}
	}
	if err := add(objectManager{dev.managed}, appPath, iObjects); err != nil {
		return err
	}
	if err := add(introspect.NewIntrospectable(&introspect.Node{Name: string(appPath), Interfaces: []introspect.Interface{
		introspect.IntrospectData, {Name: iObjects, Methods: introspect.Methods(objectManager{})}}}), appPath,
		"org.freedesktop.DBus.Introspectable"); err != nil {
		return err
	}
	ad := dev.advertisement()
	if err := add(props{func(iface string) map[string]dbus.Variant {
		if iface != iAdvert {
			return nil
		}
		return ad
	}}, advertPath, iProps); err != nil {
		return err
	}
	if err := add(advert{d}, advertPath, iAdvert); err != nil {
		return err
	}
	return add(introspection(advertPath, map[string]map[string]dbus.Variant{iAdvert: ad},
		map[string][]introspect.Method{iAdvert: introspect.Methods(advert{})}), advertPath, "org.freedesktop.DBus.Introspectable")
}

func (dev *device) managed() managed {
	out := managed{}
	for path, ifaces := range dev.objects {
		out[path] = map[string]map[string]dbus.Variant{}
		for iface, m := range ifaces {
			out[path][iface] = m
		}
	}
	return out
}

func (dev *device) advertisement() map[string]dbus.Variant {
	uuids := dev.profile.Advertise
	if uuids == nil {
		uuids = []string{}
	}
	return map[string]dbus.Variant{"Type": dbus.MakeVariant("peripheral"), "LocalName": dbus.MakeVariant(dev.profile.Name),
		"ServiceUUIDs": dbus.MakeVariant(uuids), "Discoverable": dbus.MakeVariant(true)}
}

func (dev *device) unexport() {
	for _, p := range dev.paths {
		for _, iface := range []string{iProps, iChar, iObjects, iAdvert, "org.freedesktop.DBus.Introspectable"} {
			_ = dev.conn.Export(nil, p, iface)
		}
	}
}

func (d *Driver) runningDevice() (*device, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.device == nil {
		return nil, core.Refuse("ble_device_stopped", false, "The jig is no Bluetooth LE device now; start one with ble.device-start.")
	}
	return d.device, nil
}

func (dev *device) char(uuid string) (*char, error) {
	u, ok := UUID(uuid)
	if !ok {
		return nil, core.BadInput("characteristic: %q is not a 16-bit or 128-bit UUID", uuid)
	}
	c := dev.chars[u]
	if c == nil {
		return nil, core.NotFound("ble_no_characteristic", "The profile has no characteristic %s.", u)
	}
	return c, nil
}

// stopDevice ends the device role, if it runs. Called with change held.
func (d *Driver) stopDevice(why string) {
	d.mu.Lock()
	dev := d.device
	d.device = nil
	d.mu.Unlock()
	if dev == nil {
		return
	}
	defer d.settleRadio()
	dev.endScript(d, "device_stopped")
	_ = call(dev.conn, d.adapterPath(), "org.bluez.LEAdvertisingManager1.UnregisterAdvertisement", advertPath).Err
	_ = call(dev.conn, d.adapterPath(), "org.bluez.GattManager1.UnregisterApplication", appPath).Err
	dev.unexport()
	d.turns.clear()
	d.event("device_stopped", map[string]any{"why": why})
}

type deviceStartIn struct {
	Profile Profile `json:"profile" jsonschema:"the device to become. With the CLI, keep it in a JSON file: --profile @profile.json"`
}

type deviceStartOut struct {
	Name      string   `json:"name"`
	Address   string   `json:"address" jsonschema:"the jig's Bluetooth address"`
	Advertise []string `json:"advertise,omitempty"`
	Services  []string `json:"services"`
}

func (d *Driver) deviceStart(_ context.Context, _ *core.Call, in deviceStartIn) (deviceStartOut, error) {
	p := in.Profile
	if err := p.check(); err != nil {
		return deviceStartOut{}, err
	}
	if err := d.onChip(); err != nil {
		return deviceStartOut{}, err
	}
	d.change.Lock()
	defer d.change.Unlock()
	if _, err := d.runningDevice(); err == nil {
		return deviceStartOut{}, core.Refuse("ble_device_running", false, "The jig is a Bluetooth LE device already; stop it first with ble.device-stop.")
	}
	done, err := d.useRadio("device")
	if err != nil {
		return deviceStartOut{}, err
	}
	defer done()
	conn, err := d.ready()
	if err != nil {
		return deviceStartOut{}, err
	}
	dev := d.build(conn, p)
	if err := dev.export(d); err != nil {
		dev.unexport()
		return deviceStartOut{}, core.Fail("ble_failed", "The jig cannot offer its services on D-Bus: %v", err)
	}
	if err := call(conn, d.adapterPath(), "org.bluez.GattManager1.RegisterApplication", appPath, map[string]dbus.Variant{}).Err; err != nil {
		dev.unexport()
		return deviceStartOut{}, bluezError(err)
	}
	if err := call(conn, d.adapterPath(), "org.bluez.LEAdvertisingManager1.RegisterAdvertisement", advertPath, map[string]dbus.Variant{}).Err; err != nil {
		_ = call(conn, d.adapterPath(), "org.bluez.GattManager1.UnregisterApplication", appPath).Err
		dev.unexport()
		return deviceStartOut{}, bluezError(err)
	}
	d.mu.Lock()
	d.device = dev
	d.mu.Unlock()
	out := deviceStartOut{Name: p.Name, Address: d.adapterAddress(conn), Advertise: p.Advertise}
	for _, s := range p.Services {
		out.Services = append(out.Services, s.UUID)
	}
	d.event("advertising", map[string]any{"name": p.Name, "address": out.Address, "advertise": p.Advertise, "services": out.Services})
	return out, nil
}

func (d *Driver) adapterAddress(conn *dbus.Conn) string {
	var v dbus.Variant
	if call(conn, d.adapterPath(), iProps+".Get", iAdapter, "Address").Store(&v) != nil {
		return ""
	}
	s, _ := v.Value().(string)
	return s
}

type stopped struct {
	Stopped bool `json:"stopped" jsonschema:"false when it did not run"`
}

func (d *Driver) deviceStop(context.Context, *core.Call, struct{}) (stopped, error) {
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	dev := d.device
	d.mu.Unlock()
	if dev == nil {
		return stopped{}, nil
	}
	d.stopDevice("requested")
	d.disconnectCentrals(dev.conn)
	return stopped{true}, nil
}

// disconnectCentrals ends the connections that the jig did not make as a client: the board's, to the jig as a device.
func (d *Driver) disconnectCentrals(conn *dbus.Conn) {
	d.mu.Lock()
	var paths []dbus.ObjectPath
	for p := range d.connected {
		if d.client == nil || !d.client.has(p) {
			paths = append(paths, p)
		}
	}
	d.mu.Unlock()
	for _, p := range paths {
		_ = call(conn, p, iDevice+".Disconnect").Err
	}
}

type valueIn struct {
	Characteristic string `json:"characteristic" jsonschema:"UUID of a characteristic of the profile"`
	Value          string `json:"value,omitempty" jsonschema:"new value, as text"`
	ValueHex       string `json:"value_hex,omitempty" jsonschema:"new value, as hex bytes, instead of value"`
}

type setOut struct {
	Characteristic string `json:"characteristic"`
	Value
}

func (d *Driver) deviceSet(_ context.Context, _ *core.Call, in valueIn) (setOut, error) {
	v, err := value("value", in.Value, in.ValueHex)
	if err != nil {
		return setOut{}, err
	}
	dev, err := d.runningDevice()
	if err != nil {
		return setOut{}, err
	}
	c, err := dev.char(in.Characteristic)
	if err != nil {
		return setOut{}, err
	}
	c.mu.Lock()
	c.value = v
	c.mu.Unlock()
	return setOut{c.uuid, valueOf(v)}, nil
}

type notifyIn struct {
	Characteristic string `json:"characteristic" jsonschema:"UUID of a characteristic with notify or indicate"`
	Value          string `json:"value,omitempty" jsonschema:"value to set and send, as text; default the current value"`
	ValueHex       string `json:"value_hex,omitempty" jsonschema:"value to set and send, as hex bytes, instead of value"`
}

type notifyOut struct {
	Characteristic string `json:"characteristic"`
	Sent           bool   `json:"sent" jsonschema:"false when the board had not subscribed, so nothing was sent"`
	Reason         string `json:"reason,omitempty" enum:"no_subscriber"`
	Value
}

func (d *Driver) notifyChar(c *char, set []byte, step int) (notifyOut, error) {
	if set != nil {
		c.mu.Lock()
		c.value = set
		c.mu.Unlock()
	}
	sent, err := c.notify()
	if err != nil {
		return notifyOut{}, err
	}
	c.mu.Lock()
	v := slices.Clone(c.value)
	c.mu.Unlock()
	out := notifyOut{Characteristic: c.uuid, Sent: sent, Value: valueOf(v)}
	data := shown(v, map[string]any{"characteristic": c.uuid, "service": c.service, "sent": sent})
	if !sent {
		out.Reason, data["reason"] = "no_subscriber", "no_subscriber"
	}
	if step >= 0 {
		data["script_step"] = step
	}
	d.event("notified", data)
	return out, nil
}

func (d *Driver) deviceNotify(_ context.Context, _ *core.Call, in notifyIn) (notifyOut, error) {
	var set []byte
	if in.Value != "" || in.ValueHex != "" {
		var err error
		if set, err = value("value", in.Value, in.ValueHex); err != nil {
			return notifyOut{}, err
		}
	}
	dev, err := d.runningDevice()
	if err != nil {
		return notifyOut{}, err
	}
	c, err := dev.char(in.Characteristic)
	if err != nil {
		return notifyOut{}, err
	}
	if !c.can("notify", "indicate") {
		return notifyOut{}, core.BadInput("characteristic %s has neither notify nor indicate in its flags.", c.uuid)
	}
	return d.notifyChar(c, set, -1)
}

type step struct {
	AtMS           int    `json:"at_ms" jsonschema:"when to send, in milliseconds from the start of the script, not before the step before"`
	Characteristic string `json:"characteristic" jsonschema:"UUID of a characteristic with notify or indicate"`
	Value          string `json:"value,omitempty" jsonschema:"value to set and send, as text; default the current value"`
	ValueHex       string `json:"value_hex,omitempty" jsonschema:"instead of value, as hex bytes"`
}

type scriptIn struct {
	Steps []step `json:"steps" jsonschema:"1 to 1000 steps, run in the background. Each sent notification is on the timeline. A new script replaces a running one"`
}

type scriptOut struct {
	Steps    int `json:"steps"`
	EndsInMS int `json:"ends_in_ms"`
}

type planned struct {
	at    time.Duration
	c     *char
	value []byte
}

func (d *Driver) deviceScript(_ context.Context, _ *core.Call, in scriptIn) (scriptOut, error) {
	if len(in.Steps) == 0 || len(in.Steps) > 1000 {
		return scriptOut{}, core.BadInput("steps: give 1 to 1000 steps.")
	}
	dev, err := d.runningDevice()
	if err != nil {
		return scriptOut{}, err
	}
	var plan []planned
	last := 0
	for i, s := range in.Steps {
		field := fmt.Sprintf("steps[%d]", i)
		if s.AtMS < last || s.AtMS > 3600000 {
			return scriptOut{}, core.BadInput("%s.at_ms: %d; give 0 to 3600000, not before the step before.", field, s.AtMS).With("field", field+".at_ms")
		}
		last = s.AtMS
		c, err := dev.char(s.Characteristic)
		if err != nil {
			return scriptOut{}, err
		}
		if !c.can("notify", "indicate") {
			return scriptOut{}, core.BadInput("%s: characteristic %s has neither notify nor indicate in its flags.", field, c.uuid)
		}
		var v []byte
		if s.Value != "" || s.ValueHex != "" {
			if v, err = value(field+".value", s.Value, s.ValueHex); err != nil {
				return scriptOut{}, err
			}
		}
		plan = append(plan, planned{time.Duration(s.AtMS) * time.Millisecond, c, v})
	}
	dev.endScript(d, "replaced")
	ctx, cancel := context.WithCancel(d.ctx)
	done := make(chan struct{})
	dev.mu.Lock()
	dev.stopScript, dev.scriptDone = cancel, done
	dev.mu.Unlock()
	d.event("script_started", map[string]any{"steps": len(plan), "ends_in_ms": last})
	go func() {
		defer close(done)
		begin := time.Now()
		for i, p := range plan {
			t := time.NewTimer(time.Until(begin.Add(p.at)))
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			if _, err := d.notifyChar(p.c, p.value, i); err != nil {
				d.event("script_failed", map[string]any{"step": i, "reason": err.Error()})
				return
			}
		}
		d.event("script_ended", map[string]any{"steps": len(plan)})
	}()
	return scriptOut{Steps: len(plan), EndsInMS: last}, nil
}

// endScript stops a running script and waits for it.
func (dev *device) endScript(d *Driver, why string) {
	dev.mu.Lock()
	stop, done := dev.stopScript, dev.scriptDone
	dev.stopScript, dev.scriptDone = nil, nil
	dev.mu.Unlock()
	if stop == nil {
		return
	}
	select {
	case <-done:
		stop()
		return
	default:
	}
	stop()
	<-done
	d.event("script_stopped", map[string]any{"why": why})
}

type charStatus struct {
	UUID       string   `json:"uuid"`
	Flags      []string `json:"flags"`
	Subscribed bool     `json:"subscribed"`
	Value
}

type serviceStatus struct {
	UUID            string       `json:"uuid"`
	Characteristics []charStatus `json:"characteristics"`
}

type deviceStatus struct {
	Running   bool            `json:"running" jsonschema:"whether the jig is a device and advertises"`
	Name      string          `json:"name,omitempty"`
	Advertise []string        `json:"advertise,omitempty"`
	Services  []serviceStatus `json:"services,omitempty"`
	Connected []string        `json:"connected,omitempty" jsonschema:"addresses connected to the jig's adapter, in either role"`
	Script    bool            `json:"script" jsonschema:"whether a script runs"`
}

func (d *Driver) deviceStatus(context.Context, *core.Call, struct{}) (deviceStatus, error) {
	d.mu.Lock()
	dev := d.device
	var connected []string
	for p := range d.connected {
		connected = append(connected, address(p))
	}
	d.mu.Unlock()
	slices.Sort(connected)
	out := deviceStatus{Connected: connected}
	if dev == nil {
		return out, nil
	}
	out.Running, out.Name, out.Advertise = true, dev.profile.Name, dev.profile.Advertise
	for _, s := range dev.profile.Services {
		ss := serviceStatus{UUID: s.UUID}
		for _, ch := range s.Characteristics {
			c := dev.chars[ch.UUID]
			c.mu.Lock()
			ss.Characteristics = append(ss.Characteristics, charStatus{UUID: c.uuid, Flags: c.flags, Subscribed: c.subscribed, Value: valueOf(c.value)})
			c.mu.Unlock()
		}
		out.Services = append(out.Services, ss)
	}
	dev.mu.Lock()
	out.Script = dev.stopScript != nil
	if out.Script {
		select {
		case <-dev.scriptDone:
			out.Script = false
		default:
		}
	}
	dev.mu.Unlock()
	return out, nil
}

func (d *Driver) deviceOps() []core.Operation {
	return []core.Operation{
		core.Op("ble.device-start", "Become the Bluetooth LE device that a profile describes, and advertise it. The board may connect, read, "+
			"write and subscribe; each of those is on the timeline. No pairing is asked for or accepted.", d.deviceStart, core.Hold),
		core.Op("ble.device-stop", "Stop being a device: stop advertising, remove the services and disconnect the board.", d.deviceStop, core.Hold),
		core.Op("ble.device-status", "Report the device's profile, the current values, subscriptions and connections.", d.deviceStatus),
		core.Op("ble.device-set", "Change the value that a characteristic returns when the board reads it.", d.deviceSet, core.Hold),
		core.Op("ble.device-notify", "Send a characteristic's value to the board as a notification or indication. Reports sent false when "+
			"the board has not subscribed.", d.deviceNotify, core.Hold),
		core.Op("ble.device-script", "Send notifications on a timed script, in the background.", d.deviceScript, core.Hold),
	}
}

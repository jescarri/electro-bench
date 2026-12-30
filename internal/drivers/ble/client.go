package ble

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/jescarri/electro-bench/internal/core"
)

// client is the jig as a Bluetooth LE client of the board: one connection, its subscriptions and the notifications
// that arrived.
type client struct {
	path dbus.ObjectPath

	mu         sync.Mutex
	connected  bool
	lostAt     *core.Time
	chars      map[dbus.ObjectPath]string // characteristic paths of the connection, by UUID
	subscribed []string
	notes      []note
	cursor     int           // where ble.wait starts by default
	wake       chan struct{} // closed when a notification arrives

	// BlueZ reports a read's value as a change of the characteristic's Value, as it does a notification, and sends that change
	// before the read's reply. Only reads of subscribed characteristics matter: other changes are dropped anyway. While such a
	// read runs, changes of its characteristic wait in early, with their arrival time. When it ends, the one change that equals
	// the value read is dropped as the read's own; the rest are notifications once no read of that characteristic runs. If the
	// read's change has not come yet, it is expected for a while in echoes, one for each read.
	reading map[dbus.ObjectPath]int
	early   map[dbus.ObjectPath][]arrived
	echoes  map[dbus.ObjectPath][]echo
}

type arrived struct {
	value []byte
	at    core.Time
}

type echo struct {
	value []byte
	until time.Time
}

// readEchoWait is how long the change a read causes is expected after its reply.
const readEchoWait = 2 * time.Second

type note struct {
	Seq            int       `json:"seq" jsonschema:"number of the notification in this connection, from 0"`
	Characteristic string    `json:"characteristic"`
	At             core.Time `json:"at"`
	Value
}

func (c *client) has(path dbus.ObjectPath) bool { return c.path == path }

func (c *client) lost(path dbus.ObjectPath, at core.Time) {
	if path != c.path {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.connected {
		c.connected, c.lostAt = false, &at
	}
}

// notified is a characteristic of the board sending a value.
func (d *Driver) notified(path dbus.ObjectPath, v []byte) {
	d.mu.Lock()
	c := d.client
	d.mu.Unlock()
	if c == nil || !strings.HasPrefix(string(path), string(c.path)+"/") {
		return
	}
	var events []map[string]any
	c.mu.Lock()
	uuid, known := c.chars[path]
	switch {
	case !known || !slices.Contains(c.subscribed, uuid):
		// A read, or a characteristic the jig did not subscribe to: no notification.
	case c.reading[path] > 0:
		c.early[path] = append(c.early[path], arrived{slices.Clone(v), d.core.Now()})
	case c.expects(path, v):
	default:
		events = append(events, d.notify(c, uuid, v, d.core.Now()))
	}
	c.mu.Unlock()
	d.events(events)
}

// readStart notes a read of path, if the characteristic is subscribed, and reports whether it did. Called with c.mu held.
func (c *client) readStart(path dbus.ObjectPath) bool {
	if !slices.Contains(c.subscribed, c.chars[path]) {
		return false
	}
	c.reading[path]++
	return true
}

// readDone ends a read of path noted by readStart, that returned v if ok: the read's own change is dropped, and once no read
// of path runs, the other changes that came meanwhile are notifications. Called with c.mu held; returns the events to send.
func (d *Driver) readDone(c *client, path dbus.ObjectPath, v []byte, ok bool) []map[string]any {
	c.reading[path]--
	held := c.early[path]
	if ok {
		if i := slices.IndexFunc(held, func(a arrived) bool { return bytes.Equal(a.value, v) }); i >= 0 {
			held = slices.Delete(held, i, i+1)
		} else {
			c.echoes[path] = append(c.echoes[path], echo{slices.Clone(v), time.Now().Add(readEchoWait)})
		}
	}
	if c.reading[path] > 0 {
		c.early[path] = held
		return nil
	}
	delete(c.early, path)
	var events []map[string]any
	for _, a := range held {
		events = append(events, d.notify(c, c.chars[path], a.value, a.at))
	}
	return events
}

// expects reports whether v is the change a finished read of path still waits for, and if so, forgets it. Called with c.mu held.
func (c *client) expects(path dbus.ObjectPath, v []byte) bool {
	now := time.Now()
	list := slices.DeleteFunc(c.echoes[path], func(e echo) bool { return now.After(e.until) })
	i := slices.IndexFunc(list, func(e echo) bool { return bytes.Equal(e.value, v) })
	if i >= 0 {
		list = slices.Delete(list, i, i+1)
	}
	c.echoes[path] = list
	return i >= 0
}

// notify records a notification that arrived at at, and returns its timeline event. Called with c.mu held.
func (d *Driver) notify(c *client, uuid string, v []byte, at core.Time) map[string]any {
	n := note{Seq: len(c.notes), Characteristic: uuid, At: at, Value: valueOf(v)}
	c.notes = append(c.notes, n)
	close(c.wake)
	c.wake = make(chan struct{})
	return shown(v, map[string]any{"device": address(c.path), "characteristic": uuid, "seq": n.Seq})
}

// events puts notifications on the timeline, outside the client's lock.
func (d *Driver) events(list []map[string]any) {
	for _, e := range list {
		d.event("notification", e)
	}
}

// stopClient disconnects the client role, if it is connected. Called with change held.
func (d *Driver) stopClient(why string) {
	d.mu.Lock()
	c, conn := d.client, d.conn
	d.client = nil
	d.mu.Unlock()
	if c == nil {
		return
	}
	defer d.settleRadio()
	c.mu.Lock()
	on := c.connected
	c.connected = false
	c.mu.Unlock()
	if on && conn != nil {
		_ = call(conn, c.path, iDevice+".Disconnect").Err
	}
	d.event("client_stopped", map[string]any{"device": address(c.path), "why": why})
}

var addressForm = regexp.MustCompile(`^[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){5}$`)

func (d *Driver) devicePath(addr string) dbus.ObjectPath {
	return d.adapterPath() + "/dev_" + dbus.ObjectPath(strings.ReplaceAll(strings.ToUpper(addr), ":", "_"))
}

// forget removes the devices that BlueZ remembers but that are neither connected nor paired, with their cached
// services: what a scan or a connection reports is then what the board does now.
func (d *Driver) forget(conn *dbus.Conn, only dbus.ObjectPath) error {
	objs, err := objects(conn)
	if err != nil {
		return err
	}
	for path, ifaces := range objs {
		dev, ok := ifaces[iDevice]
		if !ok || !d.ours(path) || (only != "" && path != only) {
			continue
		}
		connected, _ := dev["Connected"].Value().(bool)
		paired, _ := dev["Paired"].Value().(bool)
		if connected || paired {
			continue
		}
		if err := call(conn, d.adapterPath(), iAdapter+".RemoveDevice", path).Err; err != nil {
			return bluezError(err)
		}
	}
	return nil
}

// discover scans until until returns true, the time is up or ctx ends.
func (d *Driver) discover(ctx context.Context, conn *dbus.Conn, limit time.Duration, until func(managed) bool) (managed, error) {
	_ = call(conn, d.adapterPath(), iAdapter+".SetDiscoveryFilter", map[string]dbus.Variant{"Transport": dbus.MakeVariant("le"),
		"DuplicateData": dbus.MakeVariant(false)}).Err
	if err := call(conn, d.adapterPath(), iAdapter+".StartDiscovery").Err; err != nil {
		e := bluezError(err)
		if e.Code == "ble_failed" {
			e = core.Fail("ble_scan_failed", "BlueZ refused to scan: %s", strings.TrimPrefix(e.Reason, "BlueZ: "))
		}
		return nil, e
	}
	defer func() { _ = call(conn, d.adapterPath(), iAdapter+".StopDiscovery").Err }()
	end := time.NewTimer(limit)
	defer end.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-end.C:
			return objects(conn)
		case <-tick.C:
			if until != nil {
				objs, err := objects(conn)
				if err != nil {
					return nil, err
				}
				if until(objs) {
					return objs, nil
				}
			}
		}
	}
}

type scanIn struct {
	TimeoutMS int    `json:"timeout_ms,omitempty" jsonschema:"how long to scan, up to 60000; default 5000"`
	Name      string `json:"name,omitempty" jsonschema:"stop as soon as a device with this name is seen"`
}

type found struct {
	Address  string   `json:"address"`
	Name     string   `json:"name,omitempty"`
	RSSI     int      `json:"rssi" jsonschema:"signal strength in dBm"`
	Services []string `json:"services,omitempty" jsonschema:"the service UUIDs the device advertises"`
}

type scanOut struct {
	Devices   []found `json:"devices" jsonschema:"every device seen; empty when the scan ran and saw none"`
	ScannedMS int     `json:"scanned_ms"`
}

func (d *Driver) scan(ctx context.Context, _ *core.Call, in scanIn) (scanOut, error) {
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 5000
	}
	if in.TimeoutMS < 100 || in.TimeoutMS > 60000 {
		return scanOut{}, core.BadInput("timeout_ms must be 100 to 60000.")
	}
	if err := d.onChip(); err != nil {
		return scanOut{}, err
	}
	done, err := d.useRadio("scan")
	if err != nil {
		return scanOut{}, err
	}
	defer done()
	conn, err := d.ready()
	if err != nil {
		return scanOut{}, err
	}
	d.scanner.Lock()
	defer d.scanner.Unlock()
	if err := d.forget(conn, ""); err != nil {
		return scanOut{}, err
	}
	began := time.Now()
	objs, err := d.discover(ctx, conn, time.Duration(in.TimeoutMS)*time.Millisecond, func(objs managed) bool {
		return in.Name != "" && slices.ContainsFunc(d.seen(objs), func(f found) bool { return f.Name == in.Name })
	})
	if err != nil {
		return scanOut{}, err
	}
	out := scanOut{Devices: d.seen(objs), ScannedMS: int(time.Since(began).Milliseconds())}
	if out.Devices == nil {
		out.Devices = []found{}
	}
	d.event("scanned", map[string]any{"devices": len(out.Devices), "scanned_ms": out.ScannedMS})
	return out, nil
}

// seen lists the devices that the scan saw: those with a signal strength.
func (d *Driver) seen(objs managed) []found {
	var out []found
	for path, ifaces := range objs {
		dev, ok := ifaces[iDevice]
		if !ok || !d.ours(path) {
			continue
		}
		rssi, ok := dev["RSSI"].Value().(int16)
		if !ok {
			continue
		}
		f := found{RSSI: int(rssi)}
		f.Address, _ = dev["Address"].Value().(string)
		f.Name, _ = dev["Name"].Value().(string)
		uuids, _ := dev["UUIDs"].Value().([]string)
		for _, u := range uuids {
			if short, ok := UUID(u); ok {
				f.Services = append(f.Services, short)
			}
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b found) int { return strings.Compare(a.Address, b.Address) })
	return out
}

type connectIn struct {
	Address   string `json:"address" jsonschema:"the board's Bluetooth address, as ble.scan reports it"`
	TimeoutMS int    `json:"timeout_ms,omitempty" jsonschema:"to find the board and connect, up to 60000; default 15000. A link that drops meanwhile is tried again"`
}

type remoteChar struct {
	UUID  string   `json:"uuid"`
	Flags []string `json:"flags" jsonschema:"what the board allows, such as read, write, write-without-response, notify, indicate"`
}

type remoteService struct {
	UUID            string       `json:"uuid"`
	Characteristics []remoteChar `json:"characteristics"`
}

type servicesOut struct {
	Address  string          `json:"address"`
	Services []remoteService `json:"services"`
}

type connectOut struct {
	servicesOut
	Attempts int `json:"attempts" jsonschema:"links it took; each that dropped before is on the timeline as link_dropped. An error has it in its details, with the phase that the last attempt was in"`
}

func (d *Driver) connect(ctx context.Context, _ *core.Call, in connectIn) (connectOut, error) {
	if !addressForm.MatchString(in.Address) {
		return connectOut{}, core.BadInput("address: %q is not a Bluetooth address such as 24:0A:C4:12:34:56.", in.Address)
	}
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 15000
	}
	if in.TimeoutMS < 100 || in.TimeoutMS > 60000 {
		return connectOut{}, core.BadInput("timeout_ms must be 100 to 60000.")
	}
	if err := d.onChip(); err != nil {
		return connectOut{}, err
	}
	d.change.Lock()
	defer d.change.Unlock()
	path := d.devicePath(in.Address)
	d.mu.Lock()
	old := d.client
	d.mu.Unlock()
	if old != nil {
		old.mu.Lock()
		on := old.connected
		old.mu.Unlock()
		if on {
			return connectOut{}, core.Refuse("ble_client_connected", false, "The jig is connected to %s as a client already; disconnect first with ble.disconnect.",
				address(old.path)).With("connected", address(old.path))
		}
	}
	done, err := d.useRadio("client")
	if err != nil {
		return connectOut{}, err
	}
	defer done()
	conn, err := d.ready()
	if err != nil {
		return connectOut{}, err
	}
	d.mu.Lock()
	gone := d.gone
	d.mu.Unlock()
	d.scanner.Lock()
	defer d.scanner.Unlock()
	within, cancel := context.WithTimeout(ctx, time.Duration(in.TimeoutMS)*time.Millisecond)
	defer cancel()
	go func() { // BlueZ going ends the attempt, also when it is back at once
		select {
		case <-gone:
			cancel()
		case <-within.Done():
		}
	}()
	c := &client{path: path, chars: map[dbus.ObjectPath]string{}, wake: make(chan struct{}),
		reading: map[dbus.ObjectPath]int{}, early: map[dbus.ObjectPath][]arrived{}, echoes: map[dbus.ObjectPath][]echo{}}
	try := &try{}
	out, err := d.links(within, conn, c, try)
	stopped := false
	select {
	case <-gone:
		stopped = true
	default:
	}
	if err == nil && !stopped {
		return connectOut{servicesOut: out, Attempts: try.attempt}, nil
	}
	d.mu.Lock()
	if d.client == c {
		d.client = nil
	}
	d.mu.Unlock()
	if ctx.Err() != nil {
		return connectOut{}, ctx.Err()
	}
	return connectOut{}, connectError(in, try, stopped, err).With("attempts", try.attempt).With("phase", string(try.phase))
}

// phase is what a ble.connect is doing.
type phase string

const (
	scanning   phase = "scanning"
	connecting phase = "connecting"
	reading    phase = "reading the services"
)

// try is how far a ble.connect got.
type try struct {
	attempt int
	phase   phase   // of that attempt
	drops   int     // links that dropped
	last    dropped // why the last of them did
}

// links makes links until one holds, ctx ends, or something other than a dropped link goes wrong. A new link can be lost before
// the board has answered on it, so a dropped one is tried again.
func (d *Driver) links(ctx context.Context, conn *dbus.Conn, c *client, try *try) (servicesOut, error) {
	for {
		try.attempt++
		out, err := d.link(ctx, conn, c, &try.phase)
		if !errors.As(err, &try.last) {
			return out, err
		}
		try.drops++
		d.event("link_dropped", map[string]any{"device": address(c.path), "attempt": try.drops, "reason": string(try.last)})
		select {
		case <-ctx.Done():
		case <-time.After(linkRest):
		}
		if ctx.Err() != nil { // no new attempt, also when the rest ended at the same moment
			return servicesOut{}, err
		}
	}
}

// connectError is the error of a ble.connect that failed for another reason than the end of its run.
func connectError(in connectIn, try *try, stopped bool, err error) *core.Error {
	board := strings.ToUpper(in.Address)
	if stopped {
		return core.Fail("ble_bluez_stopped", "BlueZ (bluetoothd) stopped on the Pi during the connection to %s, in attempt %d, while %s. If it does not run, start it with systemctl start bluetooth.",
			board, try.attempt, try.phase)
	}
	var fault *core.Error
	if errors.As(err, &fault) { // a fault of the jig or BlueZ, also when it took longer than the time limit
		return fault
	}
	where := fmt.Sprintf("the time ran out in attempt %d, while %s", try.attempt, try.phase)
	if errors.Is(err, errNotSeen) {
		if try.drops == 0 {
			return core.Fail("ble_not_found", "No device %s advertised within %d ms: %s.", board, in.TimeoutMS, where)
		}
		where += "; the board was not seen advertising again"
	}
	if try.drops > 0 {
		where = fmt.Sprintf("%d dropped, the last with: %s; %s", try.drops, string(try.last), where)
	}
	return core.Fail("ble_connect_failed", "No link to %s held within %d ms: %s.", board, in.TimeoutMS, where)
}

// linkRest is the pause after a dropped link, before the next try.
const linkRest = 200 * time.Millisecond

// dropped is a link to the board that was lost while it was being set up, with the reason. The next one may hold.
type dropped string

func (r dropped) Error() string { return "the link dropped: " + string(r) }

var errNotSeen = errors.New("the board was not seen advertising")

// link finds the board and makes one connection to it, for ble.connect, until ctx ends. A lost link is a dropped error.
// It keeps at up to date.
func (d *Driver) link(ctx context.Context, conn *dbus.Conn, c *client, at *phase) (out servicesOut, err error) {
	*at = scanning
	// What BlueZ remembers of the board, its services included, may be from other firmware.
	if err := d.forget(conn, c.path); err != nil {
		return servicesOut{}, err
	}
	_, err = d.discover(ctx, conn, time.Minute, func(objs managed) bool { _, ok := objs[c.path]; return ok })
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errNotSeen
		}
		return servicesOut{}, err
	}
	d.mu.Lock()
	d.client = c
	d.mu.Unlock()
	defer func() {
		if err != nil { // whatever is left of the link ends, also one that BlueZ is still setting up
			_ = call(conn, c.path, iDevice+".Disconnect").Err
		}
	}()
	*at = connecting
	if err := conn.Object(bluez, c.path).CallWithContext(ctx, iDevice+".Connect", dbus.FlagNoAutoStart).Err; err != nil {
		if ctx.Err() != nil {
			return servicesOut{}, ctx.Err()
		}
		e := bluezError(err)
		if e.Code != "ble_failed" {
			return servicesOut{}, e
		}
		reason := strings.TrimPrefix(e.Reason, "BlueZ: ")
		if strings.Contains(reason, "le-connection-abort-by-") {
			return servicesOut{}, dropped(reason)
		}
		return servicesOut{}, core.Fail("ble_connect_failed", "The jig could not connect to %s: %s", address(c.path), reason)
	}
	*at = reading
	for {
		dev, err := deviceState(conn, c.path)
		switch {
		case err != nil:
			return servicesOut{}, err
		case !dev.connected:
			return servicesOut{}, dropped("lost while the services were read")
		}
		if dev.resolved {
			break
		}
		select {
		case <-ctx.Done():
			return servicesOut{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	c.mu.Lock()
	c.connected, c.lostAt = true, nil
	c.mu.Unlock()
	out, err = d.services(conn, c)
	if err == nil {
		// A link that was lost before connected was set went unnoticed. One lost from here on is noticed by lost.
		var dev state
		if dev, err = deviceState(conn, c.path); err == nil && !dev.connected {
			err = dropped("lost right after the services were known")
		}
	}
	if err != nil {
		c.mu.Lock()
		c.connected = false
		c.mu.Unlock()
		return servicesOut{}, err
	}
	return out, nil
}

type state struct{ connected, resolved bool }

// deviceState asks BlueZ whether the device is connected and its services are known.
func deviceState(conn *dbus.Conn, path dbus.ObjectPath) (state, error) {
	var props map[string]dbus.Variant
	if err := call(conn, path, iProps+".GetAll", iDevice).Store(&props); err != nil {
		return state{}, bluezError(err)
	}
	var s state
	s.connected, _ = props["Connected"].Value().(bool)
	s.resolved, _ = props["ServicesResolved"].Value().(bool)
	return s, nil
}

// services lists the board's services as BlueZ has them now.
func (d *Driver) services(conn *dbus.Conn, c *client) (servicesOut, error) {
	objs, err := objects(conn)
	if err != nil {
		return servicesOut{}, err
	}
	out := servicesOut{Address: address(c.path), Services: []remoteService{}}
	var paths []dbus.ObjectPath
	for p, ifaces := range objs {
		if _, ok := ifaces[iService]; ok && strings.HasPrefix(string(p), string(c.path)+"/") {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	chars := map[dbus.ObjectPath]string{}
	for _, sp := range paths {
		u, _ := objs[sp][iService]["UUID"].Value().(string)
		s := remoteService{Characteristics: []remoteChar{}}
		s.UUID, _ = UUID(u)
		var cps []dbus.ObjectPath
		for p, ifaces := range objs {
			if ch, ok := ifaces[iChar]; ok && ch["Service"].Value() == sp {
				cps = append(cps, p)
			}
		}
		slices.Sort(cps)
		for _, cp := range cps {
			ch := objs[cp][iChar]
			u, _ := ch["UUID"].Value().(string)
			rc := remoteChar{}
			rc.UUID, _ = UUID(u)
			rc.Flags, _ = ch["Flags"].Value().([]string)
			s.Characteristics = append(s.Characteristics, rc)
			chars[cp] = rc.UUID
		}
		out.Services = append(out.Services, s)
	}
	c.mu.Lock()
	c.chars = chars
	c.mu.Unlock()
	return out, nil
}

// connection returns the client and its connection, or why there is none.
func (d *Driver) connection() (*dbus.Conn, *client, error) {
	d.mu.Lock()
	c, conn := d.client, d.conn
	d.mu.Unlock()
	if c == nil {
		return nil, nil, core.Refuse("ble_not_connected", false, "The jig is not connected to a board as a client; connect with ble.connect.")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		reason := "The board " + address(c.path) + " is not connected"
		if c.lostAt != nil {
			reason += "; it disconnected at " + c.lostAt.String()
		}
		return nil, nil, core.Refuse("ble_not_connected", true, "%s. Connect again with ble.connect.", reason).With("device", address(c.path))
	}
	return conn, c, nil
}

// char finds a characteristic of the connected board by its UUID.
func (c *client) char(uuid string) (dbus.ObjectPath, string, error) {
	u, ok := UUID(uuid)
	if !ok {
		return "", "", core.BadInput("characteristic: %q is not a 16-bit or 128-bit UUID", uuid)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var paths []dbus.ObjectPath
	for p, v := range c.chars {
		if v == u {
			paths = append(paths, p)
		}
	}
	switch len(paths) {
	case 0:
		return "", "", core.NotFound("ble_no_characteristic", "The board %s has no characteristic %s; ble.services lists them.", address(c.path), u)
	case 1:
		return paths[0], u, nil
	}
	return "", "", core.Refuse("ble_ambiguous", false, "The board %s has %d characteristics %s; the jig cannot tell them apart.", address(c.path), len(paths), u)
}

// remoteError is a failed GATT call: the connection may have just ended.
func (d *Driver) remoteError(err error, c *client) error {
	if _, _, why := d.connection(); why != nil {
		return why
	}
	e := bluezError(err)
	if e.Code == "ble_failed" {
		return core.Fail("ble_gatt_failed", "The board %s: %s", address(c.path), strings.TrimPrefix(e.Reason, "BlueZ: "))
	}
	return e
}

type charIn struct {
	Characteristic string `json:"characteristic" jsonschema:"UUID of a characteristic of the connected board"`
}

type readOut struct {
	Characteristic string `json:"characteristic"`
	Value
}

func (d *Driver) read(_ context.Context, _ *core.Call, in charIn) (readOut, error) {
	conn, c, err := d.connection()
	if err != nil {
		return readOut{}, err
	}
	path, u, err := c.char(in.Characteristic)
	if err != nil {
		return readOut{}, err
	}
	var v []byte
	c.mu.Lock()
	tracked := c.readStart(path)
	c.mu.Unlock()
	err = call(conn, path, iChar+".ReadValue", map[string]dbus.Variant{}).Store(&v)
	if tracked {
		c.mu.Lock()
		events := d.readDone(c, path, v, err == nil)
		c.mu.Unlock()
		d.events(events)
	}
	if err != nil {
		return readOut{}, d.remoteError(err, c)
	}
	return readOut{u, valueOf(v)}, nil
}

type writeIn struct {
	Characteristic  string `json:"characteristic" jsonschema:"UUID of a characteristic of the connected board"`
	Value           string `json:"value,omitempty" jsonschema:"as text"`
	ValueHex        string `json:"value_hex,omitempty" jsonschema:"as hex bytes, instead of value"`
	WithoutResponse bool   `json:"without_response,omitempty" jsonschema:"write without response; default with"`
}

type writeOut struct {
	Characteristic  string `json:"characteristic"`
	Bytes           int    `json:"bytes"`
	WithoutResponse bool   `json:"without_response,omitempty"`
}

func (d *Driver) write(_ context.Context, _ *core.Call, in writeIn) (writeOut, error) {
	v, err := value("value", in.Value, in.ValueHex)
	if err != nil {
		return writeOut{}, err
	}
	conn, c, err := d.connection()
	if err != nil {
		return writeOut{}, err
	}
	path, u, err := c.char(in.Characteristic)
	if err != nil {
		return writeOut{}, err
	}
	typ := "request"
	if in.WithoutResponse {
		typ = "command"
	}
	if err := call(conn, path, iChar+".WriteValue", v, map[string]dbus.Variant{"type": dbus.MakeVariant(typ)}).Err; err != nil {
		return writeOut{}, d.remoteError(err, c)
	}
	return writeOut{u, len(v), in.WithoutResponse}, nil
}

type subscribeOut struct {
	Characteristic string `json:"characteristic"`
	Next           int    `json:"next" jsonschema:"seq of the next notification: ble.wait starts here"`
}

func (d *Driver) subscribe(_ context.Context, _ *core.Call, in charIn) (subscribeOut, error) {
	conn, c, err := d.connection()
	if err != nil {
		return subscribeOut{}, err
	}
	path, u, err := c.char(in.Characteristic)
	if err != nil {
		return subscribeOut{}, err
	}
	// Subscribed and the wait's start are set first: the board may notify as soon as BlueZ has subscribed, before the reply.
	c.mu.Lock()
	had, cursor := slices.Contains(c.subscribed, u), c.cursor
	if !had {
		c.subscribed = append(c.subscribed, u)
		delete(c.echoes, path)
	}
	c.cursor = len(c.notes)
	next := c.cursor
	c.mu.Unlock()
	if err := call(conn, path, iChar+".StartNotify").Err; err != nil {
		c.mu.Lock()
		if !had {
			c.subscribed = slices.DeleteFunc(c.subscribed, func(s string) bool { return s == u })
		}
		c.cursor = cursor
		c.mu.Unlock()
		return subscribeOut{}, d.remoteError(err, c)
	}
	return subscribeOut{u, next}, nil
}

func (d *Driver) unsubscribe(_ context.Context, _ *core.Call, in charIn) (subscribeOut, error) {
	conn, c, err := d.connection()
	if err != nil {
		return subscribeOut{}, err
	}
	path, u, err := c.char(in.Characteristic)
	if err != nil {
		return subscribeOut{}, err
	}
	if err := call(conn, path, iChar+".StopNotify").Err; err != nil {
		return subscribeOut{}, d.remoteError(err, c)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.subscribed = slices.DeleteFunc(c.subscribed, func(s string) bool { return s == u })
	return subscribeOut{u, len(c.notes)}, nil
}

type waitIn struct {
	Characteristic string `json:"characteristic,omitempty" jsonschema:"only notifications of this characteristic; default any"`
	From           *int   `json:"from,omitempty" jsonschema:"seq to start at; default where the last ble.subscribe or ble.wait left off"`
	TimeoutMS      int    `json:"timeout_ms,omitempty" jsonschema:"give up after this time, up to 600000; default 10000"`
}

type waitOut struct {
	Received     bool  `json:"received" jsonschema:"false when the time limit passed first"`
	Notification *note `json:"notification,omitempty"`
	Next         int   `json:"next" jsonschema:"seq to wait from for the one after"`
}

func (d *Driver) wait(ctx context.Context, _ *core.Call, in waitIn) (waitOut, error) {
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 10000
	}
	if in.TimeoutMS < 1 || in.TimeoutMS > 600000 {
		return waitOut{}, core.BadInput("timeout_ms must be 1 to 600000.")
	}
	want := ""
	if in.Characteristic != "" {
		var ok bool
		if want, ok = UUID(in.Characteristic); !ok {
			return waitOut{}, core.BadInput("characteristic: %q is not a 16-bit or 128-bit UUID", in.Characteristic)
		}
	}
	d.mu.Lock()
	c := d.client
	d.mu.Unlock()
	if c == nil {
		return waitOut{}, core.Refuse("ble_not_connected", false, "The jig is not connected to a board as a client; connect with ble.connect.")
	}
	c.mu.Lock()
	from := c.cursor
	c.mu.Unlock()
	if in.From != nil {
		from = *in.From
	}
	if from < 0 {
		return waitOut{}, core.BadInput("from must not be negative.")
	}
	end := time.NewTimer(time.Duration(in.TimeoutMS) * time.Millisecond)
	defer end.Stop()
	for {
		c.mu.Lock()
		for i := from; i < len(c.notes); i++ {
			if want == "" || c.notes[i].Characteristic == want {
				n := c.notes[i]
				c.cursor = i + 1
				c.mu.Unlock()
				return waitOut{Received: true, Notification: &n, Next: i + 1}, nil
			}
		}
		next, wake, on := len(c.notes), c.wake, c.connected
		c.mu.Unlock()
		if !on {
			if _, _, err := d.connection(); err != nil {
				return waitOut{}, err
			}
		}
		select {
		case <-ctx.Done():
			return waitOut{}, ctx.Err()
		case <-end.C:
			return waitOut{Next: next}, nil
		case <-wake:
		case <-time.After(200 * time.Millisecond): // to notice a lost connection
		}
	}
}

type disconnectOut struct {
	Disconnected bool `json:"disconnected" jsonschema:"false when the jig was not connected"`
}

func (d *Driver) disconnect(context.Context, *core.Call, struct{}) (disconnectOut, error) {
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	c := d.client
	d.mu.Unlock()
	if c == nil {
		return disconnectOut{}, nil
	}
	c.mu.Lock()
	on := c.connected
	c.mu.Unlock()
	d.stopClient("requested")
	return disconnectOut{on}, nil
}

func (d *Driver) servicesOp(context.Context, *core.Call, struct{}) (servicesOut, error) {
	conn, c, err := d.connection()
	if err != nil {
		return servicesOut{}, err
	}
	return d.services(conn, c)
}

type clientStatus struct {
	Connected     bool       `json:"connected"`
	Address       string     `json:"address,omitempty"`
	LostAt        *core.Time `json:"lost_at,omitempty" jsonschema:"when the board disconnected, if it did"`
	Subscribed    []string   `json:"subscribed,omitempty"`
	Notifications int        `json:"notifications" jsonschema:"received in this connection"`
}

func (d *Driver) clientStatus(context.Context, *core.Call, struct{}) (clientStatus, error) {
	d.mu.Lock()
	c := d.client
	d.mu.Unlock()
	if c == nil {
		return clientStatus{}, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return clientStatus{Connected: c.connected, Address: address(c.path), LostAt: c.lostAt, Subscribed: slices.Clone(c.subscribed),
		Notifications: len(c.notes)}, nil
}

func (d *Driver) clientOps() []core.Operation {
	return []core.Operation{
		core.Op("ble.scan", "Scan for Bluetooth LE devices: name, address, signal strength and advertised services.", d.scan, core.Hold),
		core.Op("ble.connect", "Connect to the board as a client and list its services. What BlueZ remembers of the board is dropped "+
			"first, so the services are the ones the firmware has now.", d.connect, core.Hold),
		core.Op("ble.services", "List the connected board's services and characteristics, with what each allows.", d.servicesOp),
		core.Op("ble.read", "Read a characteristic of the connected board.", d.read, core.Hold),
		core.Op("ble.write", "Write a characteristic of the connected board, with or without response.", d.write, core.Hold),
		core.Op("ble.subscribe", "Subscribe to a characteristic's notifications or indications. Each one is on the timeline; wait for them "+
			"with ble.wait.", d.subscribe, core.Hold),
		core.Op("ble.unsubscribe", "Stop a subscription.", d.unsubscribe, core.Hold),
		core.Op("ble.wait", "Wait for a notification from the connected board. A time limit passing is an observation, not a jig error.", d.wait),
		core.Op("ble.disconnect", "Disconnect the client role from the board.", d.disconnect, core.Hold),
		core.Op("ble.client-status", "Report the client role's connection, subscriptions and number of notifications.", d.clientStatus),
	}
}

// Package mqtt is the driver for the MQTT broker that the board and the agent share. The broker needs the jig's
// access point, which it asks for through core.AccessPoint without knowing the WiFi driver.
package mqtt

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/listen"
)

// internalUser is the jig's own client, which subscribes to everything to fill the timeline.
const internalUser = "jig-internal"

// Options configure the driver.
type Options struct {
	Mosquitto    string // program path; default from PATH
	Dir          string // for the configuration and password files; default /run/jig/mqtt
	BoardPort    int    // on the Pi's access point address; default 1883
	AgentListen  string // the agent's side, such as eth0:1883; the host may be an interface name
	InternalPort int    // on 127.0.0.1, for the jig's own client; default 18830
	Log          *slog.Logger
	// Internal is the address that the jig's own client connects to; default 127.0.0.1 with InternalPort.
	Internal string
	// Addresses lists the IPv4 addresses of the interface in AgentListen; default those of the Pi. Poll is how often to look.
	Addresses func(name string) ([]net.IP, error)
	Poll      time.Duration
}

// Driver implements core.Driver.
type Driver struct {
	opts Options
	core *core.Core
	ctx  context.Context

	change sync.Mutex // held while the broker starts or stops; taken before mu

	mu        sync.Mutex
	session   *session // also while its broker starts
	lastError *core.Error
	trouble   string // why the broker could not be started again
	subs      map[int]subscriber
	nextSub   int
}

type subscriber struct {
	messages chan message
	end      chan *core.Error // why there will be no more
}

type clientInfo struct {
	ID      string    `json:"id"`
	Address string    `json:"address"`
	User    string    `json:"user,omitempty"`
	Since   core.Time `json:"since"`

	cut bool // ID is only the start of the client's ID
}

type message struct {
	Topic         string    `json:"topic"`
	Payload       string    `json:"payload,omitempty" jsonschema:"the payload, when it is text"`
	PayloadBase64 string    `json:"payload_base64,omitempty" jsonschema:"the payload, when it is not text"`
	QoS           int       `json:"qos"`
	Retained      bool      `json:"retained,omitempty"`
	At            core.Time `json:"at"`
}

// New returns the driver.
func New(opts Options) *Driver {
	if opts.Mosquitto == "" {
		opts.Mosquitto = "mosquitto"
	}
	if opts.Dir == "" {
		opts.Dir = "/run/jig/mqtt"
	}
	if opts.BoardPort == 0 {
		opts.BoardPort = 1883
	}
	if opts.AgentListen == "" {
		opts.AgentListen = "eth0:1883"
	}
	if opts.InternalPort == 0 {
		opts.InternalPort = 18830
	}
	if opts.Internal == "" {
		opts.Internal = fmt.Sprintf("127.0.0.1:%d", opts.InternalPort)
	}
	if opts.Addresses == nil {
		opts.Addresses = listen.Addresses
	}
	if opts.Poll == 0 {
		opts.Poll = listen.Poll
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	return &Driver{opts: opts, subs: map[int]subscriber{}}
}

// Name implements core.Driver.
func (*Driver) Name() string { return "mqtt" }

// Start implements core.Starter.
func (d *Driver) Start(ctx context.Context, c *core.Core) error {
	d.core = c
	d.ctx = context.WithoutCancel(ctx)
	return nil
}

func (d *Driver) event(typ string, data map[string]any) { d.core.Event("mqtt", typ, data) }

// Health implements core.Driver.
func (d *Driver) Health(context.Context) core.Health {
	now := d.state()
	detail := map[string]any{"running": now.broker != nil}
	reason := now.trouble
	if now.starting() {
		reason = "The broker is starting, such as again for a new address."
	}
	if now.broker != nil {
		up := now.broker.connected()
		detail["jig_client_connected"], detail["agent_reachable"] = up, !now.unreachable
		if now.unreachable {
			reason = "No MQTT client of an agent can reach the broker: " + d.opts.AgentListen + " has no address. The board's side works."
		}
		if !up {
			reason = lostClient
		}
	}
	if _, err := exec.LookPath(d.opts.Mosquitto); err != nil {
		return core.Health{Reason: "mosquitto is missing on the Pi. Run the install again.", Detail: detail}
	}
	if _, ok := core.Capability[core.AccessPoint](d.core); !ok {
		return core.Health{Reason: "No driver offers an access point, which the broker needs.", Detail: detail}
	}
	return core.Health{Usable: true, Reason: reason, Detail: detail}
}

// Safe implements core.Driver: the broker stops.
func (d *Driver) Safe(context.Context) error {
	d.interrupt()
	d.change.Lock()
	defer d.change.Unlock()
	d.stop("safe_state")
	return nil
}

var user = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

type startIn struct {
	BoardUser     string `json:"board_user" jsonschema:"user name for the board, on the access point side"`
	BoardPassword string `json:"board_password" jig:"secret"`
	AgentUser     string `json:"agent_user" jsonschema:"user name for an MQTT client of the agent, on the Ethernet side"`
	AgentPassword string `json:"agent_password" jig:"secret"`
}

func (in startIn) check() error {
	for _, u := range []string{in.BoardUser, in.AgentUser} {
		if !user.MatchString(u) || u == internalUser {
			return core.BadInput("User names are 1 to 64 letters, digits, _, . or -, and not %s; %q is not.", internalUser, u)
		}
	}
	if in.BoardUser == in.AgentUser {
		return core.BadInput("The board and the agent need different user names.")
	}
	for _, p := range []string{in.BoardPassword, in.AgentPassword} {
		if p == "" || len(p) > 128 || strings.ContainsAny(p, "\x00\n\r") {
			return core.BadInput("Passwords are 1 to 128 characters, without line ends.")
		}
	}
	return nil
}

type startOut struct {
	Board     string `json:"board" jsonschema:"address and port for the board, on the access point"`
	Agent     string `json:"agent" jsonschema:"address and port for an MQTT client of the agent, on Ethernet"`
	BoardUser string `json:"board_user"`
	AgentUser string `json:"agent_user"`
}

func (d *Driver) start(ctx context.Context, _ *core.Call, in startIn) (startOut, error) {
	if err := in.check(); err != nil {
		return startOut{}, err
	}
	ap, ok := core.Capability[core.AccessPoint](d.core)
	if !ok {
		return startOut{}, core.Broken("mqtt_no_access_point", "No driver offers an access point, which the broker needs.")
	}
	d.change.Lock()
	defer d.change.Unlock()
	addr, ended, err := ap.AccessPoint()
	if err != nil {
		return startOut{}, err
	}
	d.mu.Lock()
	running := d.session != nil
	d.mu.Unlock()
	if running {
		return startOut{}, core.Refuse("mqtt_running", false, "The broker runs already; stop it first with mqtt.stop.")
	}
	s := d.newSession(in, addr, ended)
	d.mu.Lock()
	d.session = s
	d.mu.Unlock()
	var b *broker
	agent, err := resolve(d.opts.AgentListen, d.opts.Addresses)
	if err != nil {
		err = fmt.Errorf("the agent's side %s: %w", d.opts.AgentListen, err)
	} else {
		b, err = d.startBroker(ctx, s, agent)
	}
	select {
	case <-ended:
		err = errNoAP
	default:
		if s.ctx.Err() != nil {
			err = context.Cause(s.ctx)
		}
	}
	if err != nil {
		d.mu.Lock()
		d.session = nil
		d.mu.Unlock()
		s.cancel(errStopped)
		b.stop()
		if ctx.Err() != nil {
			return startOut{}, ctx.Err() // the core says why
		}
		return startOut{}, core.Fail("mqtt_failed", "The broker did not start: %v", err)
	}
	d.mu.Lock()
	s.broker, d.lastError, d.trouble = b, nil, ""
	d.mu.Unlock()
	go d.watch(s)
	out := startOut{Board: b.board.String(), Agent: b.agent.String(), BoardUser: in.BoardUser, AgentUser: in.AgentUser}
	d.event("started", map[string]any{"board": out.Board, "agent": out.Agent, "board_user": in.BoardUser, "agent_user": in.AgentUser})
	return out, nil
}

// line puts clients connecting and disconnecting on the timeline, from mosquitto's log.
func (b *broker) line(d *Driver) func(string) {
	return func(l string) {
		if info, ok := connectedClient(l); ok {
			if info.User == internalUser { // no other client can have this user
				return
			}
			info.Since = d.core.Now()
			b.mu.Lock()
			b.clients[info.ID] = info
			b.mu.Unlock()
			d.event("client_connected", map[string]any{"client": info.ID, "address": info.Address, "user": info.User})
			return
		}
		b.mu.Lock()
		id, reason, ok := disconnected(l, b.clients)
		delete(b.clients, id)
		b.mu.Unlock()
		if ok {
			d.event("client_disconnected", map[string]any{"client": id, "reason": reason})
		}
	}
}

// received puts a message on the timeline and passes it to the subscribers.
func (d *Driver) received(m paho.Message) {
	msg := message{Topic: m.Topic(), QoS: int(m.Qos()), Retained: m.Retained(), At: d.core.Now()}
	if utf8.Valid(m.Payload()) {
		msg.Payload = string(m.Payload())
	} else {
		msg.PayloadBase64 = base64.StdEncoding.EncodeToString(m.Payload())
	}
	data := map[string]any{"topic": msg.Topic, "qos": msg.QoS, "retained": msg.Retained}
	// Secrets are hidden first: a cut or an encoding would leave a part that nobody recognises.
	payload := core.Hide(m.Payload(), d.core.CurrentRun().Secrets())
	const shown = 4096
	if utf8.Valid(payload) {
		if len(payload) > shown {
			end := shown
			for !utf8.RuneStart(payload[end]) {
				end--
			}
			payload, data["truncated"] = payload[:end], len(m.Payload())
		}
		if len(payload) > 0 {
			data["payload"] = string(payload)
		}
	} else {
		if most := base64.StdEncoding.DecodedLen(shown); len(payload) > most {
			payload, data["truncated"] = payload[:most], len(m.Payload())
		}
		data["payload_base64"] = base64.StdEncoding.EncodeToString(payload)
	}
	d.event("message", data)
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, sub := range d.subs {
		select {
		case sub.messages <- msg:
		default: // a subscriber that does not keep up misses messages; the timeline has them all
		}
	}
}

// state is what the driver does at the moment. It takes only mu, so that status and health answer during a restart.
type state struct {
	session     *session
	broker      *broker
	unreachable bool
	lastError   *core.Error
	trouble     string
}

func (d *Driver) state() state {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := state{session: d.session, lastError: d.lastError, trouble: d.trouble}
	if d.session != nil {
		s.broker, s.unreachable = d.session.broker, d.session.unreachable
	}
	return s
}

// starting says whether there is a session whose broker does not run yet, or not again.
func (s state) starting() bool { return s.session != nil && s.broker == nil }

const lostClient = "The jig's own MQTT client has lost the broker, so the timeline misses messages; it connects again by itself."

func (d *Driver) running() (*broker, error) {
	now := d.state()
	return now.broker, now.stopped()
}

// stopped is the error of what needs a broker, when there is none.
func (s state) stopped() error {
	switch {
	case s.session == nil:
		return core.Refuse("mqtt_stopped", false, "The broker does not run; start it with mqtt.start.")
	case s.broker == nil:
		return core.Fail("mqtt_restarting", "The broker is starting; try again in a moment.")
	}
	return nil
}

type statusOut struct {
	Running   bool         `json:"running"`
	Starting  bool         `json:"starting,omitempty" jsonschema:"true while the broker starts, such as again for a new Ethernet address; every client then has to connect again"`
	Board     string       `json:"board,omitempty"`
	Agent     string       `json:"agent,omitempty"`
	BoardUser string       `json:"board_user,omitempty"`
	AgentUser string       `json:"agent_user,omitempty"`
	Connected *bool        `json:"jig_client_connected,omitempty" jsonschema:"false while the jig's own client has lost the broker, so that the timeline misses messages; it connects again by itself"`
	Reachable *bool        `json:"agent_reachable,omitempty" jsonschema:"false while the Ethernet side has no address"`
	Clients   []clientInfo `json:"clients,omitempty"`
	LastError *core.Error  `json:"last_error,omitempty" jsonschema:"why the broker ended by itself, if it did"`
}

func (d *Driver) status(context.Context, *core.Call, struct{}) (statusOut, error) {
	now := d.state()
	b := now.broker
	out := statusOut{LastError: now.lastError, Starting: now.starting()}
	if b == nil {
		return out, nil
	}
	in := now.session.in
	out.Running, out.Board, out.BoardUser, out.AgentUser = true, b.board.String(), in.BoardUser, in.AgentUser
	if b.agent.IsValid() {
		out.Agent = b.agent.String()
	}
	up, reachable := b.connected(), !now.unreachable
	out.Connected, out.Reachable = &up, &reachable
	b.mu.Lock()
	for _, c := range b.clients {
		out.Clients = append(out.Clients, c)
	}
	b.mu.Unlock()
	slices.SortFunc(out.Clients, func(a, b clientInfo) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

type stopOut struct {
	Stopped bool `json:"stopped" jsonschema:"false when it did not run"`
}

func (d *Driver) stopOp(context.Context, *core.Call, struct{}) (stopOut, error) {
	d.interrupt()
	d.change.Lock()
	defer d.change.Unlock()
	return stopOut{d.stop("requested")}, nil
}

type publishIn struct {
	Topic         string `json:"topic"`
	Payload       string `json:"payload,omitempty" jsonschema:"text to send"`
	PayloadBase64 string `json:"payload_base64,omitempty" jsonschema:"bytes to send, instead of payload"`
	QoS           int    `json:"qos,omitempty" jsonschema:"0, 1 or 2; default 0"`
	Retain        bool   `json:"retain,omitempty"`
}

type publishOut struct {
	Bytes int `json:"bytes"`
}

func (d *Driver) publish(ctx context.Context, _ *core.Call, in publishIn) (publishOut, error) {
	if in.Topic == "" || strings.ContainsAny(in.Topic, "+#\x00") {
		return publishOut{}, core.BadInput("topic must be a topic without wildcards.")
	}
	if in.QoS < 0 || in.QoS > 2 {
		return publishOut{}, core.BadInput("qos must be 0, 1 or 2.")
	}
	payload := []byte(in.Payload)
	if in.PayloadBase64 != "" {
		if in.Payload != "" {
			return publishOut{}, core.BadInput("Give payload or payload_base64, not both.")
		}
		var err error
		if payload, err = base64.StdEncoding.DecodeString(in.PayloadBase64); err != nil {
			return publishOut{}, core.BadInput("payload_base64: %v", err)
		}
	}
	b, err := d.running()
	if err != nil {
		return publishOut{}, err
	}
	b.mu.Lock()
	client := b.client
	b.mu.Unlock()
	if !client.IsConnectionOpen() {
		return publishOut{}, core.Fail("mqtt_client_lost", "%s", lostClient)
	}
	if err := wait(ctx, client.Publish(in.Topic, byte(in.QoS), in.Retain, payload), 5*time.Second); err != nil {
		if ctx.Err() != nil {
			return publishOut{}, ctx.Err()
		}
		return publishOut{}, core.Fail("mqtt_failed", "The broker did not take the message: %v", err)
	}
	return publishOut{len(payload)}, nil
}

type subscribeIn struct {
	Topic     string `json:"topic,omitempty" jsonschema:"topic filter, with + and # wildcards; default #"`
	Count     int    `json:"count,omitempty" jsonschema:"stop after this many messages; default no limit"`
	TimeoutMS int    `json:"timeout_ms,omitempty" jsonschema:"stop after this time, up to 3600000; default 60000"`
}

func (d *Driver) subscribe(ctx context.Context, _ *core.Call, in subscribeIn, emit func(message) error) error {
	if in.Topic == "" {
		in.Topic = "#"
	}
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 60000
	}
	if in.TimeoutMS < 1 || in.TimeoutMS > 3600000 || in.Count < 0 {
		return core.BadInput("timeout_ms must be 1 to 3600000, and count not negative.")
	}
	sub := subscriber{messages: make(chan message, 1000), end: make(chan *core.Error, 1)}
	d.mu.Lock()
	now := state{session: d.session}
	if d.session != nil {
		now.broker = d.session.broker
	}
	s, stopped := now.session, now.stopped() // from one look, so that a broker that is ready a moment later is no success
	if stopped == nil {
		d.nextSub++
		d.subs[d.nextSub] = sub
	}
	id := d.nextSub
	d.mu.Unlock()
	if stopped != nil {
		return stopped
	}
	defer func() {
		d.mu.Lock()
		delete(d.subs, id)
		d.mu.Unlock()
	}()
	timer := time.NewTimer(time.Duration(in.TimeoutMS) * time.Millisecond)
	defer timer.Stop()
	n := 0
	pass := func(m message) error {
		if !matches(in.Topic, m.Topic) {
			return nil
		}
		n++
		return emit(m)
	}
	// last delivers what has come, and then says why there will be no more.
	last := func(e *core.Error) error {
		for in.Count == 0 || n < in.Count {
			select {
			case m := <-sub.messages:
				if err := pass(m); err != nil {
					return err
				}
			default:
				return e
			}
		}
		return nil
	}
	for in.Count == 0 || n < in.Count {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return nil
		case m := <-sub.messages:
			if err := pass(m); err != nil {
				return err
			}
		case e := <-sub.end:
			return last(e)
		case <-s.ended: // also when the broker was stopped before; a later start is on this access point too
			select {
			case <-s.done: // it has stopped, so nothing more comes in
			case <-time.After(5 * time.Second):
			}
			return last(core.Fail("mqtt_failed", "The access point ended, and the broker with it."))
		}
	}
	return nil
}

// Operations implements core.Driver.
func (d *Driver) Operations() []core.Operation {
	return []core.Operation{
		core.Op("mqtt.start", "Start the broker for the board and the agent. Needs the jig's access point.", d.start, core.Hold),
		core.Op("mqtt.stop", "Stop the broker, such as to test that the board reconnects.", d.stopOp, core.Hold),
		core.Op("mqtt.status", "Report whether the broker runs, its addresses and the clients connected.", d.status),
		core.Op("mqtt.publish", "Publish a message on the broker.", d.publish, core.Hold),
		core.StreamOp("mqtt.subscribe", "Receive the messages on a topic filter as they arrive, until a count or a time limit. It goes on through mqtt.stop and a restart, and ends with an error when the broker fails or the access point ends.", d.subscribe),
	}
}

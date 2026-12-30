package mqtt

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/listen"
	"github.com/jescarri/electro-bench/internal/proc"
)

// session is what an agent started: the broker with its users on one access point, until it is stopped. The broker's process
// may be replaced meanwhile. Whoever ends a session cancels ctx before taking the driver's change, so that nothing in the
// session, such as a restart, keeps change for long.
type session struct {
	in     startIn
	ap     netip.Addr
	ended  <-chan struct{} // closes when the access point ends
	ctx    context.Context
	cancel context.CancelCauseFunc
	done   chan struct{} // closed when the session is over and its broker has stopped

	// The rest is guarded by the driver's mu.
	broker      *broker // nil while it starts or restarts
	unreachable bool    // the agent's side has no address
}

// broker is one mosquitto process with the jig's own client.
type broker struct {
	child    *proc.Child
	board    netip.AddrPort
	agent    netip.AddrPort // not valid while the agent's side has no address
	password string         // of the jig's own client
	id       string         // of the jig's own client; the broker's log shows it, but no other client learns it
	ctx      context.Context
	cancel   context.CancelFunc
	kept     chan struct{} // closed when keep has ended

	mu      sync.Mutex
	client  paho.Client
	clients map[string]clientInfo
}

var (
	errStopped = errors.New("the broker was stopped")
	errNoAP    = errors.New("the access point ended")
)

func (d *Driver) newSession(in startIn, ap netip.Addr, ended <-chan struct{}) *session {
	s := &session{in: in, ap: ap, ended: ended, done: make(chan struct{})}
	s.ctx, s.cancel = context.WithCancelCause(d.ctx)
	go func() {
		select {
		case <-ended:
			s.cancel(errNoAP)
		case <-s.ctx.Done():
		}
	}()
	return s
}

// interrupt makes whatever a session does at the moment end soon. It does not wait.
func (d *Driver) interrupt() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session != nil {
		d.session.cancel(errStopped)
	}
}

// current says whether a session is still the driver's.
func (d *Driver) current(s *session) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.session == s
}

// stop ends the session, if there is one. Called with change held.
func (d *Driver) stop(why string) bool {
	d.mu.Lock()
	s := d.session
	d.session, d.trouble = nil, ""
	d.mu.Unlock()
	if s == nil {
		return false
	}
	s.cancel(errStopped)
	s.broker.stop()
	close(s.done)
	d.event("stopped", map[string]any{"why": why})
	return true
}

// watch follows a session until it ends: the access point, the broker's process and the address of the agent's side.
func (d *Driver) watch(s *session) {
	tick := time.NewTicker(d.opts.Poll)
	defer tick.Stop()
	for {
		d.mu.Lock()
		b := s.broker
		d.mu.Unlock()
		var died <-chan struct{}
		if b != nil { // without one, a restart was cut short
			died = b.child.Done()
		}
		select {
		case <-s.ctx.Done():
			if errors.Is(context.Cause(s.ctx), errNoAP) {
				d.change.Lock()
				defer d.change.Unlock()
				if d.current(s) {
					d.stop("access_point_ended")
				}
			}
			return // whoever canceled it stops the broker
		case <-died:
			d.change.Lock()
			defer d.change.Unlock()
			switch {
			case !d.current(s): // whoever ended it stopped the broker
			case errors.Is(context.Cause(s.ctx), errNoAP): // both at about the same time
				d.stop("access_point_ended")
			case s.ctx.Err() == nil:
				d.failed(s, "failed", core.Fail("mqtt_failed", "mosquitto ended by itself: %s", b.child.Why()))
			}
			return
		case <-tick.C:
			if b != nil && !d.followAddress(s, b) {
				return
			}
		}
	}
}

// failed ends a session whose broker is gone, and tells the subscribers. Called with change held.
func (d *Driver) failed(s *session, event string, e *core.Error) {
	d.event(event, map[string]any{"reason": e.Reason})
	if b := s.broker; b != nil { // the last messages may still be on their way in
		for end := time.Now().Add(500 * time.Millisecond); b.connected() && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		}
	}
	d.stop("failed")
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lastError = e
	if event != "failed" {
		d.trouble = e.Reason
	}
	for _, sub := range d.subs {
		select {
		case sub.end <- e:
		default:
		}
	}
}

// followAddress restarts the broker when the interface of the agent's side has another address. An address that is still there
// is kept, and without any the broker goes on for the board. It returns false when the session is over.
func (d *Driver) followAddress(s *session, b *broker) bool {
	host, _, err := net.SplitHostPort(d.opts.AgentListen)
	if err != nil || net.ParseIP(host) != nil {
		return true
	}
	look := func(old net.IP) net.IP {
		ips, err := d.opts.Addresses(host)
		if err != nil {
			return nil
		}
		return listen.Next(ips, old)
	}
	old := net.IP(b.agent.Addr().AsSlice())
	next := look(old)
	d.mu.Lock()
	s.unreachable = next == nil
	d.mu.Unlock()
	if next == nil || next.Equal(old) {
		return true
	}

	d.change.Lock()
	defer d.change.Unlock()
	if !d.current(s) || s.ctx.Err() != nil {
		return true // the caller sees why
	}
	d.mu.Lock()
	s.broker = nil
	d.mu.Unlock()
	b.stop()
	was := "none"
	if old != nil {
		was = old.String()
	}
	var why string
	var fresh *broker
	for again := true; ; {
		why = fmt.Sprintf("%s has a new address, %s instead of %s", host, next, was)
		if next.Equal(old) {
			why = fmt.Sprintf("%s lost its address, %s, for a moment", host, old)
		}
		if next == nil {
			why = fmt.Sprintf("%s got a new address and lost it again, so it has no address now; the broker runs for the board only", host)
		}
		if fresh, err = d.startBroker(s.ctx, s, d.agentAt(next)); err == nil || s.ctx.Err() != nil {
			break
		}
		// The address may have gone meanwhile. The board gets its broker back all the same.
		now := look(next)
		if now.Equal(next) {
			if !again {
				break
			}
			again = false // it may have been away for a moment only
			continue
		}
		next, again = now, true
	}
	d.mu.Lock()
	s.broker, s.unreachable = fresh, next == nil // the broker also when it failed, so that stop finds none
	d.mu.Unlock()
	switch {
	case s.ctx.Err() != nil:
		return true
	case err != nil:
		d.failed(s, "restart_failed", core.Fail("mqtt_failed", "%s, and the broker did not start again there: %v", why, err))
		return false
	}
	data := map[string]any{"reason": why, "note": "All clients were disconnected, and retained messages and sessions are lost."}
	if fresh.agent.IsValid() {
		data["agent"] = fresh.agent.String()
	}
	d.event("restarted", data)
	return true
}

// agentAt is the agent's side on an address of its interface; not valid without one.
func (d *Driver) agentAt(ip net.IP) netip.AddrPort {
	at, err := resolve(d.opts.AgentListen, func(string) ([]net.IP, error) {
		if ip == nil {
			return nil, nil
		}
		return []net.IP{ip}, nil
	})
	if err != nil {
		return netip.AddrPort{}
	}
	return at
}

// startBroker starts mosquitto for a session, and the jig's own client. Without a valid agent address there is no agent's side.
// It ends early when ctx or the session does.
func (d *Driver) startBroker(ctx context.Context, s *session, agent netip.AddrPort) (started *broker, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	if err := os.MkdirAll(d.opts.Dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(d.opts.Dir, 0o700); err != nil {
		return nil, err
	}
	b := &broker{board: netip.AddrPortFrom(s.ap, uint16(d.opts.BoardPort)), agent: agent, password: rand.Text(),
		id: "jig-" + rand.Text(), kept: make(chan struct{}), clients: map[string]clientInfo{}}
	b.ctx, b.cancel = context.WithCancel(s.ctx)
	defer func() {
		if err != nil {
			b.cancel()
		}
	}()
	internal := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(d.opts.InternalPort))
	listeners := []listener{{"board", b.board, ""}, {"agent", agent, ""}, {"internal", internal, ""}}
	users := []struct{ user, password string }{{s.in.BoardUser, s.in.BoardPassword}, {s.in.AgentUser, s.in.AgentPassword}, {internalUser, b.password}}
	for i := range listeners {
		line, err := passwordLine(users[i].user, users[i].password)
		if err != nil {
			return nil, err
		}
		listeners[i].password = filepath.Join(d.opts.Dir, listeners[i].name+".passwd")
		if err := os.WriteFile(listeners[i].password, []byte(line), 0o600); err != nil {
			return nil, err
		}
	}
	conf := filepath.Join(d.opts.Dir, "mosquitto.conf")
	if !agent.IsValid() {
		listeners = slices.DeleteFunc(listeners, func(l listener) bool { return l.name == "agent" })
	}
	if err := os.WriteFile(conf, []byte(config(listeners, os.Geteuid() == 0)), 0o600); err != nil {
		return nil, err
	}
	b.child = proc.StartExact(d.ctx, "mosquitto", d.opts.Mosquitto, []string{"-c", conf}, b.line(d), brokerRunning.MatchString)
	if err := b.child.Wait(ctx, 10*time.Second); err != nil {
		return nil, err
	}
	client, lost, err := d.connect(ctx, b)
	if err != nil {
		b.child.Stop()
		return nil, err
	}
	b.client = client
	go d.keep(b, lost)
	return b, nil
}

// stop ends the broker's process and the jig's client. It may be nil.
func (b *broker) stop() {
	if b == nil {
		return
	}
	b.cancel()
	<-b.kept
	b.client.Disconnect(100)
	b.child.Stop()
}

// connected says whether the jig's own client is connected.
func (b *broker) connected() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.client.IsConnectionOpen()
}

const clientLimit = 3 * time.Second // for connecting the jig's own client, with its subscription

// connect connects the jig's own client and subscribes to everything. lost gets the reason when the connection breaks.
func (d *Driver) connect(ctx context.Context, b *broker) (client paho.Client, lost <-chan error, err error) {
	ctx, cancel := context.WithTimeoutCause(ctx, clientLimit, fmt.Errorf("no answer from the broker within %s", clientLimit))
	defer cancel()
	broken := make(chan error, 1)
	client = paho.NewClient(paho.NewClientOptions().AddBroker("tcp://" + d.opts.Internal).SetClientID(b.id).
		SetUsername(internalUser).SetPassword(b.password).SetCleanSession(true).
		// paho's own way to reconnect reports success for messages that it drops, and sends others after an error.
		SetAutoReconnect(false).
		SetConnectTimeout(clientLimit).SetOrderMatters(true).
		SetConnectionLostHandler(func(_ paho.Client, err error) { broken <- err }))
	if err := wait(ctx, client.Connect(), clientLimit); err != nil {
		client.Disconnect(0)
		return nil, nil, fmt.Errorf("the jig's own client cannot connect: %w", err)
	}
	if err := wait(ctx, client.Subscribe("#", 1, func(_ paho.Client, m paho.Message) { d.received(m) }), clientLimit); err != nil {
		client.Disconnect(0)
		return nil, nil, fmt.Errorf("the jig's own client cannot subscribe: %w", err)
	}
	return client, broken, nil
}

// keep connects the jig's own client again when it loses the broker, and puts the gap on the timeline.
func (d *Driver) keep(b *broker, lost <-chan error) {
	defer close(b.kept)
	// over says whether the broker itself is stopping or dead, within a time.
	over := func(within time.Duration) bool {
		t := time.NewTimer(within)
		defer t.Stop()
		select {
		case <-b.ctx.Done():
			return true
		case <-b.child.Done():
			return true
		case <-t.C:
			return false
		}
	}
	for {
		var why error
		select {
		case <-b.ctx.Done():
			return
		case why = <-lost:
		}
		since := time.Now()
		if over(200 * time.Millisecond) { // a dead broker is reported by itself
			return
		}
		d.event("jig_client_lost", map[string]any{"reason": why.Error()})
		for pause := 50 * time.Millisecond; ; pause = min(2*pause, 2*time.Second) { // with clientLimit, at most 5 s between tries
			client, again, err := d.connect(b.ctx, b)
			if err == nil {
				b.mu.Lock()
				b.client = client
				b.mu.Unlock()
				lost = again
				break
			}
			if over(pause) {
				return
			}
		}
		d.event("jig_client_back", map[string]any{"gap_ms": time.Since(since).Milliseconds(),
			"note": "Messages from the time between may be missing on the timeline. Retained ones came again."})
	}
}

// wait waits for paho to finish something.
func wait(ctx context.Context, t paho.Token, limit time.Duration) error {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-t.Done():
		return t.Error()
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		return fmt.Errorf("no answer from the broker within %s", limit)
	}
}

package mqtt_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/mqtt"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// slowBroker is a mosquitto that waits, while the file "hold" is there, before it starts.
type slowBroker struct {
	t   *testing.T
	dir string
}

func newSlowBroker(t *testing.T) *slowBroker {
	t.Helper()
	s := &slowBroker{t: t, dir: t.TempDir()}
	script := fmt.Sprintf("#!/bin/sh\ntouch %[1]s/begun\nwhile [ -e %[1]s/hold ]; do sleep 0.01; done\nexec %[2]s \"$@\"\n", s.dir, mosquitto(t))
	if err := os.WriteFile(s.program(), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *slowBroker) program() string { return filepath.Join(s.dir, "slow.sh") }

func (s *slowBroker) hold() {
	s.t.Helper()
	_ = os.Remove(filepath.Join(s.dir, "begun"))
	if err := os.WriteFile(filepath.Join(s.dir, "hold"), nil, 0o600); err != nil {
		s.t.Fatal(err)
	}
}

func (s *slowBroker) free() { _ = os.Remove(filepath.Join(s.dir, "hold")) }

func (s *slowBroker) waitBegun() {
	s.t.Helper()
	jigtest.Eventually(s.t, "the broker is starting", func() bool { _, err := os.Stat(filepath.Join(s.dir, "begun")); return err == nil })
}

func TestTheAccessPointEndingWhileTheBrokerStartsEndsTheStart(t *testing.T) {
	for _, again := range []bool{false, true} {
		slow := newSlowBroker(t)
		b := startBenchWith(t, func(o *mqtt.Options) { o.Mosquitto = slow.program() })
		b.Observe("fakeap.on", "", nil)
		slow.hold()
		got := make(chan jigtest.Reply, 1)
		go func() { got <- b.Op("mqtt.start", startInput) }()
		slow.waitBegun()
		b.Observe("fakeap.off", "", nil)
		if again {
			b.Observe("fakeap.on", "", nil)
		}
		slow.free()
		r := <-got
		if r.OK || r.Status != 503 || r.Error.Code != "mqtt_failed" || !strings.Contains(r.Error.Reason, "access point") {
			t.Errorf("on again %v: %d %s", again, r.Status, r.Body)
		}
		if pid := findBroker(b.dir); pid != 0 {
			t.Errorf("on again %v: a broker runs", again)
		}
		if again {
			b.Observe("mqtt.start", startInput, nil) // on the new one it works
		}
	}
}

// relay stands between the jig's own client and the broker.
type relay struct {
	l  net.Listener
	to string

	mu     sync.Mutex
	refuse bool
	conns  []net.Conn
}

func newRelay(t *testing.T, to string) *relay {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &relay{l: l, to: to}
	t.Cleanup(func() { _ = l.Close(); r.cut(true) })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			r.mu.Lock()
			out, err := net.Dial("tcp", r.to)
			if r.refuse || err != nil {
				_ = c.Close()
			} else {
				r.conns = append(r.conns, c, out)
				go func() { _, _ = io.Copy(out, c); _ = out.Close(); _ = c.Close() }()
				go func() { _, _ = io.Copy(c, out); _ = out.Close(); _ = c.Close() }()
			}
			r.mu.Unlock()
		}
	}()
	return r
}

// cut breaks the connections, and refuses new ones if refuse is set.
func (r *relay) cut(refuse bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refuse = refuse
	for _, c := range r.conns {
		_ = c.Close()
	}
	r.conns = nil
}

func (r *relay) let() { r.mu.Lock(); defer r.mu.Unlock(); r.refuse = false }

func startRelayed(t *testing.T) (*bench, *relay) {
	t.Helper()
	var r *relay
	b := startBenchWith(t, func(o *mqtt.Options) {
		r = newRelay(t, fmt.Sprintf("127.0.0.1:%d", o.InternalPort))
		o.Internal = r.l.Addr().String()
	})
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	return b, r
}

func events(b *bench, typ string) (list []event) {
	for _, e := range mqttEvents(b.Jig, b.Run) {
		if e.Type == typ {
			list = append(list, e)
		}
	}
	return list
}

type mqttStatus struct {
	Running   bool
	Agent     string
	Connected *bool `json:"jig_client_connected"`
	Reachable *bool `json:"agent_reachable"`
	Clients   []struct{ ID, User string }
	LastError *struct{ Code, Reason string } `json:"last_error"`
}

func (b *bench) status() (s mqttStatus) { b.T.Helper(); b.Observe("mqtt.status", "", &s); return s }

// health returns what the jig says about its MQTT part.
func (b *bench) health() core.Health {
	b.T.Helper()
	var out struct {
		Parts []struct {
			Name string
			core.Health
		}
	}
	b.Observe("health", "", &out)
	for _, p := range out.Parts {
		if p.Name == "mqtt" {
			return p.Health
		}
	}
	b.T.Fatal("no part mqtt")
	return core.Health{}
}

func is(b *bool, want bool) bool { return b != nil && *b == want }

func TestTheJigsClientReconnectsAndTheGapIsOnTheTimeline(t *testing.T) {
	b, r := startRelayed(t)
	board, err := connect(t, b.board, "board", "board-secret-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	board.Publish("state", 1, true, "kept").Wait()
	waitEvent(b.Jig, "message", nil)
	for round := 1; round <= 2; round++ {
		r.cut(true)
		waitEvent(b.Jig, "jig_client_lost", func(event) bool { return len(events(b, "jig_client_lost")) == round })
		time.Sleep(300 * time.Millisecond)
		r.let()
		waitEvent(b.Jig, "jig_client_back", func(event) bool { return len(events(b, "jig_client_back")) == round })
		back := events(b, "jig_client_back")[round-1].Data
		if gap, _ := back["gap_ms"].(float64); gap < 250 || gap > 5000 || !strings.Contains(fmt.Sprint(back["note"]), "missing") {
			t.Errorf("%v", back)
		}
		topic := fmt.Sprint("after/", round)
		board.Publish(topic, 1, false, "x").Wait()
		waitEvent(b.Jig, "message", func(e event) bool { return e.Data["topic"] == topic })
		b.Observe("mqtt.publish", `{"topic":"from-jig","payload":"y"}`, nil)
	}
	waitEvent(b.Jig, "message", func(e event) bool { return e.Data["topic"] == "state" && e.Data["retained"] == true })
	b.Observe("mqtt.stop", "", nil)
	time.Sleep(700 * time.Millisecond)
	if lost, back := len(events(b, "jig_client_lost")), len(events(b, "jig_client_back")); lost != 2 || back != 2 {
		t.Errorf("a deliberate stop: %d lost, %d back", lost, back)
	}
}

func TestADeadBrokerIsNotALostClient(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	_ = syscall.Kill(brokerPID(t, b.dir), syscall.SIGKILL)
	waitEvent(b.Jig, "failed", nil)
	time.Sleep(700 * time.Millisecond)
	if n := len(events(b, "jig_client_lost")) + len(events(b, "jig_client_back")); n != 0 {
		t.Errorf("%d events of the client", n)
	}
	if s := b.status(); s.Running || s.LastError == nil {
		t.Errorf("%+v", s)
	}
}

func TestWhileTheJigsClientIsGoneTheJigSaysSo(t *testing.T) {
	b, r := startRelayed(t)
	if s := b.status(); !is(s.Connected, true) || b.health().Reason != "" {
		t.Errorf("at the start: %+v %+v", s, b.health())
	}
	r.cut(true)
	jigtest.Eventually(t, "the status says that the client is gone", func() bool { return is(b.status().Connected, false) })
	if h := b.health(); !strings.Contains(h.Reason, "client") || h.Detail["jig_client_connected"] != false {
		t.Errorf("health %+v", h)
	}
	for _, qos := range []int{0, 1} {
		if p := b.Op("mqtt.publish", fmt.Sprintf(`{"topic":"x","payload":"y","qos":%d}`, qos)); p.OK || p.Status != 503 {
			t.Errorf("publish: %d %s", p.Status, p.Body)
		}
	}
	r.let()
	jigtest.Eventually(t, "it is back", func() bool { return is(b.status().Connected, true) && b.health().Reason == "" })
	b.Observe("mqtt.publish", `{"topic":"x","payload":"y"}`, nil)
}

type streamed struct {
	OK       bool
	Observed struct{ Topic, Payload string }
	Error    struct{ Code, Reason string }
}

// rest reads a stream to its end.
func rest(t *testing.T, lines <-chan string) (list []streamed) {
	t.Helper()
	for limit := time.After(8 * time.Second); ; {
		select {
		case l, ok := <-lines:
			if !ok {
				return list
			}
			var s streamed
			if err := json.Unmarshal([]byte(l), &s); err != nil {
				t.Fatalf("%s: %v", l, err)
			}
			if s.OK || s.Error.Code != "" { // not a heartbeat
				list = append(list, s)
			}
		case <-limit:
			t.Fatalf("the stream did not end; it had %+v", list)
		}
	}
}

// listening starts an mqtt.subscribe and publishes the first message, with which the answer begins.
func listening(t *testing.T, b *bench) <-chan string {
	t.Helper()
	go func() {
		waitSubscribed(t, b)
		b.Op("mqtt.publish", `{"topic":"m","payload":"first"}`)
	}()
	lines, stop := b.Stream("mqtt.subscribe", `{"topic":"m","timeout_ms":20000}`)
	t.Cleanup(stop)
	return lines
}

func TestASubscriberGetsWhatThereIsAndThenTheReason(t *testing.T) {
	for name, end := range map[string]func(*bench){
		"the broker dies":       func(b *bench) { _ = syscall.Kill(findBroker(b.dir), syscall.SIGKILL) },
		"the access point ends": func(b *bench) { b.Observe("fakeap.off", "", nil) },
	} {
		t.Run(name, func(t *testing.T) {
			b := startBench(t)
			b.Observe("fakeap.on", "", nil)
			b.Observe("mqtt.start", startInput, nil)
			lines := listening(t, b)
			for i := range 200 {
				b.Observe("mqtt.publish", fmt.Sprintf(`{"topic":"m","payload":"%d","qos":1}`, i), nil)
			}
			waitEvent(b.Jig, "message", func(e event) bool { return e.Data["payload"] == "199" })
			end(b)
			got := rest(t, lines)
			if len(got) != 202 {
				t.Fatalf("%d lines, want 201 messages and an error", len(got))
			}
			if last := got[201]; last.OK || last.Error.Code != "mqtt_failed" || got[200].Observed.Payload != "199" {
				t.Errorf("the end is %+v", got[200:])
			}
		})
	}
}

func TestASubscriberSurvivesAStop(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	lines := listening(t, b)
	<-lines
	b.Observe("mqtt.stop", "", nil)
	time.Sleep(100 * time.Millisecond)
	b.Observe("mqtt.start", startInput, nil)
	b.Observe("mqtt.publish", `{"topic":"m","payload":"second"}`, nil)
	select {
	case l := <-lines:
		if !strings.Contains(l, "second") {
			t.Errorf("got %s", l)
		}
	case <-time.After(5 * time.Second):
		t.Error("got nothing")
	}
}

// as connects with an ID of its own.
func as(t *testing.T, addr, id, user, password string) (paho.Client, error) {
	t.Helper()
	c := paho.NewClient(paho.NewClientOptions().AddBroker("tcp://" + addr).SetClientID(id).SetUsername(user).SetPassword(password).SetAutoReconnect(false))
	tok := c.Connect()
	if !tok.WaitTimeout(5 * time.Second) {
		return nil, fmt.Errorf("no answer")
	}
	if tok.Error() == nil {
		t.Cleanup(func() { c.Disconnect(0) })
	}
	return c, tok.Error()
}

func TestAnyClientIDIsShownAndNoneSpeaksForAnother(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	if _, err := as(t, b.agent, "victim", "agent", "agent-secret-2"); err != nil {
		t.Fatal(err)
	}
	// mosquitto cuts the lines of its log at 999 bytes, so of a long ID only the start is known. What stands before the cut
	// may look like the end of a line.
	long := strings.Repeat("long", 16000)
	pad := func(text string) string { return text + strings.Repeat(" ", 2000) }
	cutAfter := func(start, id, end string) string {
		return id + strings.Repeat("a", 999-len(start+id+end)) + end + "and more"
	}
	ids := []string{"with a space", "x (p2, c1, k60, u'agent')", "victim closed its connection", "victim disconnected due to protocol error",
		"victim disconnected: Success", "jig-internal", "é \"quoted\"", long, pad("victim closed its connection."),
		pad("x (p2, c1, k60, u'jig-internal')."), cutAfter("Client ", "victim disconnected: ", "."), "ends in spaces  ", "the last one"}
	for _, id := range ids {
		c, err := as(t, b.board, id, "board", "board-secret-1")
		if err != nil {
			t.Fatalf("%.40q: %v", id, err)
		}
		shown := func(e event) bool {
			client, _ := e.Data["client"].(string)
			if len(id) > 900 {
				return len(client) > 900 && strings.HasPrefix(id, client)
			}
			return client == id
		}
		waitEvent(b.Jig, "client_connected", func(e event) bool { return shown(e) && (len(id) > 900 || e.Data["user"] == "board") })
		if s := b.status(); len(s.Clients) != 2 {
			t.Errorf("%.40q: %d clients", id, len(s.Clients))
		}
		c.Disconnect(20)
		waitEvent(b.Jig, "client_disconnected", shown)
	}
	for _, id := range []string{"victim", "victim closed its connection", "victim disconnected: Success", pad("victim closed its connection.")} { // refused
		if _, err := as(t, b.board, id, "board", "wrong"); err == nil {
			t.Fatal("it is not refused")
		}
	}
	b.Observe("mqtt.publish", `{"topic":"still","payload":"here"}`, nil) // the jig's own client is there
	time.Sleep(100 * time.Millisecond)
	for _, e := range events(b, "client_disconnected") {
		if e.Data["client"] == "victim" {
			t.Errorf("the victim appears to disconnect: %v", e.Data)
		}
	}
	if s := b.status(); len(s.Clients) != 1 || s.Clients[0].ID != "victim" {
		t.Errorf("%d clients: %+v", len(s.Clients), s.Clients)
	}
	// A second connection with the same ID takes the place of the first.
	c, err := as(t, b.agent, "victim", "agent", "agent-secret-2")
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(b.Jig, "client_connected", func(event) bool { return len(b.status().Clients) == 1 })
	c.Disconnect(20)
	jigtest.Eventually(t, "both are gone", func() bool { return len(b.status().Clients) == 0 })
}

// eth is an interface whose addresses change.
type eth struct{ now atomic.Pointer[[]net.IP] }

func (e *eth) set(ips ...string) {
	var list []net.IP
	for _, ip := range ips {
		list = append(list, net.ParseIP(ip))
	}
	e.now.Store(&list)
}

func startOnEth(t *testing.T, change func(*mqtt.Options)) (*bench, *eth) {
	t.Helper()
	e := &eth{}
	e.set("127.0.0.1")
	b := startBenchWith(t, func(o *mqtt.Options) {
		_, port, _ := net.SplitHostPort(o.AgentListen)
		o.AgentListen = "eth9:" + port
		o.Addresses = func(name string) ([]net.IP, error) {
			if name != "eth9" {
				return nil, fmt.Errorf("asked for %s", name)
			}
			return *e.now.Load(), nil
		}
		o.Poll = 10 * time.Millisecond
		if change != nil {
			change(o)
		}
	})
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	return b, e
}

func (b *bench) agentAt(ip string) string {
	_, port, _ := net.SplitHostPort(b.agent)
	return net.JoinHostPort(ip, port)
}

func TestANewAddressRestartsTheBroker(t *testing.T) {
	b, e := startOnEth(t, nil)
	var connects atomic.Int32
	board, err := connect(t, b.board, "board", "board-secret-1", func() { connects.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	lines := listening(t, b)
	<-lines
	e.set("127.0.0.5", "127.0.0.1") // the one in use is still there
	time.Sleep(100 * time.Millisecond)
	if n := len(events(b, "restarted")); n != 0 {
		t.Fatal("it restarted although its address is still there")
	}
	e.set("127.0.0.2")
	waitEvent(b.Jig, "restarted", func(ev event) bool {
		text := fmt.Sprint(ev.Data)
		return ev.Data["agent"] == b.agentAt("127.0.0.2") && strings.Contains(text, "address") && strings.Contains(text, "etained")
	})
	if _, err := connect(t, b.agentAt("127.0.0.2"), "agent", "agent-secret-2", nil); err != nil {
		t.Errorf("the agent at the new address: %v", err)
	}
	if _, err := connect(t, b.agent, "agent", "agent-secret-2", nil); err == nil {
		t.Error("the old address still answers")
	}
	jigtest.Eventually(t, "the board is back", func() bool { return connects.Load() == 2 && board.IsConnectionOpen() })
	if s := b.status(); !s.Running || s.Agent != b.agentAt("127.0.0.2") || !is(s.Reachable, true) || !is(s.Connected, true) {
		t.Errorf("%+v", s)
	}
	board.Publish("m", 1, false, "after the restart").Wait()
	select {
	case l := <-lines:
		if !strings.Contains(l, "after the restart") {
			t.Errorf("the subscriber got %s", l)
		}
	case <-time.After(5 * time.Second):
		t.Error("the subscriber got nothing")
	}
	for _, typ := range []string{"stopped", "failed", "jig_client_lost"} {
		if len(events(b, typ)) != 0 {
			t.Errorf("a restart gives the event %s", typ)
		}
	}
	b.Observe("mqtt.stop", "", nil)
	if findBroker(b.dir) != 0 {
		t.Error("it does not stop")
	}
}

func TestAFailedRestartIsReported(t *testing.T) {
	b, e := startOnEth(t, nil)
	lines := listening(t, b)
	e.set("192.0.2.1") // not an address of this machine
	waitEvent(b.Jig, "restart_failed", func(ev event) bool { return ev.Data["reason"] != nil })
	if got := rest(t, lines); got[len(got)-1].Error.Code != "mqtt_failed" {
		t.Errorf("the subscriber got %+v", got)
	}
	if s := b.status(); s.Running || s.LastError == nil || !strings.Contains(s.LastError.Reason, "address") {
		t.Errorf("%+v", s)
	}
	if h := b.health(); !strings.Contains(h.Reason, "address") {
		t.Errorf("%+v", h)
	}
	e.set("127.0.0.1")
	b.Observe("mqtt.start", startInput, nil)
	if s := b.status(); s.LastError != nil || b.health().Reason != "" {
		t.Errorf("after a new start: %+v %+v", s, b.health())
	}
}

func TestWithoutAnAddressTheBrokerKeepsRunning(t *testing.T) {
	b, e := startOnEth(t, nil)
	board, err := connect(t, b.board, "board", "board-secret-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := findBroker(b.dir)
	e.set()
	jigtest.Eventually(t, "the status says so", func() bool { return is(b.status().Reachable, false) })
	if h := b.health(); !strings.Contains(h.Reason, "eth9") || h.Detail["agent_reachable"] != false {
		t.Errorf("%+v", h)
	}
	if tok := board.Publish("m", 1, false, "x"); !tok.WaitTimeout(time.Second) || tok.Error() != nil {
		t.Errorf("the board: %v", tok.Error())
	}
	e.set("127.0.0.1")
	jigtest.Eventually(t, "it is reachable again", func() bool { return is(b.status().Reachable, true) && b.health().Reason == "" })
	if findBroker(b.dir) != pid || len(events(b, "restarted")) != 0 {
		t.Error("it restarted")
	}
	e.set()
	b.Observe("mqtt.stop", "", nil)
	if r := b.Op("mqtt.start", startInput); r.OK || r.Status != 503 {
		t.Errorf("a start without an address: %s", r.Body)
	}
}

func TestARestartDoesNotHoldUpTheSafeState(t *testing.T) {
	for name, end := range map[string]func(*bench){
		"the run ends":          func(b *bench) { b.Op("hold.release", "") },
		"mqtt.stop":             func(b *bench) { b.Op("mqtt.stop", "") },
		"the access point ends": func(b *bench) { b.Op("fakeap.off", "") },
	} {
		t.Run(name, func(t *testing.T) {
			slow := newSlowBroker(t)
			b, e := startOnEth(t, func(o *mqtt.Options) { o.Mosquitto = slow.program() })
			slow.hold()
			e.set("127.0.0.2")
			slow.waitBegun()
			if s := b.status(); s.Running {
				t.Errorf("during the restart: %+v", s)
			}
			start := time.Now()
			end(b)
			jigtest.Eventually(t, "no broker", func() bool { return findBroker(b.dir) == 0 })
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("it took %s", took)
			}
			slow.free()
			time.Sleep(200 * time.Millisecond)
			if findBroker(b.dir) != 0 {
				t.Error("a broker runs afterwards")
			}
			var out struct{ Events []struct{ event } }
			b.Observe("run.timeline", fmt.Sprintf(`{"run":%q,"limit":1000}`, b.Run), &out)
			for _, ev := range out.Events {
				if ev.Type == "restarted" || ev.Type == "restart_failed" || (ev.Type == "safe_state" && ev.Data["safe"] != true) {
					t.Errorf("the timeline has %+v", ev)
				}
			}
		})
	}
}

// The interface shows a new address and loses it while the broker restarts for it.
func TestAnAddressThatGoesDuringTheRestartLeavesTheBoardItsBroker(t *testing.T) {
	var flap atomic.Bool
	b, e := startOnEth(t, func(o *mqtt.Options) {
		now := o.Addresses
		o.Addresses = func(name string) ([]net.IP, error) {
			if flap.CompareAndSwap(true, false) {
				return []net.IP{net.ParseIP("192.0.2.1")}, nil // seen once; this machine does not have it
			}
			return now(name)
		}
	})
	lines := listening(t, b)
	<-lines
	e.set()
	jigtest.Eventually(t, "it has no address", func() bool { return is(b.status().Reachable, false) })
	flap.Store(true)
	waitEvent(b.Jig, "restarted", func(ev event) bool { return strings.Contains(fmt.Sprint(ev.Data["reason"]), "no address") })
	if s := b.status(); !s.Running || !is(s.Reachable, false) || s.Agent != "" {
		t.Errorf("%+v", s)
	}
	if h := b.health(); !strings.Contains(h.Reason, "eth9") {
		t.Errorf("%+v", h)
	}
	board, err := connect(t, b.board, "board", "board-secret-1", nil)
	if err != nil {
		t.Fatalf("the board has no broker: %v", err)
	}
	board.Publish("m", 1, false, "from the board").Wait()
	select {
	case l := <-lines:
		if !strings.Contains(l, "from the board") {
			t.Errorf("the subscriber got %s", l)
		}
	case <-time.After(5 * time.Second):
		t.Error("the subscriber got nothing")
	}
	e.set("127.0.0.3")
	waitEvent(b.Jig, "restarted", func(ev event) bool { return ev.Data["agent"] == b.agentAt("127.0.0.3") })
	if _, err := connect(t, b.agentAt("127.0.0.3"), "agent", "agent-secret-2", nil); err != nil {
		t.Errorf("the agent at the new address: %v", err)
	}
	if n := len(events(b, "restart_failed")); n != 0 {
		t.Errorf("%d failed restarts", n)
	}
}

func TestABrokerThatDiesWithItsAccessPointIsGone(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	// While a second start is under way, the jig cannot act on what happens to the first broker.
	b.Observe("fakeap.slow", "", nil)
	second := make(chan jigtest.Reply, 1)
	go func() { second <- b.Op("mqtt.start", startInput) }()
	time.Sleep(100 * time.Millisecond)
	_ = syscall.Kill(brokerPID(t, b.dir), syscall.SIGKILL)
	time.Sleep(100 * time.Millisecond)
	b.Observe("fakeap.off", "", nil)
	if r := <-second; r.OK {
		t.Errorf("the second start: %s", r.Body)
	}
	jigtest.Eventually(t, "the status says that no broker runs", func() bool { return !b.status().Running })
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
}

func TestARestartIsInTheStatusAndTheHealth(t *testing.T) {
	slow := newSlowBroker(t)
	b, e := startOnEth(t, func(o *mqtt.Options) { o.Mosquitto = slow.program() })
	slow.hold()
	e.set("127.0.0.2")
	slow.waitBegun()
	starting := func() bool {
		var s struct{ Running, Starting bool }
		b.Observe("mqtt.status", "", &s)
		return s.Starting && !s.Running
	}
	if !starting() {
		t.Error("the status does not say that the broker is starting")
	}
	if h := b.health(); !strings.Contains(h.Reason, "starting") {
		t.Errorf("%+v", h)
	}
	slow.free()
	waitEvent(b.Jig, "restarted", nil)
	if starting() || b.health().Reason != "" {
		t.Error("it still says so afterwards")
	}
	b.Observe("mqtt.stop", "", nil)
	if starting() || b.health().Reason != "" {
		t.Error("a stopped broker is starting")
	}
}

// A broker that takes connections and says nothing.
func TestTheJigsClientTriesAgainWithinFiveSeconds(t *testing.T) {
	_, r := startRelayed(t)
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	tries := make(chan time.Time, 100)
	go func() {
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			tries <- time.Now()
			go func() { // CONNACK, and no answer to SUBSCRIBE
				time.Sleep(2 * time.Second)
				_, _ = c.Write([]byte{0x20, 2, 0, 0})
			}()
		}
	}()
	r.mu.Lock()
	r.to = silent.Addr().String()
	r.mu.Unlock()
	r.cut(false)
	last := <-tries
	for range 3 {
		now := <-tries
		if gap := now.Sub(last); gap > 5*time.Second {
			t.Errorf("%s between two tries", gap)
		}
		last = now
	}
}

// The address goes while mosquitto starts, and is back before the jig looks again.
func TestARestartThatFailsOnceIsTriedAgain(t *testing.T) {
	dir := t.TempDir()
	fail, program := filepath.Join(dir, "fail"), filepath.Join(dir, "once.sh")
	script := fmt.Sprintf("#!/bin/sh\nif rm %s 2>/dev/null; then echo 'Error: Cannot assign requested address'; exit 1; fi\nexec %s \"$@\"\n", fail, mosquitto(t))
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	b, e := startOnEth(t, func(o *mqtt.Options) { o.Mosquitto = program })
	if err := os.WriteFile(fail, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.set("127.0.0.2")
	waitEvent(b.Jig, "restarted", func(ev event) bool { return ev.Data["agent"] == b.agentAt("127.0.0.2") })
	if _, err := connect(t, b.board, "board", "board-secret-1", nil); err != nil {
		t.Errorf("the board: %v", err)
	}
	if n := len(events(b, "restart_failed")); n != 0 {
		t.Errorf("%d failed restarts", n)
	}
}

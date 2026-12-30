package mqtt_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/jescarri/electro-bench/internal/cli"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/mqtt"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// mosquitto finds the real broker. make check fails without it, as the plan says: it does not skip.
func mosquitto(t *testing.T) string {
	t.Helper()
	for _, p := range []string{"mosquitto", "/usr/sbin/mosquitto"} {
		if path, err := exec.LookPath(p); err == nil {
			return path
		}
	}
	t.Fatal("mosquitto is missing: these tests need the real broker. Install it without its service:\n" +
		"  sudo apt-get install mosquitto && sudo systemctl disable --now mosquitto   (see docs/installed-software.md)\n" +
		"Without sudo: make local-mosquitto, then make test")
	return ""
}

// confined fails with a clear message where AppArmor keeps mosquitto from reading its configuration in a test folder,
// as Ubuntu's profile does.
func confined(t *testing.T, program string) {
	t.Helper()
	if real, err := filepath.EvalSymlinks(program); err != nil || real != "/usr/sbin/mosquitto" { // the profile attaches to that path only
		return
	}
	if on, _ := os.ReadFile("/sys/module/apparmor/parameters/enabled"); !strings.HasPrefix(string(on), "Y") {
		return
	}
	if _, err := os.Stat("/etc/apparmor.d/mosquitto"); err != nil {
		return
	}
	if local, _ := os.ReadFile("/etc/apparmor.d/local/mosquitto"); strings.Contains(string(local), "/tmp/jig-mqtt-") {
		return
	}
	t.Fatal("AppArmor's mosquitto profile keeps it from reading a configuration in a test folder. Allow that once:\n" +
		"  echo 'owner /tmp/jig-mqtt-*/** r,' | sudo tee /etc/apparmor.d/local/mosquitto && sudo apparmor_parser -r /etc/apparmor.d/mosquitto\n" +
		"(see docs/installed-software.md)")
}

// accessPoint is a driver that offers an access point on 127.0.0.1, switched by fakeap.on and fakeap.off.
type accessPoint struct {
	mu    sync.Mutex
	ended chan struct{} // nil while it is off
	slow  bool          // the next question takes half a second
}

func (*accessPoint) Name() string                       { return "fakeap" }
func (*accessPoint) Health(context.Context) core.Health { return core.Health{Usable: true} }
func (a *accessPoint) Safe(context.Context) error       { a.set(false); return nil }
func (a *accessPoint) Start(_ context.Context, c *core.Core) error {
	c.Offer(core.AccessPoint(a))
	return nil
}

func (a *accessPoint) AccessPoint() (netip.Addr, <-chan struct{}, error) {
	a.mu.Lock()
	slow := a.slow
	a.slow = false
	a.mu.Unlock()
	if slow {
		time.Sleep(500 * time.Millisecond)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ended == nil {
		return netip.Addr{}, nil, core.Refuse("wifi_mode", false, "The WiFi is in mode off; this needs mode access_point.").With("mode", "off")
	}
	return netip.MustParseAddr("127.0.0.1"), a.ended, nil
}

func (a *accessPoint) set(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case on && a.ended == nil:
		a.ended = make(chan struct{})
	case !on && a.ended != nil:
		close(a.ended)
		a.ended = nil
	}
}

func (a *accessPoint) Operations() []core.Operation {
	return []core.Operation{
		core.Op("fakeap.on", "Start the access point.", func(context.Context, *core.Call, struct{}) (struct{}, error) { a.set(true); return struct{}{}, nil }, core.Hold),
		core.Op("fakeap.slow", "Answer the next question late.", func(context.Context, *core.Call, struct{}) (struct{}, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.slow = true
			return struct{}{}, nil
		}, core.Hold),
		core.Op("fakeap.off", "Stop it.", func(context.Context, *core.Call, struct{}) (struct{}, error) { a.set(false); return struct{}{}, nil }, core.Hold),
	}
}

// freePort returns a port below those that the system gives out itself: a test uses its port again after a stop, and another
// program may have got it meanwhile.
func freePort(t *testing.T) int {
	t.Helper()
	for range 100 {
		port := 20000 + rand.IntN(12000)
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			_ = l.Close()
			return port
		}
	}
	t.Fatal("no free port")
	return 0
}

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *logBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

type bench struct {
	*jigtest.Jig
	dir          string
	board, agent string // host:port of each side
	log          *logBuffer
}

// startBench runs the service with the broker driver and a fake access point, and takes the jig.
func startBench(t *testing.T) *bench {
	t.Helper()
	return startBenchWith(t, nil)
}

func startBenchWith(t *testing.T, change func(*mqtt.Options)) *bench {
	t.Helper()
	// In a folder of its own name, which the AppArmor rule names (see confined).
	dir, err := os.MkdirTemp("", "jig-mqtt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	bp, ap := freePort(t), freePort(t)
	log := &logBuffer{}
	program := mosquitto(t)
	confined(t, program)
	opts := mqtt.Options{Mosquitto: program, Dir: filepath.Join(dir, "mqtt"), BoardPort: bp, AgentListen: fmt.Sprintf("127.0.0.1:%d", ap),
		InternalPort: freePort(t), Log: slog.New(slog.NewTextHandler(log, nil))}
	if change != nil {
		change(&opts)
	}
	j := jigtest.Start(t, core.Options{Log: opts.Log}, &accessPoint{}, mqtt.New(opts))
	return &bench{Jig: j.Take(), dir: opts.Dir, board: fmt.Sprintf("127.0.0.1:%d", bp), agent: fmt.Sprintf("127.0.0.1:%d", ap), log: log}
}

const startInput = `{"board_user":"board","board_password":"board-secret-1","agent_user":"agent","agent_password":"agent-secret-2"}`

// connect returns an MQTT client, connected, or the error of connecting.
func connect(t *testing.T, addr, user, password string, onConnect func()) (paho.Client, error) {
	t.Helper()
	o := paho.NewClientOptions().AddBroker("tcp://" + addr).SetClientID(fmt.Sprintf("%s-%d", user, time.Now().UnixNano())).
		SetConnectTimeout(3 * time.Second).SetAutoReconnect(onConnect != nil).SetMaxReconnectInterval(200 * time.Millisecond).
		SetConnectRetry(false)
	if user != "" {
		o.SetUsername(user).SetPassword(password)
	}
	if onConnect != nil {
		o.SetOnConnectHandler(func(paho.Client) { onConnect() })
	}
	c := paho.NewClient(o)
	tok := c.Connect()
	if !tok.WaitTimeout(5 * time.Second) {
		return nil, fmt.Errorf("no answer")
	}
	if tok.Error() != nil {
		return nil, tok.Error()
	}
	t.Cleanup(func() { c.Disconnect(50) })
	return c, nil
}

type event struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

func mqttEvents(j *jigtest.Jig, run string) []event {
	j.T.Helper()
	var out struct {
		Events []struct {
			Source string
			event
		}
	}
	j.Observe("run.timeline", fmt.Sprintf(`{"run":%q,"limit":1000}`, run), &out)
	var list []event
	for _, e := range out.Events {
		if e.Source == "mqtt" {
			list = append(list, e.event)
		}
	}
	return list
}

func waitEvent(j *jigtest.Jig, typ string, match func(event) bool) {
	j.T.Helper()
	jigtest.Eventually(j.T, "an mqtt event "+typ, func() bool {
		for _, e := range mqttEvents(j, j.Run) {
			if e.Type == typ && (match == nil || match(e)) {
				return true
			}
		}
		return false
	})
}

func TestStartingWithoutAnAccessPointIsRefused(t *testing.T) {
	b := startBench(t)
	r := b.Op("mqtt.start", startInput)
	if r.OK || r.Status != 409 || r.Error.Code != "wifi_mode" || r.Error.Details["mode"] != "off" || !strings.Contains(r.Error.Reason, "off") {
		t.Fatalf("got %d %s", r.Status, r.Body)
	}
}

func TestBoardAndAgentUseTheirOwnCredentialsOnTheirOwnSide(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	var started struct{ Board, Agent string }
	b.Observe("mqtt.start", startInput, &started)
	if started.Board != b.board || started.Agent != b.agent {
		t.Fatalf("%+v", started)
	}
	for _, c := range []struct {
		addr, user, password string
		ok                   bool
	}{
		{b.board, "board", "board-secret-1", true},
		{b.agent, "agent", "agent-secret-2", true},
		{b.agent, "board", "board-secret-1", false},
		{b.board, "agent", "agent-secret-2", false},
		{b.board, "board", "wrong", false},
		{b.board, "", "", false},
		{b.agent, "", "", false},
	} {
		_, err := connect(t, c.addr, c.user, c.password, nil)
		if (err == nil) != c.ok {
			t.Errorf("%s as %q: err %v, want ok %v", c.addr, c.user, err, c.ok)
		}
	}
}

func TestTheCLIPublishesAndSubscribesWithBinaryPayloads(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	home := t.TempDir()
	env := map[string]string{"HOME": home, "JIG_URL": b.URL, "JIG_TOKEN": b.Token}
	jig := func(args ...string) (string, int) {
		var out bytes.Buffer
		tool := &cli.CLI{Stdin: strings.NewReader(""), Stdout: &out, Getenv: func(k string) string { return env[k] }}
		exit := tool.Run(context.Background(), args)
		return out.String(), exit
	}
	got := make(chan string, 1)
	go func() {
		out, _ := jig("mqtt", "subscribe", "--topic", "testfw/+", "--count", "2", "--timeout-ms", "10000")
		got <- out
	}()
	time.Sleep(300 * time.Millisecond) // the subscription is in place
	binary := []byte{0, 0xff, 0x10, 'a'}
	pub := func(input string) {
		r := b.Op("mqtt.publish", input)
		if !r.OK {
			t.Fatal(r.Body)
		}
	}
	pub(`{"topic":"other/x","payload":"not this one"}`)
	pub(`{"topic":"testfw/cmd","payload":"led on"}`)
	pub(fmt.Sprintf(`{"topic":"testfw/bin","payload_base64":%q,"qos":1}`, base64.StdEncoding.EncodeToString(binary)))
	var out string
	select {
	case out = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("jig mqtt subscribe did not end")
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"topic":"testfw/cmd"`) || !strings.Contains(lines[0], `"payload":"led on"`) ||
		!strings.Contains(lines[1], `"payload_base64":"`+base64.StdEncoding.EncodeToString(binary)+`"`) {
		t.Fatalf("jig mqtt subscribe printed:\n%s", out)
	}

	// The CLI publishes too: it needs the run, which it remembers after it takes the jig itself.
	b.Observe("hold.release", "", nil)
	if out, exit := jig("hold", "take"); exit != 0 {
		t.Fatal(out)
	}
	if out, exit := jig("fakeap", "on"); exit != 0 {
		t.Fatal(out)
	}
	if out, exit := jig("mqtt", "start", "--input", startInput); exit != 0 {
		t.Fatal(out)
	}
	board, err := connect(t, b.board, "board", "board-secret-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan []byte, 1)
	board.Subscribe("testfw/bin", 1, func(_ paho.Client, m paho.Message) { received <- m.Payload() }).Wait()
	if out, exit := jig("mqtt", "publish", "--topic", "testfw/bin", "--payload-base64", base64.StdEncoding.EncodeToString(binary)); exit != 0 {
		t.Fatal(out)
	}
	select {
	case p := <-received:
		if !bytes.Equal(p, binary) {
			t.Fatalf("the board got %v", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the board got nothing")
	}
}

func TestMessagesAndClientsAreOnTheTimeline(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	board, err := connect(t, b.board, "board", "board-secret-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(b.Jig, "client_connected", func(e event) bool {
		return e.Data["user"] == "board" && strings.HasPrefix(e.Data["address"].(string), "127.0.0.1:")
	})
	board.Publish("testfw/state", 1, false, "booted").Wait()
	waitEvent(b.Jig, "message", func(e event) bool { return e.Data["topic"] == "testfw/state" && e.Data["payload"] == "booted" })
	var s struct{ Clients []struct{ ID, User string } }
	b.Observe("mqtt.status", "", &s)
	if len(s.Clients) != 1 || s.Clients[0].User != "board" {
		t.Fatalf("status %+v", s)
	}
	board.Disconnect(50)
	waitEvent(b.Jig, "client_disconnected", nil)
	for _, e := range mqttEvents(b.Jig, b.Run) {
		if e.Data["client"] == "jig-internal" {
			t.Fatalf("the jig's own client is on the timeline: %+v", e)
		}
	}
}

func TestTheBrokerStopsAndStartsAndTheBoardReconnects(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	var connects atomic.Int32
	if _, err := connect(t, b.board, "board", "board-secret-1", func() { connects.Add(1) }); err != nil {
		t.Fatal(err)
	}
	jigtest.Eventually(t, "connected", func() bool { return connects.Load() == 1 })
	var stopped struct{ Stopped bool }
	b.Observe("mqtt.stop", "", &stopped)
	if !stopped.Stopped {
		t.Fatal("it did not run")
	}
	if r := b.Op("mqtt.publish", `{"topic":"x","payload":"y"}`); r.Status != 409 || r.Error.Code != "mqtt_stopped" {
		t.Fatalf("publish while stopped: %s", r.Body)
	}
	b.Observe("mqtt.start", startInput, nil)
	jigtest.Eventually(t, "reconnected with the same credentials", func() bool { return connects.Load() == 2 })
	if r := b.Op("mqtt.start", startInput); r.Status != 409 || r.Error.Code != "mqtt_running" {
		t.Fatalf("a second start: %s", r.Body)
	}
}

func TestLeavingAccessPointModeStopsTheBroker(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	b.Observe("fakeap.off", "", nil)
	waitEvent(b.Jig, "stopped", func(e event) bool { return e.Data["why"] == "access_point_ended" })
	var s struct{ Running bool }
	b.Observe("mqtt.status", "", &s)
	if s.Running {
		t.Fatal("the broker still runs")
	}
	if _, err := connect(t, b.board, "board", "board-secret-1", nil); err == nil {
		t.Fatal("a client still connects")
	}
}

func TestTheSafeStateStopsTheBroker(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	pid := brokerPID(t, b.dir)
	b.Observe("hold.release", "", nil)
	if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err == nil {
		t.Fatal("mosquitto still runs")
	}
	if _, err := connect(t, b.agent, "agent", "agent-secret-2", nil); err == nil {
		t.Fatal("a client still connects")
	}
}

func TestPasswordsStayOutOfArgumentsLogsAndRecords(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	if _, err := connect(t, b.board, "board", "board-secret-1", nil); err != nil {
		t.Fatal(err)
	}
	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", brokerPID(t, b.dir)))
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(b.dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the folder: %v %v", fi.Mode(), err)
	}
	files, _ := filepath.Glob(filepath.Join(b.dir, "*"))
	var content []byte
	for _, f := range files {
		fi, _ := os.Stat(f)
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s is %v", f, fi.Mode())
		}
		c, _ := os.ReadFile(f)
		content = append(content, c...)
	}
	waitEvent(b.Jig, "client_connected", nil)
	tl, _ := json.Marshal(mqttEvents(b.Jig, b.Run))
	var all struct{ Events []json.RawMessage }
	b.Observe("run.timeline", `{"limit":1000}`, &all)
	whole, _ := json.Marshal(all)
	for what, text := range map[string]string{"arguments": string(cmdline), "files": string(content), "log": b.log.String(),
		"timeline": string(tl) + string(whole)} {
		for _, p := range []string{"board-secret-1", "agent-secret-2"} {
			if strings.Contains(text, p) {
				t.Errorf("the %s hold a password", what)
			}
		}
	}
}

// brokerPID finds the mosquitto that uses a configuration folder.
func brokerPID(t *testing.T, dir string) int {
	t.Helper()
	if pid := findBroker(dir); pid != 0 {
		return pid
	}
	t.Fatal("no mosquitto runs")
	return 0
}

func findBroker(dir string) int {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		var pid int
		if _, err := fmt.Sscanf(e.Name(), "%d", &pid); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err == nil && bytes.Contains(b, []byte(dir)) {
			return pid
		}
	}
	return 0
}

// waitSubscribed waits until an mqtt.subscribe that a test has started is under way.
func waitSubscribed(t *testing.T, b *bench) {
	t.Helper()
	jigtest.Eventually(t, "a subscription", func() bool { return strings.Contains(b.log.String(), "operation=mqtt.subscribe") })
	time.Sleep(50 * time.Millisecond)
}

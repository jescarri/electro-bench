package wifi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/wifi"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// The test binary also plays the outside programs: started under one of their names, it acts as a fake of it.
// A fake records how it was started, prints what the test tells it to, and ends when told to "die".
func TestMain(m *testing.M) {
	if name := filepath.Base(os.Args[0]); slices.Contains(fakeNames, name) {
		os.Exit(fakeProgram(name, os.Args[1:]))
	}
	os.Exit(m.Run())
}

var fakeNames = []string{"hostapd", "dnsmasq", "wpa_supplicant", "iw"}

// ready is what each fake prints once it has started.
var ready = map[string]string{
	"hostapd":        "wlan0: interface state COUNTRY_UPDATE->ENABLED\nwlan0: AP-ENABLED",
	"dnsmasq":        "dnsmasq: started, version 2.91 cache disabled",
	"wpa_supplicant": "Successfully initialized wpa_supplicant",
}

func fakeProgram(name string, args []string) int {
	dir := os.Getenv("WIFI_FAKE_DIR")
	record := map[string]any{"args": args}
	for _, a := range args {
		if b, err := os.ReadFile(a); err == nil { // a configuration file
			record["file"] = string(b)
		} else if path, ok := strings.CutPrefix(a, "-c"); ok && path != "" {
			if b, err := os.ReadFile(path); err == nil {
				record["file"] = string(b)
			}
		}
	}
	line, _ := json.Marshal(record)
	f, err := os.OpenFile(filepath.Join(dir, name+".starts"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 9
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
	if b, err := os.ReadFile(filepath.Join(dir, name+".fail")); err == nil {
		fmt.Print(string(b))
		return 1
	}
	if b, err := os.ReadFile(filepath.Join(dir, name+".once")); err == nil { // print and end, like iw
		fmt.Print(string(b))
		return 0
	}
	if r := ready[name]; r != "" {
		fmt.Println(r)
	}
	var events func(string)
	if name == "wpa_supplicant" {
		var err error
		if events, err = fakeControl(dir, args, record["file"]); err != nil {
			fmt.Println("fake control socket:", err)
			return 8
		}
	}
	// Only what is said after this start counts.
	old, _ := os.ReadFile(filepath.Join(dir, name+".say"))
	said := strings.Count(string(old), "\n")
	for {
		b, _ := os.ReadFile(filepath.Join(dir, name+".say"))
		lines := strings.Split(string(b), "\n")
		for ; said < len(lines)-1; said++ {
			if lines[said] == "die" {
				fmt.Println("terminating")
				return 3
			}
			if events != nil && strings.HasPrefix(lines[said], "<") {
				events(lines[said])
				continue
			}
			fmt.Println(lines[said])
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// fakeControl serves wpa_supplicant's control socket. After ENABLE_NETWORK it sends the events in wpa_supplicant.script;
// it returns a function that sends more.
func fakeControl(dir string, args []string, conf any) (func(string), error) {
	text, _ := conf.(string)
	ctrl := ""
	for l := range strings.Lines(text) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "ctrl_interface="); ok {
			ctrl = v
		}
	}
	iface := args[slices.Index(args, "-i")+1]
	if err := os.MkdirAll(ctrl, 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(filepath.Join(ctrl, iface))
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(ctrl, iface), Net: "unixgram"})
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	var peers []*net.UnixAddr
	send := func(ev string) {
		mu.Lock()
		defer mu.Unlock()
		for _, p := range peers {
			_, _ = conn.WriteToUnix([]byte(ev), p)
		}
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := conn.ReadFromUnix(buf)
			if err != nil {
				return
			}
			switch string(buf[:n]) {
			case "ATTACH":
				mu.Lock()
				peers = append(peers, from)
				mu.Unlock()
			case "ENABLE_NETWORK 0":
				b, _ := os.ReadFile(filepath.Join(dir, "wpa_supplicant.script"))
				_, _ = conn.WriteToUnix([]byte("OK\n"), from)
				for l := range strings.Lines(string(b)) {
					send(strings.TrimSpace(l))
				}
				continue
			}
			_, _ = conn.WriteToUnix([]byte("OK\n"), from)
		}
	}()
	return send, nil
}

// fakes are the outside programs and the Pi's network for one test.
type fakes struct {
	t    *testing.T
	dir  string
	sys  *fakeSystem
	run  string // the driver's folder
	dhcp func(context.Context, string) (netip.Prefix, error)
}

func newFakes(t *testing.T) *fakes {
	dir := t.TempDir()
	t.Setenv("WIFI_FAKE_DIR", dir)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range fakeNames {
		if err := os.Symlink(self, filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	// Unix socket paths are short; test names are not.
	run, err := os.MkdirTemp("", "wifi")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(run) })
	f := &fakes{t: t, dir: dir, run: run, sys: &fakeSystem{t: t, sysctl: map[string]string{}, uplink: []netip.Prefix{netip.MustParsePrefix("192.168.2.97/24")}}}
	f.dhcp = func(context.Context, string) (netip.Prefix, error) {
		return netip.MustParsePrefix("192.168.4.2/24"), nil
	}
	return f
}

// script sets the events the fake wpa_supplicant sends once the network is enabled.
func (f *fakes) script(events ...string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "wpa_supplicant.script"), []byte(strings.Join(events, "\n")+"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// once makes the next runs of a fake print text and end.
func (f *fakes) once(name, text string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name+".once"), []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakes) options() wifi.Options {
	return wifi.Options{
		Dir: f.run, Hostapd: filepath.Join(f.dir, "hostapd"), Dnsmasq: filepath.Join(f.dir, "dnsmasq"),
		WpaSupplicant: filepath.Join(f.dir, "wpa_supplicant"), Iw: filepath.Join(f.dir, "iw"), System: f.sys,
		Resolvers: func() ([]string, error) { return []string{"10.10.20.2"}, nil },
		DHCP:      func(ctx context.Context, iface string) (netip.Prefix, error) { return f.dhcp(ctx, iface) },
		Bind:      "lo",
		BoardNetworks: []netip.Prefix{netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("10.0.0.0/8"),
			netip.MustParsePrefix("127.0.0.0/8")},
	}
}

// say makes a running fake print a line.
func (f *fakes) say(name, line string) {
	f.t.Helper()
	fh, err := os.OpenFile(filepath.Join(f.dir, name+".say"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = fh.Close() }()
	if _, err := fh.WriteString(line + "\n"); err != nil {
		f.t.Fatal(err)
	}
}

// fail makes the next starts of a fake print text and end with an error.
func (f *fakes) fail(name, text string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name+".fail"), []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

type start struct {
	Args []string `json:"args"`
	File string   `json:"file"`
}

// starts lists how a fake was started, oldest first.
func (f *fakes) starts(name string) []start {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name+".starts"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var list []start
	for sc := bufio.NewScanner(bytes.NewReader(b)); sc.Scan(); {
		var s start
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			f.t.Fatal(err)
		}
		list = append(list, s)
	}
	return list
}

// fakeSystem is the Pi's network: it keeps the firewall table, the interface addresses and kernel settings.
type fakeSystem struct {
	mu       sync.Mutex
	commands []string
	table    string // the ruleset loaded; empty when there is no table
	addrs    []string
	up       bool
	sysctl   map[string]string
	failNft  bool
	t        *testing.T
	uplink   []netip.Prefix
	plans    []*plan
}

// plan makes the next uses of a command or kernel setting go wrong.
type plan struct {
	match string   // the start of the command with its arguments, or of the setting's name
	next  []string // for each use: "ok", "fail", "killed" (hangs until its time is up) or "wait" (until release is called)
	freed chan struct{}
	used  chan struct{} // gets a value when a use begins to wait
}

func (s *fakeSystem) plan(match string, next ...string) *plan {
	p := &plan{match: match, next: next, freed: make(chan struct{}), used: make(chan struct{}, 10)}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plans = append(s.plans, p)
	return p
}

// planned does what a plan says for this use. Called without the lock.
func (s *fakeSystem) planned(ctx context.Context, what string) error {
	s.mu.Lock()
	var p *plan
	do := "ok"
	for _, q := range s.plans {
		if strings.HasPrefix(what, q.match) && len(q.next) > 0 {
			p, do, q.next = q, q.next[0], q.next[1:]
			break
		}
	}
	s.mu.Unlock()
	switch do {
	case "fail":
		return fmt.Errorf("exit status 1")
	case "killed":
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
			s.t.Errorf("%s had no time limit", what)
			return fmt.Errorf("signal: killed")
		}
	case "wait":
		p.used <- struct{}{}
		select {
		case <-p.freed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (s *fakeSystem) Command(ctx context.Context, program string, args ...string) (string, error) {
	if err := s.planned(ctx, program+" "+strings.Join(args, " ")); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, program+" "+strings.Join(args, " "))
	switch {
	case program == "nft" && len(args) == 2 && args[0] == "-f":
		if s.failNft {
			return "Error: syntax error", fmt.Errorf("exit status 1")
		}
		b, err := os.ReadFile(args[1])
		if err != nil {
			return "", err
		}
		s.table = string(b)
	case program == "nft" && slices.Equal(args, []string{"list", "tables", "inet"}):
		if s.table != "" {
			return "table inet jig", nil
		}
	case program == "nft" && slices.Equal(args, []string{"delete", "table", "inet", "jig"}):
		s.table = ""
	case program == "ip" && len(args) >= 2 && args[0] == "addr" && args[1] == "flush":
		s.addrs = nil
	case program == "ip" && len(args) >= 3 && args[0] == "addr" && args[1] == "add":
		s.addrs = append(s.addrs, args[2])
	case program == "ip" && len(args) == 4 && args[0] == "link":
		s.up = args[3] == "up"
	}
	return "", nil
}

func (s *fakeSystem) Sysctl(name, value string) (string, error) {
	if err := s.planned(context.Background(), name); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.sysctl[name]
	s.sysctl[name] = value
	return old, nil
}

func (s *fakeSystem) HasInterface(name string) bool { return name == "wlan0" || name == "eth0" }

func (s *fakeSystem) Addresses(name string) ([]netip.Prefix, error) {
	if name != "eth0" {
		return nil, fmt.Errorf("no interface %s", name)
	}
	return s.uplink, nil
}

func (s *fakeSystem) state() (table string, addrs []string, sysctl map[string]string, commands int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.table, slices.Clone(s.addrs), maps(s.sysctl), len(s.commands)
}

func maps(m map[string]string) map[string]string {
	c := make(map[string]string, len(m))
	for k, v := range m {
		c[k] = v
	}
	return c
}

// logBuffer collects the service's log.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// startJig runs the service with the WiFi driver on fakes, and returns a client that holds the jig.
func startJig(t *testing.T, f *fakes, change func(*wifi.Options), others ...core.Driver) (*jigtest.Jig, *logBuffer) {
	t.Helper()
	opts := f.options()
	if change != nil {
		change(&opts)
	}
	log := &logBuffer{}
	j := jigtest.Start(t, core.Options{Log: slog.New(slog.NewTextHandler(io.MultiWriter(log), nil))}, append([]core.Driver{wifi.New(opts)}, others...)...)
	return j.Take(), log
}

type event struct {
	Source string         `json:"source"`
	Type   string         `json:"type"`
	Data   map[string]any `json:"data"`
}

func timeline(j *jigtest.Jig) []event {
	j.T.Helper()
	var out struct{ Events []event }
	j.Observe("run.timeline", `{"limit":1000}`, &out)
	return out.Events
}

// waitEvent waits for a WiFi event of a type, and returns it.
func waitEvent(j *jigtest.Jig, typ string) event {
	j.T.Helper()
	var found event
	jigtest.Eventually(j.T, "a wifi event "+typ, func() bool {
		for _, e := range timeline(j) {
			if e.Source == "wifi" && e.Type == typ {
				found = e
				return true
			}
		}
		return false
	})
	return found
}

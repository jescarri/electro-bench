package mqtt

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/jescarri/electro-bench/internal/listen"
)

// passwordLine is one line of a mosquitto password file: the user and a PBKDF2-SHA512 hash of the password, in the
// $7$ form of mosquitto_passwd. The jig writes it itself, so the password is never on a command line.
func passwordLine(user, password string) (string, error) {
	salt := make([]byte, 12)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	const iterations = 101
	hash, err := pbkdf2.Key(sha512.New, password, salt, iterations, sha512.Size)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s:$7$%d$%s$%s\n", user, iterations, base64.StdEncoding.EncodeToString(salt), base64.StdEncoding.EncodeToString(hash)), nil
}

// listener is one side of the broker, with its own users.
type listener struct {
	name     string // board, agent or internal
	addr     netip.AddrPort
	password string // path of its password file
}

// config is mosquitto's configuration: every listener has its own users, and nobody gets in without a password.
func config(listeners []listener, root bool) string {
	var b strings.Builder
	b.WriteString("# Written by the jig for this broker only.\nper_listener_settings true\npersistence false\n")
	b.WriteString("log_dest stdout\nlog_type error\nlog_type warning\nlog_type notice\nlog_type information\nconnection_messages true\nlog_timestamp false\n")
	if root {
		b.WriteString("user root\n") // so that it can read the password files, which only root may read
	}
	for _, l := range listeners {
		fmt.Fprintf(&b, "\n# %s\nlistener %d %s\nallow_anonymous false\npassword_file %s\n", l.name, l.addr.Port(), l.addr.Addr(), l.password)
	}
	return b.String()
}

// The lines of mosquitto's log about clients. An ID may hold anything, such as the text of another line, so what stands
// behind it is matched up to the end of the line.
var (
	clientConnected = regexp.MustCompile(`^New client connected from (\S+) as (.*) \(p\d+, c\d+, k\d+(?:, u'(.*)')?\)\.$`)
	// Not "already connected, closing old connection", which is part of a new connection, and not "disconnected, not
	// authorised", which is about a client that was refused and not about the connected one with the same ID.
	disconnectReason = regexp.MustCompile(`^ (closed its connection|disconnected|disconnected: (.*)|disconnected due to malformed packet|` +
		`disconnected due to protocol error|disconnected due to out of memory|disconnected due to oversize packet|disconnected due to oversize payload|` +
		`disconnected due to using not allowed feature \(.*\)|been disconnected by administrative action|has exceeded timeout, disconnecting)\.$`)
	cutConnected  = regexp.MustCompile(`^New client connected from (\S+) as (.*)$`)
	notGone       = regexp.MustCompile(` (already connected, closing old connection|disconnected, not authorised)\.$`)
	badSocket     = regexp.MustCompile(`^: (.*)$`)
	otherReason   = regexp.MustCompile(` (disconnected\b|closed its connection|has exceeded timeout)`) // not in the text of an error
	brokerRunning = regexp.MustCompile(`mosquitto version \S+ running`)
)

// logLine is the longest line that mosquitto writes. What it cuts off a longer one can only come from a long ID, and the
// rest may look like any other line.
const logLine = 999

// connectedClient reads a line about a new client.
func connectedClient(line string) (clientInfo, bool) {
	if len(line) >= logLine {
		m := cutConnected.FindStringSubmatch(line)
		if m == nil {
			return clientInfo{}, false
		}
		return clientInfo{ID: strings.ToValidUTF8(m[2], ""), Address: m[1], cut: true}, true
	}
	m := clientConnected.FindStringSubmatch(line)
	if m == nil {
		return clientInfo{}, false
	}
	return clientInfo{ID: m[2], Address: m[1], User: m[3]}, true
}

// disconnected finds out which of the connected clients a line reports as disconnected. When more than one ID fits, it is
// the longest: the rest of the line is then mosquitto's own text. A client that is not connected may have the start of its
// ID in common with one that is; the end of its line then has a second reason in it. Clients whose IDs were cut are told
// apart only by what is left of them.
func disconnected(line string, clients map[string]clientInfo) (id, reason string, ok bool) {
	for _, form := range []struct {
		start  string
		reason *regexp.Regexp
	}{{"Client ", disconnectReason}, {"Bad socket read/write on client ", badSocket}} {
		rest, found := strings.CutPrefix(line, form.start)
		if !found {
			continue
		}
		for c, info := range clients {
			end, found := strings.CutPrefix(rest, c)
			if !found || (ok && len(c) <= len(id)) {
				continue
			}
			if info.cut {
				if !notGone.MatchString(end) {
					id, reason, ok = c, "disconnected", true
				}
				continue
			}
			if len(line) >= logLine {
				continue
			}
			if m := form.reason.FindStringSubmatch(end); m != nil && !otherReason.MatchString(m[len(m)-1]) {
				id, reason, ok = c, strings.Trim(end, ".: "), true
			}
		}
	}
	return id, reason, ok
}

// resolve turns an address such as eth0:1883 into the interface's IPv4 address and the port.
func resolve(address string, addresses func(string) ([]net.IP, error)) (netip.AddrPort, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return netip.AddrPort{}, err
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("port %q: %w", port, err)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return netip.AddrPortFrom(ip, uint16(p)), nil
	}
	ips, err := addresses(host)
	if err != nil {
		return netip.AddrPort{}, err
	}
	ip, ok := netip.AddrFromSlice(listen.Next(ips, nil).To4())
	if !ok {
		return netip.AddrPort{}, fmt.Errorf("%s has no IPv4 address", host)
	}
	return netip.AddrPortFrom(ip, uint16(p)), nil
}

// matches reports whether a topic matches a filter with + and # wildcards.
func matches(filter, topic string) bool {
	if strings.HasPrefix(topic, "$") && !strings.HasPrefix(filter, "$") {
		return false
	}
	f, t := strings.Split(filter, "/"), strings.Split(topic, "/")
	for i, part := range f {
		if part == "#" {
			return true
		}
		if i >= len(t) || (part != "+" && part != t[i]) {
			return false
		}
	}
	return len(f) == len(t)
}

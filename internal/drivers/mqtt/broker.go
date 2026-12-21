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

var (
	clientConnected    = regexp.MustCompile(`^New client connected from (\S+) as (\S+) \((.*)\)\.?$`)
	clientUser         = regexp.MustCompile(`u'([^']*)'`)
	clientDisconnected = regexp.MustCompile(`^Client (\S+) (closed its connection|disconnected.*|has exceeded timeout.*?)\.?$`)
	brokerRunning      = regexp.MustCompile(`mosquitto version \S+ running`)
)

// resolve turns an address such as eth0:1883 into the interface's IPv4 address and the port.
func resolve(address string) (netip.AddrPort, error) {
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
	i, err := net.InterfaceByName(host)
	if err != nil {
		return netip.AddrPort{}, err
	}
	addrs, err := i.Addrs()
	if err != nil {
		return netip.AddrPort{}, err
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP.To4()); ok {
				return netip.AddrPortFrom(ip, uint16(p)), nil
			}
		}
	}
	return netip.AddrPort{}, fmt.Errorf("%s has no IPv4 address", host)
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

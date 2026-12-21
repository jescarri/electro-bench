package wifi

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/jescarri/electro-bench/internal/proc"
)

// System changes the Pi's network for the driver. Tests replace it.
type System interface {
	// Command runs a program such as ip or nft, and returns what it printed.
	Command(ctx context.Context, program string, args ...string) (string, error)
	// Sysctl sets a kernel setting under /proc/sys, such as net/ipv4/conf/wlan0/forwarding, and returns its old value.
	Sysctl(name, value string) (old string, err error)
	// HasInterface reports whether a network interface exists.
	HasInterface(name string) bool
	// Addresses lists the IPv4 addresses of an interface, with their networks.
	Addresses(name string) ([]netip.Prefix, error)
}

// Host is the real Pi.
type Host struct{}

// Command implements System.
func (Host) Command(ctx context.Context, program string, args ...string) (string, error) {
	var out []string
	err := proc.Run(ctx, program, args, func(line string) { out = append(out, line) })
	return strings.Join(out, "\n"), err
}

// Sysctl implements System.
func (Host) Sysctl(name, value string) (string, error) {
	path := filepath.Join("/proc/sys", filepath.Clean("/"+name))
	old, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
		return "", err
	}
	return strings.TrimSpace(string(old)), nil
}

// HasInterface implements System.
func (Host) HasInterface(name string) bool {
	_, err := os.Stat(filepath.Join("/sys/class/net", filepath.Base(name)))
	return err == nil
}

// Addresses implements System.
func (Host) Addresses(name string) ([]netip.Prefix, error) {
	i, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	addrs, err := i.Addrs()
	if err != nil {
		return nil, err
	}
	var list []netip.Prefix
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP.To4()); ok {
				bits, _ := n.Mask.Size()
				list = append(list, netip.PrefixFrom(ip, bits))
			}
		}
	}
	return list, nil
}

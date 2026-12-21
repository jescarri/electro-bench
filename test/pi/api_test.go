//go:build pi

package pi

import (
	"net"
	"testing"
	"time"
)

// The API and the web proxy answer on the Ethernet interface and on no other address of the Pi.
func TestTheAPIAndTheProxyListenOnEthernetOnly(t *testing.T) {
	for _, port := range []string{"8080", "8081"} {
		t.Run(port, func(t *testing.T) { listensOnEthernetOnly(t, port) })
	}
}

func listensOnEthernetOnly(t *testing.T, port string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	ethernet := false
	for _, i := range ifaces {
		addrs, err := i.Addrs()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range addrs {
			ip := a.(*net.IPNet).IP
			host := ip.String()
			if ip.IsLinkLocalUnicast() {
				host += "%" + i.Name
			}
			conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 2*time.Second)
			answers := err == nil
			if answers {
				_ = conn.Close()
			}
			t.Logf("%s %s: answers=%v", i.Name, host, answers)
			if want := i.Name == "eth0" && ip.To4() != nil; answers != want {
				t.Errorf("%s %s: answers=%v, want %v", i.Name, host, answers, want)
			}
			ethernet = ethernet || (i.Name == "eth0" && answers)
		}
	}
	if !ethernet {
		t.Errorf("nothing answers on eth0 port %s", port)
	}
}

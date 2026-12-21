//go:build pi

package pi

import (
	"net"
	"testing"
	"time"
)

// The API answers on the Ethernet interface and on no other address of the Pi.
func TestTheAPIListensOnEthernetOnly(t *testing.T) {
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
			conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, "8080"), 2*time.Second)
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
		t.Error("the API does not answer on eth0")
	}
}

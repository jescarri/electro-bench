//go:build pi

// Package pi tests the jig on the real Raspberry Pi with the real board. The service must be running.
package pi

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/jigtest"
)

const jigd = "/opt/jig/jigd"

func command(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// connect returns a client of the running service, with a token of its own that is revoked afterwards.
func connect(t *testing.T) *jigtest.Jig {
	t.Helper()
	iface, err := net.InterfaceByName("eth0")
	if err != nil {
		t.Fatal(err)
	}
	addrs, err := iface.Addrs()
	if err != nil || len(addrs) == 0 {
		t.Fatal("eth0 has no address", err)
	}
	name := fmt.Sprintf("pi-test-%d-%d", os.Getpid(), time.Now().UnixNano())
	token := command(t, jigd, "token", "create", name)
	t.Cleanup(func() { command(t, jigd, "token", "revoke", name) })
	return &jigtest.Jig{T: t, URL: "http://" + addrs[0].(*net.IPNet).IP.String() + ":8080", Token: token}
}

// hold takes the jig and releases it when the test ends.
func hold(t *testing.T) *jigtest.Jig {
	t.Helper()
	j := connect(t).Take()
	t.Cleanup(func() { j.Observe("hold.release", "", nil) })
	return j
}

func restart(t *testing.T, j *jigtest.Jig) {
	t.Helper()
	command(t, "systemctl", "restart", "jigd")
	ready(t, j)
}

func ready(t *testing.T, j *jigtest.Jig) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		conn, err := net.DialTimeout("tcp", strings.TrimPrefix(j.URL, "http://"), time.Second)
		if err == nil {
			_ = conn.Close()
			if j.Op("board.status", "").OK {
				return
			}
		}
	}
	t.Fatal("the service with its board is not back after 15 s")
}

package wifi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// wpaCtrl talks to wpa_supplicant over its control socket. That is where it reports a wrong password or a
// network it cannot find; its standard output does not.
type wpaCtrl struct {
	conn  *net.UnixConn
	local string
}

// dialWPA connects to wpa_supplicant's socket, waiting for it to appear, and asks for its events.
func dialWPA(ctx context.Context, remote, local string, limit time.Duration) (*wpaCtrl, error) {
	_ = os.Remove(local)
	end := time.Now().Add(limit)
	for {
		conn, err := net.DialUnix("unixgram", &net.UnixAddr{Name: local, Net: "unixgram"}, &net.UnixAddr{Name: remote, Net: "unixgram"})
		if err == nil {
			w := &wpaCtrl{conn: conn, local: local}
			if reply, _, err := w.request("ATTACH"); err != nil || reply != "OK" {
				w.close()
				return nil, fmt.Errorf("wpa_supplicant did not take ATTACH: %q %w", reply, err)
			}
			return w, nil
		}
		_ = os.Remove(local)
		if time.Now().After(end) {
			return nil, fmt.Errorf("no control socket from wpa_supplicant: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// request sends a command and returns its reply, and the events that arrived before it. Only call it while
// events does not run.
func (w *wpaCtrl) request(cmd string) (reply string, events []string, err error) {
	if _, err := w.conn.Write([]byte(cmd)); err != nil {
		return "", nil, err
	}
	buf := make([]byte, 4096)
	for {
		_ = w.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, err := w.conn.Read(buf)
		if err != nil {
			return "", events, err
		}
		msg := string(buf[:n])
		if ev, ok := event(msg); ok {
			events = append(events, ev)
			continue
		}
		return strings.TrimSpace(msg), events, nil
	}
}

// event strips the level from an event, such as <3>CTRL-EVENT-CONNECTED.
func event(msg string) (string, bool) {
	if i := strings.IndexByte(msg, '>'); strings.HasPrefix(msg, "<") && i > 0 {
		return strings.TrimSpace(msg[i+1:]), true
	}
	return "", false
}

// events passes each event, without its level, until the socket is closed.
func (w *wpaCtrl) events(fn func(string)) {
	_ = w.conn.SetReadDeadline(time.Time{})
	buf := make([]byte, 4096)
	for {
		n, err := w.conn.Read(buf)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				fn("CTRL-SOCKET-ERROR " + err.Error())
			}
			return
		}
		if ev, ok := event(string(buf[:n])); ok {
			fn(ev)
		}
	}
}

func (w *wpaCtrl) close() {
	if w == nil {
		return
	}
	_, _ = w.conn.Write([]byte("DETACH"))
	_ = w.conn.Close()
	_ = os.Remove(w.local)
}

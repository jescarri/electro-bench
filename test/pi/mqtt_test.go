//go:build pi

package pi

import (
	"fmt"
	"strings"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/jescarri/electro-bench/internal/jigtest"
)

func TestTheBoardAndTheAgentShareTheBroker(t *testing.T) {
	j := hold(t)
	testfw(t, j, "mqtt-start")
	joinAP(t, j, false)
	_, boardPass := randomSSID()
	_, agentPass := randomSSID()
	j.Observe("mqtt.start", fmt.Sprintf(`{"board_user":"board","board_password":%q,"agent_user":"agent","agent_password":%q}`, boardPass, agentPass), nil)
	t.Cleanup(func() { tryAsk(t, j, "mqtt-stop", "mqtt stopped", 3*time.Second) })
	askSecret(t, j, "mqtt-start 192.168.50.1 1883 board ", boardPass, `mqtt connected`, 15*time.Second)

	exchange := func(round string) {
		t.Helper()
		// The board publishes; the agent receives through the jig, as jig mqtt subscribe does.
		// The stream answers only once something arrives, so it is opened in the background.
		found := make(chan string, 1)
		go func() {
			lines, stop := j.Stream("mqtt.subscribe", `{"topic":"testfw/state","count":1,"timeout_ms":10000}`)
			defer stop()
			for l := range lines {
				if strings.Contains(l, `"topic":"testfw/state"`) {
					found <- l
					return
				}
			}
			found <- ""
		}()
		time.Sleep(500 * time.Millisecond)
		ask(t, j, "mqtt-pub testfw/state "+round, `mqtt published`, 5*time.Second)
		if got := <-found; !strings.Contains(got, `"payload":"`+round+`"`) {
			t.Fatalf("the agent did not get the board's message: %q", got)
		}
		// The agent publishes; the board prints it.
		wrote := serialPosition(t, j)
		j.Observe("mqtt.publish", `{"topic":"testfw/cmd","payload":"`+round+`-cmd"}`, nil)
		var w waited
		j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"mqtt message testfw/cmd text %s-cmd","from":%d,"timeout_ms":5000}`, round, wrote), &w)
		if !w.Matched {
			t.Fatalf("the board did not get the agent's message")
		}
	}
	exchange("before")

	// An MQTT client of the agent's own, on Ethernet, with the agent's credentials only.
	agent := paho.NewClient(paho.NewClientOptions().AddBroker("tcp://" + eth0(t) + ":1883").SetUsername("agent").SetPassword(agentPass).
		SetClientID("pi-test-agent").SetConnectTimeout(3 * time.Second))
	if tok := agent.Connect(); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Errorf("the agent's own client cannot connect: %v", tok.Error())
	} else {
		agent.Disconnect(50)
	}
	wrong := paho.NewClient(paho.NewClientOptions().AddBroker("tcp://" + eth0(t) + ":1883").SetUsername("board").SetPassword(boardPass).
		SetClientID("pi-test-board").SetConnectTimeout(3 * time.Second))
	if tok := wrong.Connect(); tok.WaitTimeout(5*time.Second) && tok.Error() == nil {
		wrong.Disconnect(50)
		t.Error("the board's credentials work on the Ethernet side")
	}

	// The broker stops and starts; the board reconnects with the same credentials.
	stopped := serialPosition(t, j)
	j.Observe("mqtt.stop", "", nil)
	var w waited
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"mqtt disconnected","from":%d,"timeout_ms":10000}`, stopped), &w)
	if !w.Matched {
		t.Fatal("the board did not notice that the broker stopped")
	}
	j.Observe("mqtt.start", fmt.Sprintf(`{"board_user":"board","board_password":%q,"agent_user":"agent","agent_password":%q}`, boardPass, agentPass), nil)
	j.Observe("serial.wait", fmt.Sprintf(`{"pattern":"mqtt connected","from":%d,"timeout_ms":15000}`, w.Next), &w)
	if !w.Matched {
		t.Fatal("the board did not reconnect")
	}
	exchange("after")

	timeline := func() string {
		var out struct {
			Events []struct{ Source, Type string }
		}
		j.Observe("run.timeline", `{"limit":1000}`, &out)
		var b strings.Builder
		for _, e := range out.Events {
			if e.Source == "mqtt" {
				b.WriteString(e.Type + "\n")
			}
		}
		return b.String()
	}
	for _, want := range []string{"started", "client_connected", "message", "client_disconnected", "stopped"} {
		if !strings.Contains(timeline(), want+"\n") {
			t.Errorf("no %s on the timeline", want)
		}
	}

	// Leaving access point mode stops the broker.
	j.Observe("wifi.off", "", nil)
	var s struct{ Running bool }
	jigtest.Eventually(t, "the broker stopped", func() bool { j.Observe("mqtt.status", "", &s); return !s.Running })
	if command(t, "sh", "-c", "pgrep -x mosquitto || true") != "" {
		t.Error("mosquitto still runs")
	}
	log := command(t, "journalctl", "-u", "jigd", "--since", "-5min")
	for _, p := range []string{boardPass, agentPass} {
		if strings.Contains(log, p) || strings.Contains(timeline(), p) {
			t.Error("a password is in the log or the timeline")
		}
	}
}

// serialPosition is where the serial log ends now: wait from here for what comes next.
func serialPosition(t *testing.T, j *jigtest.Jig) int64 {
	t.Helper()
	var s status
	j.Observe("board.status", "", &s)
	return s.Position
}

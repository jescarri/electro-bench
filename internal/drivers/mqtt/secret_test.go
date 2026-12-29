package mqtt_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestASecretInAPayloadIsHiddenBeforeItIsCutOrEncoded(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	board, err := connect(t, b.board, "board", "board-secret-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "board-secret-1"
	payloads := map[string]string{
		"cut":     strings.Repeat("x", 4090) + secret + " end",
		"binary":  "\xff\x00 " + secret + " end",
		"far":     "\xff" + strings.Repeat("y", 3065) + secret + " end",
		"unicode": "z" + strings.Repeat("é", 3000),
		"long":    strings.Repeat("w", 5000),
		"plain":   "led on",
	}
	for topic, p := range payloads {
		if tok := board.Publish(topic, 1, false, p); !tok.Wait() || tok.Error() != nil {
			t.Fatal(tok.Error())
		}
	}
	shown := map[string]map[string]any{}
	for topic := range payloads {
		waitEvent(b.Jig, "message", func(e event) bool {
			shown[topic] = e.Data
			return e.Data["topic"] == topic
		})
	}
	for topic, data := range shown {
		text, _ := data["payload"].(string)
		coded, _ := data["payload_base64"].(string)
		raw, err := base64.StdEncoding.DecodeString(coded)
		if err != nil {
			t.Errorf("%s: %v", topic, err)
		}
		if all := text + string(raw); strings.Contains(all, "board-") {
			t.Errorf("%s: a part of the secret is on the timeline: %q", topic, all[max(0, len(all)-30):])
		}
		if len(text) > 4096 || len(coded) > 4096 || !utf8.ValidString(text) || strings.ContainsRune(text, utf8.RuneError) {
			t.Errorf("%s: %d and %d bytes are shown, ending in %q", topic, len(text), len(coded), text[max(0, len(text)-4):])
		}
	}
	for topic, want := range map[string]float64{"cut": 4108, "unicode": 6001, "long": 5000} {
		if shown[topic]["truncated"] != want {
			t.Errorf("%s: truncated is %v, want %v", topic, shown[topic]["truncated"], want)
		}
	}
	if raw, _ := base64.StdEncoding.DecodeString(shown["binary"]["payload_base64"].(string)); string(raw) != "\xff\x00 [secret] end" {
		t.Errorf("binary: %q", raw)
	}
	if n := len(shown["unicode"]["payload"].(string)); n != 4095 {
		t.Errorf("unicode: %d bytes, want 4095", n)
	}
	if shown["plain"]["payload"] != "led on" || shown["plain"]["truncated"] != nil {
		t.Errorf("plain: %v", shown["plain"])
	}
}

// A subscriber gets the message as it was.
func TestASubscriberGetsThePayloadWithItsSecret(t *testing.T) {
	b := startBench(t)
	b.Observe("fakeap.on", "", nil)
	b.Observe("mqtt.start", startInput, nil)
	go func() {
		waitSubscribed(t, b)
		b.Op("mqtt.publish", `{"topic":"t","payload":"pw board-secret-1"}`)
	}()
	lines, stop := b.Stream("mqtt.subscribe", `{"topic":"t","count":1}`) // returns with the first line
	defer stop()
	var a struct{ Observed struct{ Payload string } }
	if err := json.Unmarshal([]byte(<-lines), &a); err != nil || a.Observed.Payload != "pw board-secret-1" {
		t.Fatalf("%+v %v", a, err)
	}
}

package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/core"
)

// radioUser stands for a driver that needs a resource it shares with another driver, as WiFi and Bluetooth share the Pi 4's
// radio (R35).
type radioUser struct {
	name string
	core *core.Core
}

func (r *radioUser) Name() string                       { return r.name }
func (r *radioUser) Health(context.Context) core.Health { return core.Health{Usable: true} }
func (r *radioUser) Start(_ context.Context, c *core.Core) error {
	r.core = c
	return nil
}
func (r *radioUser) Safe(context.Context) error { r.core.Unclaim("radio", r.name); return nil }
func (r *radioUser) Operations() []core.Operation {
	return []core.Operation{
		core.Op(r.name+".on", "Use the radio.", func(context.Context, *core.Call, struct{}) (struct{}, error) {
			return struct{}{}, r.core.Claim(core.Claim{Resource: "radio", Driver: r.name, Use: "on", Free: r.name + ".off",
				Why: "the two share one radio"})
		}, core.Hold),
		core.Op(r.name+".off", "Stop using it.", func(context.Context, *core.Call, struct{}) (struct{}, error) {
			r.core.Unclaim("radio", r.name)
			return struct{}{}, nil
		}, core.Hold),
	}
}

func TestADriverIsRefusedWhileAnotherHoldsASharedResource(t *testing.T) {
	j := startJig(t, core.Options{}, &radioUser{name: "wifi"}, &radioUser{name: "ble"}).take()
	if r := j.op("wifi.on", "{}"); !r.OK {
		t.Fatalf("wifi.on: %s", r.body)
	}
	r := j.op("ble.on", "{}")
	if r.OK || r.status != http.StatusConflict || r.Error.Code != "radio_in_use" {
		t.Fatalf("ble.on while wifi has the radio: %d %s", r.status, r.body)
	}
	if r.Error.Retryable == nil || *r.Error.Retryable {
		t.Errorf("the refusal says it is retryable; the agent has to free the radio first: %s", r.body)
	}
	if r.Error.Details["holder"] != "wifi" || r.Error.Details["use"] != "on" || r.Error.Details["free"] != "wifi.off" {
		t.Errorf("the refusal does not name the holder, its use and how to free it: %s", r.body)
	}
	for _, want := range []string{"wifi", "wifi.off", "the two share one radio"} {
		if !strings.Contains(r.Error.Reason, want) {
			t.Errorf("the reason lacks %q: %s", want, r.Error.Reason)
		}
	}
	// The holder may claim again, such as when it changes what it uses the resource for.
	if r := j.op("wifi.on", "{}"); !r.OK {
		t.Fatalf("wifi.on again: %s", r.body)
	}
	if r := j.op("wifi.off", "{}"); !r.OK {
		t.Fatalf("wifi.off: %s", r.body)
	}
	if r := j.op("ble.on", "{}"); !r.OK {
		t.Fatalf("ble.on after wifi.off: %s", r.body)
	}
	if r := j.op("wifi.on", "{}"); r.OK || r.Error.Details["holder"] != "ble" {
		t.Fatalf("wifi.on while ble has the radio: %s", r.body)
	}
	// Another driver's release does not free what it does not hold.
	if r := j.op("wifi.off", "{}"); !r.OK {
		t.Fatalf("wifi.off: %s", r.body)
	}
	if r := j.op("wifi.on", "{}"); r.OK {
		t.Fatalf("wifi.off freed the radio that ble holds: %s", r.body)
	}
}

func TestTheSafeStateFreesASharedResource(t *testing.T) {
	jig := startJig(t, core.Options{}, &radioUser{name: "wifi"}, &radioUser{name: "ble"})
	j := jig.take()
	if r := j.op("wifi.on", "{}"); !r.OK {
		t.Fatalf("wifi.on: %s", r.body)
	}
	if r := j.op("hold.release", ""); !r.OK {
		t.Fatalf("release: %s", r.body)
	}
	j = jig.take()
	if r := j.op("ble.on", "{}"); !r.OK {
		t.Fatalf("ble.on in a new run: %s", r.body)
	}
}

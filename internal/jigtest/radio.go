package jigtest

import (
	"context"

	"github.com/jescarri/electro-bench/internal/core"
)

// RadioUser is a fake driver that uses the radio which the Pi 4's WiFi and Bluetooth share (R35), as the other of the
// two does. Its operations are radiouser.on, which claims the radio, and radiouser.off, which frees it.
type RadioUser struct{ core *core.Core }

// Name implements core.Driver.
func (*RadioUser) Name() string { return "radiouser" }

// Health implements core.Driver.
func (*RadioUser) Health(context.Context) core.Health { return core.Health{Usable: true} }

// Start implements core.Starter.
func (r *RadioUser) Start(_ context.Context, c *core.Core) error { r.core = c; return nil }

// Safe implements core.Driver.
func (r *RadioUser) Safe(context.Context) error { r.core.Unclaim("radio", "radiouser"); return nil }

// Operations implements core.Driver.
func (r *RadioUser) Operations() []core.Operation {
	return []core.Operation{
		core.Op("radiouser.on", "Use the radio.", func(context.Context, *core.Call, struct{}) (struct{}, error) {
			return struct{}{}, r.core.Claim(core.Claim{Resource: "radio", Driver: "radiouser", Use: "on", Free: "radiouser.off",
				Why: "the fake shares it"})
		}, core.Hold),
		core.Op("radiouser.off", "Stop using it.", func(context.Context, *core.Call, struct{}) (struct{}, error) {
			r.core.Unclaim("radio", "radiouser")
			return struct{}{}, nil
		}, core.Hold),
	}
}

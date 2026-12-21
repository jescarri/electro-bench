// Package sample is an example of a driver for a new kind of instrument: a power relay that only exists in
// memory. It is built into tests, and shows that a driver needs no change to the core, the API or the CLI.
package sample

import (
	"context"
	"sync"

	"github.com/jescarri/electro-bench/internal/core"
)

// Driver is the sample relay.
type Driver struct {
	mu   sync.Mutex
	on   bool
	core *core.Core
}

// Name implements core.Driver.
func (*Driver) Name() string { return "relay" }

// Health implements core.Driver.
func (*Driver) Health(context.Context) core.Health { return core.Health{Usable: true} }

// Start implements core.Starter.
func (d *Driver) Start(_ context.Context, c *core.Core) error {
	d.core = c
	return nil
}

// Safe switches the relay off.
func (d *Driver) Safe(context.Context) error {
	d.set(false)
	return nil
}

func (d *Driver) set(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.on != on {
		d.on = on
		d.core.Event("relay", "switched", map[string]any{"on": on})
	}
}

type state struct {
	On bool `json:"on" jsonschema:"whether the relay is closed"`
}

// Operations implements core.Driver.
func (d *Driver) Operations() []core.Operation {
	return []core.Operation{
		core.Op("relay.set", "Switch the relay on or off.", func(_ context.Context, _ *core.Call, in state) (state, error) {
			d.set(in.On)
			return in, nil
		}, core.Hold),
		core.Op("relay.get", "Read the relay.", func(context.Context, *core.Call, struct{}) (state, error) {
			d.mu.Lock()
			defer d.mu.Unlock()
			return state{d.on}, nil
		}),
	}
}

package board_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/board"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

// asker is a driver that needs to know the connected board.
type asker struct{ core *core.Core }

func (*asker) Name() string                       { return "asker" }
func (*asker) Health(context.Context) core.Health { return core.Health{Usable: true} }
func (*asker) Safe(context.Context) error         { return nil }
func (*asker) Operations() []core.Operation       { return nil }
func (a *asker) Start(_ context.Context, c *core.Core) error {
	a.core = c
	return nil
}

func (a *asker) ask() (id, code string) {
	b, _ := core.Capability[core.ConnectedBoard](a.core)
	id, _, err := b.ConnectedBoard()
	var e *core.Error
	if errors.As(err, &e) {
		code = e.Code
	}
	return id, code
}

// The GPIO lines depend on which board is plugged in, also while its port cannot be used.
func TestTheConnectedBoardIsKnownWhileItsPortFails(t *testing.T) {
	b := newBench(t)
	a := &asker{}
	jigtest.Start(t, core.Options{}, board.New(b.options()), a)
	is := func(id, code string) {
		t.Helper()
		jigtest.Eventually(t, "board \""+id+"\" with \""+code+"\"", func() bool {
			gotID, gotCode := a.ask()
			return gotID == id && gotCode == code
		})
	}
	is("", "board_not_connected")
	b.plug("1-1.1")
	is("mini", "")
	b.unplug("1-1.1")
	is("", "board_not_connected")
	b.mu.Lock()
	b.stuck = true
	b.mu.Unlock()
	b.plug("1-1.2")
	is("bare", "port_unavailable")
}

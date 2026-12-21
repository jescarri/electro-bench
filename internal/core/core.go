// Package core runs the jig's operations. It knows no instruments: those are drivers.
package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
)

// Driver provides the operations of one kind of instrument.
type Driver interface {
	Name() string
	Operations() []Operation
	Health(ctx context.Context) Health
}

// Health says whether a part of the jig is usable, and why not.
type Health struct {
	Usable bool           `json:"usable"`
	Reason string         `json:"reason,omitempty" jsonschema:"why the part is not usable"`
	Detail map[string]any `json:"detail,omitempty"`
}

// Options configure a Core.
type Options struct {
	Clock   Clock
	Log     *slog.Logger
	Version string
}

// Core holds the operations of all drivers and runs them.
type Core struct {
	opts    Options
	clock   Clock
	log     *slog.Logger
	drivers []Driver
	ops     map[string]*Operation
}

// New registers the drivers' operations next to the core's own.
func New(opts Options, drivers ...Driver) (*Core, error) {
	if opts.Clock == nil {
		opts.Clock = NewClock()
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	c := &Core{opts: opts, clock: opts.Clock, log: opts.Log, drivers: drivers, ops: map[string]*Operation{}}
	if err := c.register(c.operations()); err != nil {
		return nil, err
	}
	for _, d := range drivers {
		if err := c.register(d.Operations()); err != nil {
			return nil, fmt.Errorf("driver %s: %w", d.Name(), err)
		}
	}
	return c, nil
}

func (c *Core) register(ops []Operation) error {
	for _, o := range ops {
		if !operationName.MatchString(o.Name) {
			return fmt.Errorf("operation name %q is not <driver>.<action>", o.Name)
		}
		if c.ops[o.Name] != nil {
			return fmt.Errorf("operation %s is defined twice", o.Name)
		}
		c.ops[o.Name] = &o
	}
	return nil
}

// Operations lists every operation by name.
func (c *Core) Operations() []*Operation {
	list := make([]*Operation, 0, len(c.ops))
	for _, o := range c.ops {
		list = append(list, o)
	}
	slices.SortFunc(list, func(a, b *Operation) int { return strings.Compare(a.Name, b.Name) })
	return list
}

// Request is one use of an operation.
type Request struct {
	Operation string
	Input     json.RawMessage
	Client    string // name of the token
	RunID     string // run the client believes it holds
}

// Do runs an operation and returns its result. For a stream operation, observations go to emit as they
// happen and the returned result only matters when it is an error.
func (c *Core) Do(ctx context.Context, req Request, emit func(Result) error) Result {
	op := c.ops[req.Operation]
	if op == nil {
		return Failed(NotFound("unknown_operation", "The jig has no operation %q.", req.Operation))
	}
	if len(req.Input) == 0 {
		req.Input = json.RawMessage("{}")
	}
	shown, secrets, err := op.check(req.Input)
	if err != nil {
		// The input is not logged: it may hold a secret under a misspelled name.
		c.log.Info("operation refused", "operation", op.Name, "client", req.Client, "code", "invalid_input")
		return Failed(err)
	}
	c.log.Info("operation", "operation", op.Name, "client", req.Client, "input", shown)
	observed, err := c.invoke(ctx, op, req, emit)
	if err != nil {
		e := asError(err)
		c.log.Warn("operation failed", "operation", op.Name, "code", e.Code, "reason", scrub(e.Reason, secrets))
		return Failed(e)
	}
	at := Time{c.clock.Now()}
	return Result{OK: true, Observed: observed, At: &at}
}

// invoke runs the operation's code. A panic there is a bug in the jig, not the end of the service.
func (c *Core) invoke(ctx context.Context, op *Operation, req Request, emit func(Result) error) (observed any, err error) {
	defer func() {
		if p := recover(); p != nil {
			c.log.Error("operation panicked", "operation", op.Name, "stack", string(debug.Stack()))
			err = &Error{Code: "internal", Reason: "The operation " + op.Name + " hit a bug in the jig; see its log.", Class: ClassInternal}
		}
	}()
	call := &Call{Client: req.Client, RunID: req.RunID}
	if op.Stream {
		return nil, op.stream(ctx, call, req.Input, &Stream{clock: c.clock, write: emit})
	}
	return op.run(ctx, call, req.Input)
}

// scrub removes secret values from a text, such as an error message of an outside program.
func scrub(text string, secrets []string) string {
	for _, s := range secrets {
		if s != "" {
			text = strings.ReplaceAll(text, s, redacted)
		}
	}
	return text
}

type noInput struct{}

type part struct {
	Name string `json:"name"`
	Health
}

type healthReport struct {
	Version string `json:"version"`
	Parts   []part `json:"parts"`
}

func (c *Core) operations() []Operation {
	return []Operation{
		Op("health", "Report whether each part of the jig is usable, and why not.",
			func(ctx context.Context, _ *Call, _ noInput) (healthReport, error) {
				r := healthReport{Version: c.opts.Version, Parts: []part{}}
				for _, d := range c.drivers {
					r.Parts = append(r.Parts, part{d.Name(), d.Health(ctx)})
				}
				return r, nil
			}),
	}
}

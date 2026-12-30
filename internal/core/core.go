// Package core runs the jig's operations. It knows no instruments: those are drivers.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"
)

// Driver provides the operations of one kind of instrument.
type Driver interface {
	Name() string
	Operations() []Operation
	Health(ctx context.Context) Health
	// Safe brings the driver to its safe state. It is called when a run starts, ends or expires, and when
	// the service starts or stops.
	Safe(ctx context.Context) error
}

// Starter is a driver with work of its own, such as recording. Start gives it the core to report to.
type Starter interface {
	Start(ctx context.Context, c *Core) error
}

// Flusher is a driver that may know more than it has put on the timeline yet. Flush is called before a client's
// changing operation goes on the timeline, so that what was seen before it also stands before it.
type Flusher interface {
	Flush(ctx context.Context) error
}

// Stopper is a driver that lets go of something when the service stops.
type Stopper interface{ Stop() error }

// Health says whether a part of the jig is usable, and why not.
type Health struct {
	Usable bool           `json:"usable"`
	Reason string         `json:"reason,omitempty" jsonschema:"why the part, or something in it, is not usable"`
	Detail map[string]any `json:"detail,omitempty"`
}

// Options configure a Core.
type Options struct {
	Clock       Clock
	Log         *slog.Logger
	Version     string
	DataDir     string
	IdleTimeout time.Duration // a hold without operations expires after this; default 10 minutes
	SafeTimeout time.Duration // for each driver to reach its safe state; default 10 seconds
	DiskLimit   int64         // for runs and bundles together; default 5 GB
	UploadLimit int64         // for one bundle; default 64 MB

	// OpenFile replaces os.OpenFile for what the core saves.
	OpenFile func(name string, flag int, perm fs.FileMode) (*os.File, error)
}

// Core holds the operations of all drivers and runs them.
type Core struct {
	opts    Options
	clock   Clock
	log     *slog.Logger
	drivers []Driver
	ops     map[string]*Operation
	store   *store
	lock    *os.File

	ctx    context.Context // ends when the service stops
	cancel context.CancelCauseFunc

	life sync.Mutex // held while a run starts or ends; taken before mu

	mu       sync.Mutex
	drained  *sync.Cond // an operation or job of the holder ended
	run      *run
	job      *Job               // the running job
	late     []*run             // ended runs that are not saved as ended yet
	unsaved  map[string]JobInfo // ended jobs that the disk had no room for
	stopping bool

	capabilities []any            // see Offer
	claims       map[string]Claim // by resource; see Claim
}

// New registers the drivers' operations next to the core's own.
func New(opts Options, drivers ...Driver) (*Core, error) {
	if opts.Clock == nil {
		opts.Clock = NewClock()
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.IdleTimeout == 0 {
		opts.IdleTimeout = 10 * time.Minute
	}
	if opts.SafeTimeout == 0 {
		opts.SafeTimeout = 10 * time.Second
	}
	if opts.DiskLimit == 0 {
		opts.DiskLimit = 5e9
	}
	if opts.UploadLimit == 0 {
		opts.UploadLimit = 64e6
	}
	if opts.OpenFile == nil {
		opts.OpenFile = os.OpenFile
	}
	c := &Core{opts: opts, clock: opts.Clock, log: opts.Log, drivers: drivers, ops: map[string]*Operation{},
		store: &store{dir: opts.DataDir, limit: opts.DiskLimit, open: opts.OpenFile}}
	c.drained = sync.NewCond(&c.mu)
	c.ctx, c.cancel = context.WithCancelCause(context.Background())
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

// Start opens the data folder, starts the drivers and brings the jig to its safe state.
func (c *Core) Start() error {
	var err error
	if c.lock, err = c.store.lock(); err != nil {
		return err
	}
	if err := c.store.init(); err != nil {
		return err
	}
	if err := c.store.closeCrashed(Time{c.clock.Now()}); err != nil {
		return err
	}
	if err := c.store.failCrashed(Time{c.clock.Now()}); err != nil {
		return err
	}
	for _, d := range c.drivers {
		if s, ok := d.(Starter); ok {
			if err := guard(func() error { return s.Start(c.ctx, c) }); err != nil {
				c.log.Error("a driver did not start", "driver", d.Name(), "error", err)
			}
		}
	}
	c.safeState("service_start")
	c.collect()
	go c.watchExpiry()
	return nil
}

// Close ends the current run, brings the jig to its safe state and stops the drivers.
func (c *Core) Close() {
	c.mu.Lock()
	if c.stopping {
		c.mu.Unlock()
		return
	}
	c.stopping = true
	c.mu.Unlock()
	c.cancel(errStopping)
	c.life.Lock()
	defer c.life.Unlock()
	c.mu.Lock()
	r := c.run
	c.mu.Unlock()
	if r != nil {
		c.end(r, "service_stopped", 0)
		c.saveLate()
	} else {
		c.saveLate()
		c.safeState("service_stop")
	}
	for _, d := range slices.Backward(c.drivers) {
		if s, ok := d.(Stopper); ok {
			if err := guard(s.Stop); err != nil {
				c.log.Error("a driver did not stop cleanly", "driver", d.Name(), "error", err)
			}
		}
	}
	_ = c.lock.Close()
}

// guard turns a panic in a driver into an error.
func guard(f func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return f()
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

// Streams says whether an operation reports many observations while it runs.
func (c *Core) Streams(operation string) bool {
	op := c.ops[operation]
	return op != nil && op.Stream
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
	in, err := op.check(req.Input)
	if err != nil {
		// The input is not logged: it may hold a secret under a misspelled name.
		return c.Refused(op.Name, req.Client, req.RunID, err)
	}
	res := c.perform(ctx, op, req, in, func(ctx context.Context, run string) (any, error) {
		return c.invoke(ctx, op, req, run, in.values(), emit)
	})
	res.Warnings = in.warnings()
	return res
}

// Refused records a request that was refused before it could start, without its input. For the holder it renews
// the hold like any other operation.
func (c *Core) Refused(operation, client, runID string, why error) Result {
	e := asError(why)
	if r, holder, err := c.enter(&Operation{}, client, runID); err == nil && holder {
		defer c.leave(r)
	}
	c.log.Info("operation refused", "operation", operation, "client", client, "code", e.Code)
	c.Event("core", "refused", map[string]any{"operation": operation, "client": client, "code": e.Code})
	return Failed(e)
}

// flush lets the drivers bring the timeline up to date. A slow one does not hold up the operation for long.
func (c *Core) flush(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for _, d := range c.drivers {
		if f, ok := d.(Flusher); ok {
			if err := f.Flush(ctx); err != nil {
				c.log.Warn("the timeline may be out of order", "driver", d.Name(), "error", err)
			}
		}
	}
}

// Now is the time on the clock that the timeline uses.
func (c *Core) Now() Time { return Time{c.clock.Now()} }

// perform admits an operation, puts it and its result on the timeline, and runs do in between.
func (c *Core) perform(ctx context.Context, op *Operation, req Request, in *given,
	do func(ctx context.Context, run string) (any, error)) Result {
	r, holder, err := c.enter(op, req.Client, req.RunID)
	if err != nil {
		e := asError(err)
		c.log.Info("operation refused", "operation", op.Name, "client", req.Client, "code", e.Code)
		c.Event("core", "refused", map[string]any{"operation": op.Name, "client": req.Client, "code": e.Code})
		return Failed(e)
	}
	run := ""
	if holder {
		run = r.info.ID
		defer c.leave(r)
		if op.observer {
			c.watching(r, 1)
			defer c.watching(r, -1)
		}
	}
	if op.NeedsHold {
		c.flush(ctx)
	}
	secrets := hideable(in.values())
	if r != nil {
		r.tl.hide(secrets)
		secrets = r.tl.hidden()
		in.hideParts(secrets)
	}
	c.log.Info("operation", "operation", op.Name, "client", req.Client, "input", scrubMap(in.shown, secrets))
	finish, err := c.note(r, holder, op, req.Client, in.shown)
	if err != nil {
		c.log.Error("cannot write the timeline", "operation", op.Name, "error", err)
		if op.NeedsHold && !op.always { // a change that cannot be recorded is not made
			return Failed(err)
		}
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(c.ctx, func() { cancel(context.Cause(c.ctx)) })()
	if holder && !op.observer {
		defer context.AfterFunc(r.ctx, func() { cancel(context.Cause(r.ctx)) })()
	}
	observed, err := do(ctx, run)
	if err != nil {
		var known, cause *Error
		if !errors.As(err, &known) && errors.As(context.Cause(ctx), &cause) {
			err = cause // the operation was stopped, it did not fail by itself
		}
		e := asError(err)
		c.log.Warn("operation failed", "operation", op.Name, "code", e.Code, "reason", scrub(e.Reason, secrets))
		finish(map[string]any{"ok": false, "error": e})
		res := Failed(e)
		res.Run = run
		return res
	}
	result := map[string]any{"ok": true}
	if !op.recorded && observed != nil {
		if r != nil { // it may have got more secrets meanwhile
			secrets = r.tl.hidden()
		}
		result["observed"] = brief(op.recordedForm(observed, secrets))
	}
	finish(result)
	if t, ok := observed.(takeOut); ok {
		run = t.Run
	}
	at := Time{c.clock.Now()}
	return Result{OK: true, Observed: observed, At: &at, Run: run}
}

// note puts the start of an operation on the timeline. The returned function adds its result.
func (c *Core) note(r *run, holder bool, op *Operation, client string, input map[string]any) (func(map[string]any), error) {
	if r == nil {
		return func(map[string]any) {}, nil
	}
	seq, err := r.tl.append("core", "operation", map[string]any{"operation": op.Name, "client": client, "input": input})
	if err != nil && holder && !errors.Is(err, errTimelineClosed) {
		return func(map[string]any) {}, err
	}
	return func(result map[string]any) {
		result["operation"], result["operation_seq"] = op.Name, seq
		if _, err := r.tl.append("core", "result", result); err != nil && !errors.Is(err, errTimelineClosed) {
			c.log.Error("a result is missing on the timeline", "operation", op.Name, "error", err)
		}
	}, nil
}

// invoke runs the operation's code. A panic there is a bug in the jig, not the end of the service.
func (c *Core) invoke(ctx context.Context, op *Operation, req Request, run string, secrets []string, emit func(Result) error) (observed any, err error) {
	defer func() {
		if p := recover(); p != nil {
			c.log.Error("operation panicked", "operation", op.Name, "stack", string(debug.Stack()))
			err = &Error{Code: "internal", Reason: "The operation " + op.Name + " hit a bug in the jig; see its log.", Class: ClassInternal}
		}
	}()
	call := &Call{Client: req.Client, RunID: req.RunID}
	if op.Stream {
		return nil, op.stream(ctx, call, req.Input, &Stream{clock: c.clock, run: run, write: emit})
	}
	if op.Job {
		work, err := op.start(ctx, call, req.Input)
		if err != nil {
			return nil, err
		}
		return c.startJob(op, run, secrets, work)
	}
	return op.run(ctx, call, req.Input)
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
				r := healthReport{Version: c.opts.Version, Parts: []part{{"storage", c.store.health()}}}
				for _, d := range c.drivers {
					r.Parts = append(r.Parts, part{d.Name(), d.Health(ctx)})
				}
				return r, nil
			}),
		Op("hold.take", "Take the jig for yourself and start a run. Brings the jig to its safe state first.", c.take),
		Op("hold.release", "End your run, bring the jig to its safe state and save the run's record.", c.release, Hold, always),
		Op("hold.status", "Report who holds the jig and until when.", c.holdStatus),
		Op("run.list", "List the saved runs, oldest first.", c.listRuns, Recorded),
		Op("run.timeline", "Read events of a run's timeline.", c.readTimeline, Recorded),
		Op("bundle.list", "List the stored bundles, oldest first. Upload one with jig bundle upload, or PUT /v1/bundles.", c.listBundles),
		Op("job.status", "Report the state of a job.", c.jobStatus),
		Op("job.wait", "Wait until a job ends, and return its result or its error.", c.jobWait),
		Op("job.list", "List the last jobs, oldest first.", c.listJobs),
		StreamOp("run.follow", "Follow a run's timeline live, until the run ends.", c.followTimeline, observer),
	}
}

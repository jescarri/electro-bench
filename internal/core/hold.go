package core

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// run is the current run: the period in which one client holds the jig.
type run struct {
	info   RunInfo
	client string // name of the token that took the jig
	tl     *timeline
	ctx    context.Context
	cancel context.CancelCauseFunc
	unpin  []func()

	// Guarded by Core.mu.
	active    int       // operations and jobs of the holder still running
	observers int       // how many of them only watch
	used      time.Time // when the last one started or ended
	ending    bool
	job       string // the running job, if any

	saveMu sync.Mutex // one save of info at a time

	filesMu sync.Mutex
	files   map[string]*os.File
}

// heldBy says whether a client holds the jig. The run ID alone does not prove it, because everyone can see it;
// the token alone does not either, because two agents may share one.
func (r *run) heldBy(client, runID string) bool { return r.client == client && r.info.ID == runID }

func (c *Core) expiresAt(r *run) Time {
	if r.active > 0 {
		return Time{c.clock.Now().Add(c.opts.IdleTimeout)}
	}
	return Time{r.used.Add(c.opts.IdleTimeout)}
}

func (c *Core) expired(r *run) bool {
	return r.active == 0 && !c.clock.Now().Before(r.used.Add(c.opts.IdleTimeout))
}

var (
	errStopping = Fail("service_stopping", "The jig's service is stopping.")
	errGone     = Fail("client_gone", "The client went away before its run had started.")
	errRunEnded = Refuse("run_ended", false, "The run ended while this operation was running.")
)

// enter admits an operation. For the holder it renews the hold, until leave is called.
func (c *Core) enter(op *Operation, client, runID string) (r *run, holder bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopping {
		return nil, false, errStopping
	}
	r = c.run
	holder = r != nil && r.heldBy(client, runID) && !r.ending && !c.expired(r)
	if op.NeedsHold && !holder {
		return nil, false, c.refusal(runID)
	}
	if holder {
		r.active++
		r.used = c.clock.Now()
	}
	return r, holder, nil
}

func (c *Core) leave(r *run) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r.active--
	r.used = c.clock.Now()
	c.drained.Broadcast()
}

func (c *Core) watching(r *run, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r.observers += n
	c.drained.Broadcast()
}

// refusal says why a client may not change anything. c.mu is held.
func (c *Core) refusal(runID string) *Error {
	r := c.run
	switch {
	case r != nil && (r.ending || c.expired(r)):
		return Refuse("run_ending", true, "The last run is ending. Take the jig again in a moment.")
	case r != nil:
		at := c.expiresAt(r)
		return Refuse("held", true, "%s holds the jig until %s, or longer if they keep using it.", r.info.Holder, at).
			With("holder", r.info.Holder).With("expires_at", at)
	case runID != "":
		return Refuse("run_ended", false, "Run %s has ended. Take the jig again with hold.take.", runID)
	default:
		return Refuse("no_hold", false, "This operation changes something, so take the jig first with hold.take.")
	}
}

type safeResult struct {
	Driver string `json:"driver"`
	Safe   bool   `json:"safe"`
	Error  string `json:"error,omitempty"`
}

// safeState brings every driver to its safe state. One that fails or hangs does not stop the others.
func (c *Core) safeState(why string) []safeResult {
	results := make([]safeResult, len(c.drivers))
	for i := range c.drivers {
		i = len(c.drivers) - 1 - i // the last one started may depend on the ones before it
		d := c.drivers[i]
		ctx, cancel := context.WithTimeout(context.Background(), c.opts.SafeTimeout)
		done := make(chan error, 1)
		go func() {
			done <- guard(func() error { return d.Safe(ctx) })
		}()
		var err error
		select {
		case err = <-done:
		case <-ctx.Done():
			err = errors.New("no answer in time")
		}
		cancel()
		results[i] = safeResult{Driver: d.Name(), Safe: err == nil}
		data := map[string]any{"why": why, "driver": d.Name(), "safe": err == nil}
		if err != nil {
			results[i].Error = err.Error()
			data["error"] = err.Error()
			c.log.Error("a driver did not reach its safe state", "driver", d.Name(), "why", why, "error", err)
		}
		c.Event("core", "safe_state", data)
	}
	return results
}

type takeOut struct {
	Run         string       `json:"run" jsonschema:"send this with every changing operation"`
	Holder      string       `json:"holder"`
	ExpiresAt   Time         `json:"expires_at"`
	IdleSeconds int          `json:"idle_seconds" jsonschema:"the hold expires after this long without an operation"`
	SafeState   []safeResult `json:"safe_state"`
}

type takeIn struct {
	Label string `json:"label,omitempty" jsonschema:"who or what this run is for, shown to others with the token's name"`
}

func (c *Core) take(ctx context.Context, call *Call, in takeIn) (takeOut, error) {
	if len(in.Label) > 100 {
		return takeOut{}, BadInput("The label is longer than 100 characters.")
	}
	c.life.Lock()
	defer c.life.Unlock()
	c.mu.Lock()
	stopping, old := c.stopping, c.run
	due := old != nil && c.expired(old)
	var refusal *Error
	if old != nil && !due {
		refusal = c.refusal("")
	}
	c.mu.Unlock()
	if stopping {
		return takeOut{}, errStopping
	}
	if refusal != nil {
		return takeOut{}, refusal
	}
	if due {
		c.end(old, "expired", 0)
	}
	if s, ok := c.clock.(interface{ Sync() }); ok {
		s.Sync()
	}
	c.collect()
	c.saveLate()
	holder := call.Client
	if in.Label != "" {
		holder += " (" + in.Label + ")"
	}
	if ctx.Err() != nil { // the client left while it waited, so nobody would release the run
		return takeOut{}, c.goneOrStopping()
	}
	r, err := c.newRun(call.Client, holder)
	if err != nil {
		return takeOut{}, err
	}
	c.mu.Lock()
	r.used = c.clock.Now()
	r.active = 1 // the safe state may take a while; it does not count as idle time
	c.run = r
	c.mu.Unlock()
	safe := c.safeState("run_start")
	c.leave(r)
	if ctx.Err() != nil {
		why := c.goneOrStopping()
		if why == errGone { // otherwise Close ends the run, with its own reason
			c.end(r, "client_gone", 0)
		}
		return takeOut{}, why
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return takeOut{Run: r.info.ID, Holder: holder, ExpiresAt: c.expiresAt(r),
		IdleSeconds: int(c.opts.IdleTimeout / time.Second), SafeState: safe}, nil
}

// goneOrStopping says why a client's request ended early.
func (c *Core) goneOrStopping() *Error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopping {
		return errStopping
	}
	return errGone
}

func (c *Core) newRun(client, holder string) (*run, error) {
	now := Time{c.clock.Now()}
	r := &run{client: client, files: map[string]*os.File{},
		info: RunInfo{ID: newID(now.Time), Holder: holder, Started: now, Bundles: []string{}, Version: c.opts.Version}}
	dir := c.store.runDir(r.info.ID)
	r.unpin = append(r.unpin, c.store.pin(dir))
	err := os.Mkdir(dir, 0o700)
	if err == nil {
		err = c.store.saveRun(r.info)
	}
	if err == nil {
		var f *os.File
		if f, err = c.store.open(filepath.Join(dir, timelineFile), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600); err == nil {
			r.tl = newTimeline(f, c.clock)
			if _, err = r.tl.append("core", "run_start", map[string]any{"run": r.info.ID, "holder": holder}); err != nil {
				_ = r.tl.close()
			}
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		for _, f := range r.unpin {
			f()
		}
		return nil, err
	}
	r.ctx, r.cancel = context.WithCancelCause(c.ctx)
	return r, nil
}

// saveRun saves what is known about a run now. Two operations of a run may want that at once.
func (c *Core) saveRun(r *run) error {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	c.mu.Lock()
	info := r.info
	info.Bundles = slices.Clone(info.Bundles)
	c.mu.Unlock()
	return c.store.saveRun(info)
}

// saveLate saves the ended runs and jobs for which the disk had no room at the time.
func (c *Core) saveLate() {
	c.mu.Lock()
	late, jobs := c.late, maps.Clone(c.unsaved)
	c.late = nil
	c.mu.Unlock()
	for _, r := range late {
		if err := c.saveRun(r); err != nil {
			c.mu.Lock()
			c.late = append(c.late, r)
			c.mu.Unlock()
		}
	}
	for id, info := range jobs {
		if err := c.store.saveJob(info); err == nil {
			c.mu.Lock()
			delete(c.unsaved, id)
			c.mu.Unlock()
		}
	}
}

// end ends a run: it stops the run's operations, reaches the safe state and saves the record.
// c.life is held. self is the number of active operations that belong to the caller.
func (c *Core) end(r *run, reason string, self int) []safeResult {
	c.mu.Lock()
	r.ending = true
	c.mu.Unlock()
	r.cancel(errRunEnded)

	c.mu.Lock()
	giveUp := time.AfterFunc(c.opts.SafeTimeout, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		self = r.active
		c.drained.Broadcast()
	})
	for r.active-r.observers > self {
		c.drained.Wait()
	}
	c.mu.Unlock()
	giveUp.Stop()

	safe := c.safeState("run_end")
	if _, err := r.tl.append("core", "run_end", map[string]any{"reason": reason}); err != nil {
		c.log.Error("the end of the run is not on its timeline", "run", r.info.ID, "error", err)
	}
	c.mu.Lock()
	c.run = nil
	now := Time{c.clock.Now()}
	r.info.Ended, r.info.EndReason = &now, reason
	unpin := r.unpin
	r.unpin = nil
	c.mu.Unlock()
	id := r.info.ID
	saved := c.saveRun(r)
	if saved != nil { // the disk may be full: make room and try again
		c.collect()
		saved = c.saveRun(r)
	}
	if saved != nil {
		c.mu.Lock()
		c.late = append(c.late, r)
		c.mu.Unlock()
	}
	if err := errors.Join(r.tl.close(), r.closeFiles(), saved); err != nil {
		c.log.Error("the run's record is not complete", "run", id, "error", err)
	}
	for _, f := range unpin {
		f()
	}
	c.log.Info("run ended", "run", id, "reason", reason)
	c.collect()
	return safe
}

type releaseOut struct {
	Run       string       `json:"run"`
	SafeState []safeResult `json:"safe_state"`
}

func (c *Core) release(_ context.Context, call *Call, _ noInput) (releaseOut, error) {
	c.life.Lock()
	defer c.life.Unlock()
	c.mu.Lock()
	r := c.run
	if r == nil || r.ending || !r.heldBy(call.Client, call.RunID) { // two releases at once
		c.mu.Unlock()
		return releaseOut{}, errRunEnded
	}
	if r.job != "" {
		job := r.job
		c.mu.Unlock()
		return releaseOut{}, Refuse("job_running", true, "Job %s is still running. Wait for it with job.wait.", job).With("job", job)
	}
	c.mu.Unlock()
	return releaseOut{Run: r.info.ID, SafeState: c.end(r, "released", 1)}, nil
}

type holdStatus struct {
	Held      bool   `json:"held"`
	Yours     bool   `json:"yours" jsonschema:"whether the token and run ID sent with this request hold the jig"`
	Holder    string `json:"holder,omitempty"`
	Since     *Time  `json:"since,omitempty"`
	Ending    bool   `json:"ending,omitempty" jsonschema:"the run is ending: nobody can use the jig until that is done"`
	ExpiresAt *Time  `json:"expires_at,omitempty" jsonschema:"when the hold ends without another operation; absent while the run ends"`
}

func (c *Core) holdStatus(_ context.Context, call *Call, _ noInput) (holdStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.run
	if r == nil {
		return holdStatus{}, nil
	}
	s := holdStatus{Held: true, Yours: r.heldBy(call.Client, call.RunID), Holder: r.info.Holder, Since: &r.info.Started,
		Ending: r.ending || c.expired(r)}
	if !s.Ending {
		at := c.expiresAt(r)
		s.ExpiresAt = &at
	}
	return s, nil
}

// watchExpiry ends the run when its hold expires, and keeps the disk below its limit.
func (c *Core) watchExpiry() {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	collected := time.Now()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
		}
		c.mu.Lock()
		due := c.run != nil && !c.run.ending && c.expired(c.run)
		c.mu.Unlock()
		if due {
			c.life.Lock()
			c.mu.Lock()
			r := c.run
			due = r != nil && !r.ending && c.expired(r)
			c.mu.Unlock()
			if due {
				c.end(r, "expired", 0)
			}
			c.life.Unlock()
		}
		if time.Since(collected) > time.Minute {
			c.collect()
			c.saveLate()
			collected = time.Now()
		}
	}
}

var traffic = &Operation{NeedsHold: true}

// Use admits work that the holder does outside an operation, such as traffic through the web proxy. It refuses a
// client that does not hold the jig under runID, and otherwise renews the hold until done is called. The returned
// context ends with the run, also when the hold expires.
func (c *Core) Use(client, runID string) (ctx context.Context, done func(), err error) {
	r, _, err := c.enter(traffic, client, runID)
	if err != nil {
		return nil, nil, err
	}
	var once sync.Once
	return r.ctx, func() { once.Do(func() { c.leave(r) }) }, nil
}

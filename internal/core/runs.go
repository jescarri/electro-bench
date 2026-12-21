package core

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

// Event puts something a driver did or saw on the current run's timeline. Without a run it is dropped.
func (c *Core) Event(source, typ string, data map[string]any) {
	c.mu.Lock()
	r := c.run
	c.mu.Unlock()
	if r == nil {
		return
	}
	if _, err := r.tl.append(source, typ, data); err != nil && !errors.Is(err, errTimelineClosed) {
		c.log.Error("an event is missing on the timeline", "source", source, "type", typ, "error", err)
	}
}

// Secrets returns the secret values that clients sent during the current run. What a driver reports as text is
// scrubbed on the timeline; this is for what it reports in another form.
func (c *Core) Secrets() []string {
	c.mu.Lock()
	r := c.run
	c.mu.Unlock()
	if r == nil {
		return nil
	}
	r.tl.mu.Lock()
	defer r.tl.mu.Unlock()
	return slices.Clone(r.tl.secrets)
}

// Redacted stands for a secret on the timeline.
const Redacted = redacted

var recordFile = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// Record appends raw bytes to a file in the current run's record, such as a serial log. It returns the run's
// ID and the offset the bytes start at. Without a run nothing is written and the ID is empty.
func (c *Core) Record(name string, p []byte) (runID string, offset int64, err error) {
	if !recordFile.MatchString(name) {
		return "", 0, Broken("internal", "bad record file name %q", name)
	}
	c.mu.Lock()
	r := c.run
	c.mu.Unlock()
	if r == nil {
		return "", 0, nil
	}
	r.filesMu.Lock()
	defer r.filesMu.Unlock()
	if r.files == nil {
		return "", 0, nil // the run just ended
	}
	f := r.files[name]
	if f == nil {
		if f, err = c.store.open(filepath.Join(c.store.runDir(r.info.ID), name), os.O_CREATE|os.O_RDWR, 0o600); err != nil {
			return "", 0, err
		}
		r.files[name] = f
	}
	if offset, err = f.Seek(0, io.SeekEnd); err != nil {
		return "", 0, err
	}
	_, err = f.Write(p)
	return r.info.ID, offset, err
}

// ReadRecord reads back bytes that Record wrote during the current run.
func (c *Core) ReadRecord(runID, name string, offset int64, p []byte) (int, error) {
	c.mu.Lock()
	r := c.run
	c.mu.Unlock()
	if r == nil || r.info.ID != runID {
		return 0, fs.ErrNotExist
	}
	r.filesMu.Lock()
	defer r.filesMu.Unlock()
	f := r.files[name]
	if f == nil {
		return 0, fs.ErrNotExist
	}
	return f.ReadAt(p, offset)
}

func (r *run) closeFiles() error {
	r.filesMu.Lock()
	defer r.filesMu.Unlock()
	var errs []error
	for _, f := range r.files {
		errs = append(errs, f.Sync(), f.Close())
	}
	r.files = nil
	return errors.Join(errs...)
}

type runList struct {
	Runs []RunInfo `json:"runs"`
}

func (c *Core) listRuns(context.Context, *Call, noInput) (runList, error) {
	list, err := c.store.runs()
	return runList{list}, err
}

type timelineIn struct {
	Run   string `json:"run,omitempty" jsonschema:"run ID; default the current run"`
	After int64  `json:"after,omitempty" jsonschema:"only events with a higher seq"`
	Limit int    `json:"limit,omitempty" jsonschema:"at most this many events, up to 1000; default 200"`
}

type timelineOut struct {
	Run    string  `json:"run"`
	Events []Event `json:"events"`
	Next   int64   `json:"next" jsonschema:"use as after to read on"`
	Ended  bool    `json:"ended" jsonschema:"the run is over, so no events will be added"`
}

// timelineOf finds a run's timeline. The returned function must be called when done.
func (c *Core) timelineOf(id string) (string, *timeline, func(), error) {
	c.mu.Lock()
	r := c.run
	c.mu.Unlock()
	if r != nil && (id == "" || id == r.info.ID) {
		return r.info.ID, r.tl, func() {}, nil
	}
	if id == "" {
		return "", nil, nil, NotFound("no_run", "There is no current run; name one from run.list.")
	}
	unpin := c.store.pin(c.store.runDir(id))
	if _, err := c.store.loadRun(id); err != nil {
		unpin()
		return "", nil, nil, err
	}
	f, err := os.Open(filepath.Join(c.store.runDir(id), timelineFile))
	if err != nil {
		unpin()
		return "", nil, nil, err
	}
	done := func() { _ = f.Close(); unpin() }
	info, err := f.Stat()
	if err != nil {
		done()
		return "", nil, nil, err
	}
	return id, &timeline{f: f, size: info.Size(), closed: true}, done, nil
}

func (c *Core) readTimeline(_ context.Context, _ *Call, in timelineIn) (timelineOut, error) {
	switch {
	case in.Limit == 0:
		in.Limit = 200
	case in.Limit < 0 || in.Limit > 1000:
		return timelineOut{}, BadInput("limit is not between 1 and 1000.")
	}
	id, tl, done, err := c.timelineOf(in.Run)
	if err != nil {
		return timelineOut{}, err
	}
	defer done()
	_, ended := tl.watch()
	events, err := tl.read(in.After, in.Limit)
	if err != nil {
		return timelineOut{}, err
	}
	out := timelineOut{Run: id, Events: events, Next: in.After, Ended: ended}
	if len(events) > 0 {
		out.Next = events[len(events)-1].Seq
	}
	return out, nil
}

type followIn struct {
	Run   string `json:"run,omitempty" jsonschema:"run ID; default the current run"`
	After int64  `json:"after,omitempty" jsonschema:"only events with a higher seq"`
}

func (c *Core) followTimeline(ctx context.Context, _ *Call, in followIn, emit func(Event) error) error {
	_, tl, done, err := c.timelineOf(in.Run)
	if err != nil {
		return err
	}
	defer done()
	for {
		changed, ended := tl.watch()
		for {
			events, err := tl.read(in.After, 100)
			if err != nil {
				return err
			}
			for _, e := range events {
				if err := emit(e); err != nil {
					return err
				}
				in.After = e.Seq
			}
			if len(events) < 100 {
				break
			}
		}
		if ended {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// RunRecord returns a function that writes the record of an ended run as a compressed tar.
func (c *Core) RunRecord(id string) (write func(io.Writer) error, err error) {
	unpin := c.store.pin(c.store.runDir(id))
	info, err := c.store.loadRun(id)
	if err == nil && info.Ended == nil {
		err = Refuse("run_active", true, "Run %s has not ended. Release the jig first, or read run.timeline.", id)
	}
	if err != nil {
		unpin()
		return nil, asError(err)
	}
	return func(w io.Writer) error {
		defer unpin()
		return c.store.writeRecord(id, w)
	}, nil
}

func (c *Core) collect() {
	deleted, err := c.store.collect()
	if len(deleted) > 0 {
		c.log.Info("deleted the oldest data to stay below the disk limit", "deleted", deleted)
	}
	if err != nil {
		c.log.Error("cannot delete old data", "error", err)
	}
}

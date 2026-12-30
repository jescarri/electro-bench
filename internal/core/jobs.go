package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
)

// JobInfo describes work that goes on after the request that started it, such as a flash.
type JobInfo struct {
	Job       string  `json:"job"`
	Operation string  `json:"operation"`
	Run       string  `json:"run"`
	State     string  `json:"state" enum:"running,succeeded,failed"`
	Step      string  `json:"step,omitempty" jsonschema:"what the job is doing, or did last"`
	Percent   float64 `json:"percent" jsonschema:"progress of the step"`
	Started   Time    `json:"started"`
	Ended     *Time   `json:"ended,omitempty"`
	Result    any     `json:"result,omitempty" jsonschema:"what the operation observed, when it succeeded"`
	Error     *Error  `json:"error,omitempty" jsonschema:"why it failed"`
}

// savedJob is a job on disk.
type savedJob struct {
	JobInfo
	Class Class `json:"error_class,omitempty"`
}

// Job lets an operation report its progress.
type Job struct {
	core *Core

	mu       sync.Mutex
	info     JobInfo
	finished chan struct{}
}

// Progress says what the job is doing and how far that is, in percent.
func (j *Job) Progress(step string, percent float64) {
	j.mu.Lock()
	next := step != j.info.Step
	j.info.Step, j.info.Percent = step, percent
	id := j.info.Job
	j.mu.Unlock()
	if next {
		j.core.Event("core", "job_step", map[string]any{"job": id, "step": step})
	}
}

func (j *Job) snapshot() JobInfo {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.info
}

const (
	keptJobs = 200 // finished jobs whose result can still be read
	running  = "running"
)

// JobOp defines an operation that runs as a job. prepare checks the request and may refuse it; the function
// it returns does the work, also when the client is gone. The work needs the hold and keeps it.
func JobOp[In, Out any](name, description string,
	prepare func(context.Context, *Call, In) (func(context.Context, *Job) (Out, error), error)) Operation {
	o := describe[In, JobInfo](name, description, []Need{Hold})
	o.Job = true
	result, err := schemaFor[Out](map[*jsonschema.Schema]string{})
	if err != nil {
		panic(fmt.Sprintf("operation %s: result: %v", name, err))
	}
	o.Output.Properties["result"] = result
	o.start = func(ctx context.Context, call *Call, raw json.RawMessage) (func(context.Context, *Job) (any, error), error) {
		in, err := decode[In](raw)
		if err != nil {
			return nil, err
		}
		work, err := prepare(ctx, call, in)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, j *Job) (any, error) { return work(ctx, j) }, nil
	}
	return o
}

func init() { schemaTypes[reflect.TypeFor[*Error]()] = &jsonschema.Schema{Type: "object"} }

func (s *store) jobFile(id string) string { return filepath.Join(s.dir, "jobs", id+".json") }

func (s *store) saveJob(info JobInfo) error {
	saved := savedJob{JobInfo: info}
	if info.Error != nil {
		saved.Class = info.Error.Class
	}
	return s.writeJSON(s.jobFile(info.Job), saved)
}

func (s *store) loadJob(id string) (JobInfo, error) {
	missing := NotFound("unknown_job", "There is no job %q. The results of the last %d jobs are kept.", id, keptJobs)
	if !runID.MatchString(id) { // jobs have IDs of the same form
		return JobInfo{}, missing
	}
	b, err := os.ReadFile(s.jobFile(id))
	if errors.Is(err, fs.ErrNotExist) {
		return JobInfo{}, missing
	}
	var saved savedJob
	if err == nil {
		err = json.Unmarshal(b, &saved)
	}
	if saved.Error != nil {
		saved.Error.Class = saved.Class
	}
	return saved.JobInfo, err
}

// jobIDs lists the saved jobs, oldest first.
func (s *store) jobIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, "jobs"))
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// failCrashed marks the jobs that ended with the last service.
func (s *store) failCrashed(now Time) error {
	ids, err := s.jobIDs()
	if err != nil {
		return err
	}
	for _, id := range ids {
		info, err := s.loadJob(id)
		if err != nil || info.State != running {
			continue
		}
		info.State, info.Ended = "failed", &now
		info.Error = Fail("service_restarted", "The jig's service ended while the job was running, so its outcome is unknown.")
		if err := s.saveJob(info); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) forgetOldJobs() {
	ids, err := s.jobIDs()
	if err != nil {
		return
	}
	for _, id := range ids[:max(0, len(ids)-keptJobs)] {
		_ = os.Remove(s.jobFile(id))
	}
}

// startJob runs work in the background for the holder of a run.
func (c *Core) startJob(op *Operation, runID string, secrets []string, work func(context.Context, *Job) (any, error)) (JobInfo, error) {
	now := Time{c.clock.Now()}
	j := &Job{core: c, finished: make(chan struct{}),
		info: JobInfo{Job: newID(now.Time), Operation: op.Name, Run: runID, State: running, Started: now}}
	id := j.info.Job
	c.mu.Lock()
	r := c.run
	switch {
	case r == nil || r.info.ID != runID || r.ending:
		c.mu.Unlock()
		return JobInfo{}, errRunEnded
	case r.job != "":
		other := r.job
		c.mu.Unlock()
		return JobInfo{}, Refuse("job_running", true, "Job %s is still running. Wait for it with job.wait.", other).With("job", other)
	}
	r.job = id
	r.active++
	c.job = j
	c.mu.Unlock()
	done := func() {
		c.mu.Lock()
		r.job, c.job = "", nil
		c.mu.Unlock()
		close(j.finished)
		c.leave(r)
	}
	if err := c.store.saveJob(j.info); err != nil {
		done()
		return JobInfo{}, err
	}
	started := j.info
	go func() {
		defer done()
		var result any
		err := guard(func() (err error) {
			result, err = work(r.ctx, j)
			return err
		})
		if err != nil && r.ctx.Err() != nil {
			err = context.Cause(r.ctx)
			if c.ctx.Err() != nil {
				err = errStopping
			}
		}
		ended := Time{c.clock.Now()}
		j.mu.Lock()
		j.info.Ended = &ended
		event := map[string]any{"job": id, "operation": op.Name}
		if err != nil {
			e := *asError(err)
			e.Reason = scrub(e.Reason, secrets)
			j.info.State, j.info.Error = "failed", &e
			event["error"] = &e
		} else {
			j.info.State, j.info.Percent, j.info.Result = "succeeded", 100, result
			event["result"] = brief(result)
		}
		event["state"] = j.info.State
		info := j.info
		j.mu.Unlock()
		c.log.Info("job ended", "job", id, "operation", op.Name, "state", info.State)
		err = c.store.saveJob(info)
		if err != nil { // the disk may be full: make room and try again
			c.collect()
			err = c.store.saveJob(info)
		}
		if err != nil {
			c.log.Error("a job's result is only kept until the service ends", "job", id, "error", err)
			c.mu.Lock()
			if c.unsaved == nil {
				c.unsaved = map[string]JobInfo{}
			}
			c.unsaved[id] = info
			c.mu.Unlock()
		}
		c.Event("core", "job_ended", event)
		c.store.forgetOldJobs()
	}()
	return started, nil
}

type jobIn struct {
	Job string `json:"job" jsonschema:"job ID"`
}

func (c *Core) jobInfo(id string) (JobInfo, *Job, error) {
	c.mu.Lock()
	j := c.job
	ended, unsaved := c.unsaved[id]
	c.mu.Unlock()
	if unsaved {
		return ended, nil, nil
	}
	if j != nil && j.snapshot().Job == id {
		return j.snapshot(), j, nil
	}
	info, err := c.store.loadJob(id)
	return info, nil, err
}

func (c *Core) jobStatus(_ context.Context, _ *Call, in jobIn) (JobInfo, error) {
	info, _, err := c.jobInfo(in.Job)
	return info, err
}

type jobWaitIn struct {
	Job       string `json:"job" jsonschema:"job ID"`
	TimeoutMS int    `json:"timeout_ms,omitempty" jsonschema:"return the state so far after this time, up to 600000; default 600000"`
}

// jobWait waits for a job. A failed job is a jig error here, so that nobody takes it for a success.
func (c *Core) jobWait(ctx context.Context, _ *Call, in jobWaitIn) (JobInfo, error) {
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 600_000
	}
	if in.TimeoutMS < 0 || in.TimeoutMS > 600_000 {
		return JobInfo{}, BadInput("timeout_ms is not between 1 and 600000.")
	}
	info, j, err := c.jobInfo(in.Job)
	if err != nil {
		return info, err
	}
	if j != nil {
		timer := time.NewTimer(time.Duration(in.TimeoutMS) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return info, ctx.Err()
		case <-timer.C:
		case <-j.finished:
		}
		info = j.snapshot()
	}
	if info.Error != nil {
		return info, info.Error.With("job", info.Job)
	}
	return info, nil
}

type jobList struct {
	Jobs []JobInfo `json:"jobs"`
}

func (c *Core) listJobs(context.Context, *Call, noInput) (jobList, error) {
	ids, err := c.store.jobIDs()
	out := jobList{Jobs: []JobInfo{}}
	for _, id := range ids {
		if info, _, err := c.jobInfo(id); err == nil {
			out.Jobs = append(out.Jobs, info)
		}
	}
	slices.SortStableFunc(out.Jobs, func(a, b JobInfo) int { return a.Started.Compare(b.Started.Time) })
	return out, err
}

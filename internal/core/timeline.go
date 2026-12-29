package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Event is one entry of a run's timeline.
type Event struct {
	Seq    int64          `json:"seq"`
	At     Time           `json:"at"`
	Source string         `json:"source" jsonschema:"the driver, or core"`
	Type   string         `json:"type"`
	Data   map[string]any `json:"data,omitempty"`
}

const (
	indexEvery  = 256
	maxObserved = 4 << 10 // larger observations are left out of the timeline
	minSecret   = 4       // shorter secrets are only replaced in their own fields
)

var errTimelineClosed = errors.New("the timeline is closed")

// timeline is the ordered events of one run, kept in a file of one JSON object per line.
type timeline struct {
	clock Clock

	mu      sync.Mutex
	f       *os.File
	size    int64
	seq     int64
	last    time.Time
	index   []int64 // offset of every indexEvery-th event
	secrets []string
	changed chan struct{} // closed and replaced on every change
	closed  bool          // the run has ended
	readers int
}

func newTimeline(f *os.File, clock Clock) *timeline {
	return &timeline{clock: clock, f: f, changed: make(chan struct{})}
}

func (t *timeline) hide(secrets []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range secrets {
		if len(s) >= minSecret {
			t.secrets = append(t.secrets, s)
		}
	}
}

// append adds an event and returns its number.
func (t *timeline) append(source, typ string, data map[string]any) (int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, errTimelineClosed
	}
	now := t.clock.Now()
	if now.Before(t.last) {
		now = t.last
	}
	b, err := json.Marshal(Event{Seq: t.seq + 1, At: Time{now}, Source: source, Type: typ, Data: t.scrubbed(data)})
	if err != nil {
		return 0, err
	}
	if n, err := t.f.Write(append(b, '\n')); err != nil {
		if n > 0 { // do not leave half a line behind
			_ = t.f.Truncate(t.size)
			_, _ = t.f.Seek(t.size, io.SeekStart)
		}
		return 0, err
	}
	if t.seq%indexEvery == 0 {
		t.index = append(t.index, t.size)
	}
	t.size += int64(len(b)) + 1
	t.seq++
	t.last = now
	close(t.changed)
	t.changed = make(chan struct{})
	return t.seq, nil
}

// scrubbed replaces the values of this run's secrets wherever they turn up, such as in an error message.
func (t *timeline) scrubbed(data map[string]any) map[string]any {
	if len(t.secrets) == 0 || data == nil {
		return data
	}
	b, err := json.Marshal(data)
	if err != nil {
		return data
	}
	var v map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return data
	}
	return scrubValue(v, t.secrets).(map[string]any)
}

func scrubValue(v any, secrets []string) any {
	switch v := v.(type) {
	case string:
		return scrub(v, secrets)
	case map[string]any:
		for k, e := range v {
			v[k] = scrubValue(e, secrets)
		}
	case []any:
		for i, e := range v {
			v[i] = scrubValue(e, secrets)
		}
	}
	return v
}

// close ends the timeline. Its file stays open until the last reader has released it.
func (t *timeline) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	close(t.changed)
	t.changed = make(chan struct{})
	err := t.f.Sync()
	if t.readers == 0 {
		err = errors.Join(err, t.f.Close())
	}
	return err
}

// open keeps the file open for a reader until release is called. It returns false when the file is closed already.
func (t *timeline) open() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed && t.readers == 0 {
		return false
	}
	t.readers++
	return true
}

func (t *timeline) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.readers--; t.closed && t.readers == 0 {
		_ = t.f.Close() // close has written it to the disk
	}
}

// watch returns a channel that closes when something changes, and whether the timeline has ended.
func (t *timeline) watch() (<-chan struct{}, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.changed, t.closed
}

// read returns up to limit events after the given number, as they are stored.
func (t *timeline) read(after int64, limit int) ([]Event, error) {
	t.mu.Lock()
	size, start, skip := t.size, int64(0), max(after, 0)
	if i := min(skip/indexEvery, int64(len(t.index))-1); i >= 0 {
		start, skip = t.index[i], skip-i*indexEvery
	}
	f := t.f
	t.mu.Unlock()
	return readEvents(io.NewSectionReader(f, start, size-start), skip, limit)
}

func readEvents(r io.Reader, skip int64, limit int) ([]Event, error) {
	events := []Event{}
	br := bufio.NewReaderSize(r, 64<<10)
	for len(events) < limit {
		line, err := br.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return events, nil // a last line cut off by a crash is no event
		}
		if err != nil {
			return nil, err
		}
		if skip > 0 {
			skip--
			continue
		}
		var e Event
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&e); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, nil
}

// brief makes an observation fit for the timeline.
func brief(observed any) any {
	b, err := json.Marshal(observed)
	if err != nil || len(b) <= maxObserved {
		return observed
	}
	return map[string]any{"left_out_bytes": len(b)}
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

package board

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jescarri/electro-bench/internal/core"
)

const (
	ringSize = 4 << 20 // bytes of the serial log kept in memory
	maxLine  = 1 << 10 // longer lines are split on the timeline
	lineIdle = time.Second
)

// chunk is a piece of the serial log on its way to the run record.
type chunk struct {
	board string
	pos   int64
	data  []byte
	at    core.Time     // when it arrived
	run   core.RunRef   // the run that it arrived in
	last  bool          // with flush: nothing more will come for this run
	flush chan struct{} // closed when everything before it is recorded; no data
	keep  bool          // with flush: a line that has not ended stays as it is
	end   bool          // the recorder ends here; no data
}

// segment says where in the current run's record a part of the serial log is.
type segment struct {
	run, file  string
	pos, start int64 // position in the log, and offset in the file, of the first byte
	size       int64
}

// recorder keeps the serial log. A position counts the bytes received since the service started.
// It takes bytes in at once, and writes them to the run's record later, so that a slow disk loses nothing.
type recorder struct {
	core  *core.Core
	queue chan chunk
	quit  chan struct{} // closed when the driver stops; what comes later is dropped
	done  chan struct{}

	masking sync.Mutex // taken before mu
	mask    core.Masker

	mu       sync.Mutex
	ring     []byte // the last bytes received
	end      int64  // position after the last byte
	mark     int64  // where reading starts by default: the last reset, or the start of the run
	segments []segment
	changed  chan struct{} // closed and replaced when bytes arrive or the port changes
}

func newRecorder(c *core.Core) *recorder {
	r := &recorder{core: c, queue: make(chan chunk, 8192), quit: make(chan struct{}), done: make(chan struct{}), changed: make(chan struct{})}
	go r.save()
	return r
}

// add takes in bytes from the port.
func (r *recorder) add(board string, p []byte) {
	data := append([]byte(nil), p...)
	r.mu.Lock()
	pos := r.end
	r.end += int64(len(data))
	r.ring = append(r.ring, data...)
	if len(r.ring) > 2*ringSize {
		r.ring = append(make([]byte, 0, 2*ringSize+64<<10), r.ring[len(r.ring)-ringSize:]...)
	}
	r.wake()
	r.mu.Unlock()
	select {
	case r.queue <- chunk{board: board, pos: pos, data: data, at: r.core.Now(), run: r.core.CurrentRun()}:
	case <-r.quit:
	}
}

// wake tells everyone waiting to look again. r.mu is held.
func (r *recorder) wake() {
	close(r.changed)
	r.changed = make(chan struct{})
}

func (r *recorder) signal() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wake()
}

func (r *recorder) position() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.end
}

// setMark makes reading start here by default.
func (r *recorder) setMark() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mark = r.end
	return r.end
}

// from returns the position to read from, and a channel that closes when there may be more to read.
func (r *recorder) from(asked *int64) (int64, <-chan struct{}, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if asked == nil {
		return r.mark, r.changed, nil
	}
	if *asked < 0 || *asked > r.end {
		return 0, nil, core.BadInput("Position %d is not in the serial log, which ends at %d.", *asked, r.end)
	}
	return *asked, r.changed, nil
}

// read copies bytes from a position. It returns 0 at the end of the log.
func (r *recorder) read(pos int64, p []byte) (int, error) {
	r.mu.Lock()
	oldest := r.end - int64(len(r.ring))
	if pos >= oldest {
		defer r.mu.Unlock()
		return copy(p, r.ring[pos-oldest:]), nil
	}
	i := sort.Search(len(r.segments), func(i int) bool { return r.segments[i].pos > pos }) - 1
	var s segment
	if i >= 0 {
		s = r.segments[i]
	}
	r.mu.Unlock()
	if i >= 0 && pos < s.pos+s.size {
		n, err := r.core.ReadRecord(s.run, s.file, s.start+pos-s.pos, p[:min(int64(len(p)), s.pos+s.size-pos)])
		if err == nil || (errors.Is(err, io.EOF) && n > 0) {
			return n, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}
	}
	return 0, core.NotFound("position_gone", "The serial log before position %d is no longer in memory. If it belongs to a run, it is in that run's record.", oldest).
		With("oldest", oldest)
}

// hidden returns parts of the log, each given by its two positions, without what belongs to a secret. ok is false
// when the log around them is gone, so that nobody can tell.
func (r *recorder) hidden(parts []int64, secrets []string) (texts []string, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = r.sync(ctx, chunk{keep: true}) // so that the masker knows where the last run ended
	r.masking.Lock()
	defer r.masking.Unlock()
	reach := int64(r.mask.Reach(secrets))
	from := max(0, parts[0]-reach)
	text := make([]byte, parts[1]+reach-from)
	size := 0
	for size < len(text) {
		n, err := r.read(from+int64(size), text[size:])
		if err != nil {
			return nil, false
		}
		if n == 0 {
			break
		}
		size += n
	}
	for i := 0; i < len(parts); i += 2 {
		part := ""
		if parts[i] >= 0 {
			part = r.mask.Part(text[:size], from, int(parts[i]-from), int(parts[i+1]-from), secrets)
		}
		texts = append(texts, part)
	}
	return texts, true
}

// save writes the log to the run's record, and its lines to the timeline.
func (r *recorder) save() {
	defer close(r.done)
	var line []byte
	var linePos int64
	var lineAt core.Time // when its first byte arrived
	var board string
	var run core.RunRef // the run that the line belongs to
	// emit puts the line on the timeline. A line that has not ended is kept back while it ends in the middle of a
	// secret, unless force is set. The line end is not shown, but it may belong to a secret.
	emit := func(ended, force bool) {
		if len(line) == 0 {
			return
		}
		n := len(line)
		if ended {
			n = len(bytes.TrimSuffix(line[:n-1], []byte("\r")))
		}
		secrets := run.Secrets()
		r.masking.Lock()
		if !ended && !force && r.mask.Inside(line, secrets) {
			r.masking.Unlock()
			return
		}
		shown := r.mask.Next(line, n, secrets)
		r.masking.Unlock()
		line = line[:0]
		if n == 0 {
			return
		}
		data := map[string]any{"board": board, "position": linePos, "received_at": lineAt}
		addText(data, shown)
		run.Event("serial", "line", data)
	}
	idle := time.NewTimer(lineIdle)
	defer idle.Stop()
	failed := false
	quit := r.quit
	for {
		var c chunk
		select {
		case c = <-r.queue:
		case <-quit: // record what is in the queue, then end
			quit = nil
			go func() { r.queue <- chunk{end: true} }()
			continue
		case <-idle.C:
			emit(false, true) // a prompt has no line end
			continue
		}
		if c.end {
			emit(false, true)
			return
		}
		if c.flush != nil {
			if !c.keep {
				emit(false, c.last)
			}
			close(c.flush)
			continue
		}
		file := "serial-" + c.board + ".log"
		id, offset, err := c.run.Record(file, c.data)
		if err != nil && !failed {
			c.run.Event("serial", "record_failed", map[string]any{"position": c.pos, "error": err.Error()})
		}
		failed = err != nil
		if id != "" && err == nil {
			r.addSegment(segment{run: id, file: file, pos: c.pos, start: offset, size: int64(len(c.data))})
		}
		if c.board != board || c.run != run { // a line belongs to one board and one run
			emit(false, true)
			if c.run != run {
				r.masking.Lock()
				r.mask.EndRun(run.Secrets())
				r.masking.Unlock()
			}
			board, run = c.board, c.run
		}
		for i, b := range c.data {
			if len(line) == 0 {
				linePos, lineAt = c.pos+int64(i), c.at
			}
			if line = append(line, b); b == '\n' {
				emit(true, true)
			} else if len(line) >= maxLine {
				emit(false, len(line) >= 2*maxLine)
			}
		}
		idle.Reset(lineIdle)
	}
}

func (r *recorder) addSegment(s segment) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := len(r.segments); n > 0 {
		last := &r.segments[n-1]
		if last.run != s.run {
			r.segments = nil // only the current run can be read back
		} else if last.file == s.file && last.pos+last.size == s.pos && last.start+last.size == s.start {
			last.size += s.size
			return
		}
	}
	r.segments = append(r.segments, s)
}

// flush waits until everything received so far is in the run's record. last says that the run ends here.
func (r *recorder) flush(ctx context.Context, last bool) error { return r.sync(ctx, chunk{last: last}) }

func (r *recorder) sync(ctx context.Context, c chunk) error {
	done := make(chan struct{})
	c.flush = done
	select {
	case r.queue <- c:
	case <-r.done:
		return errStopped
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-done:
		return nil
	case <-r.done:
		return errStopped
	case <-ctx.Done():
		return ctx.Err()
	}
}

var errStopped = errors.New("the serial log has stopped")

// close ends the recorder. What is added after it is dropped.
func (r *recorder) close() {
	close(r.quit)
	<-r.done
}

// addText adds bytes to a JSON object as text, and as base64 too when the text cannot hold them unchanged.
func addText(data map[string]any, b []byte) {
	data["text"] = string(b)
	if !utf8.Valid(b) {
		data["base64"] = base64.StdEncoding.EncodeToString(b)
	}
}

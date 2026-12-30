package core

import (
	"archive/tar"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// RunInfo describes a run. It is saved as run.json in the run's folder.
type RunInfo struct {
	ID        string   `json:"run"`
	Holder    string   `json:"holder"`
	Started   Time     `json:"started"`
	Ended     *Time    `json:"ended,omitempty"`
	EndReason string   `json:"end_reason,omitempty" jsonschema:"released, expired, client_gone (the client left while its run started), service_stopped or service_crashed"`
	Bundles   []string `json:"bundles" jsonschema:"IDs of the bundles uploaded or flashed"`
	Version   string   `json:"jig_version"`
}

// store keeps runs and bundles on disk, below one limit for both.
type store struct {
	dir   string
	limit int64
	open  func(name string, flag int, perm fs.FileMode) (*os.File, error)

	probing sync.Mutex // one health check at a time writes the probe file

	mu     sync.Mutex
	pinned map[string]int // folders that are in use and must stay
}

const timelineFile = "timeline.jsonl"

var runID = regexp.MustCompile(`^\d{8}T\d{6}-[0-9a-f]{8}$`)

// init needs the lock: it deletes what a last service left behind.
func (s *store) init() error {
	if err := os.RemoveAll(filepath.Join(s.dir, "tmp")); err != nil { // uploads that a crash cut off
		return err
	}
	for _, d := range []string{"runs", "bundles", "jobs", "tmp"} {
		if err := os.MkdirAll(filepath.Join(s.dir, d), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// health says whether the data folder can be written.
func (s *store) health() Health {
	var fsinfo syscall.Statfs_t
	if err := syscall.Statfs(s.dir, &fsinfo); err != nil {
		return Health{Reason: err.Error()}
	}
	free := int64(fsinfo.Bavail) * fsinfo.Bsize
	h := Health{Usable: true, Detail: map[string]any{"free_bytes": free, "limit_bytes": s.limit}}
	s.probing.Lock()
	defer s.probing.Unlock()
	probe := filepath.Join(s.dir, "probe")
	f, err := s.open(probe, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write([]byte("x"))
		err = errors.Join(err, f.Close(), os.Remove(probe))
	}
	if err != nil {
		h.Usable, h.Reason = false, err.Error()
	}
	return h
}

// lock keeps a second service away from the same folder.
func (s *store) lock() (*os.File, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("another jigd uses %s: %w", s.dir, err)
	}
	return f, nil
}

func newID(now time.Time) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return now.UTC().Format("20060102T150405") + "-" + hex.EncodeToString(b[:])
}

func (s *store) runDir(id string) string { return filepath.Join(s.dir, "runs", id) }

func (s *store) saveRun(info RunInfo) error {
	return s.writeJSON(filepath.Join(s.runDir(info.ID), "run.json"), info)
}

// writeJSON replaces a file in one step, so that a crash leaves the old or the new content.
func (s *store) writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".new"
	f, err := s.open(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func (s *store) loadRun(id string) (RunInfo, error) {
	var info RunInfo
	if !runID.MatchString(id) {
		return info, NotFound("unknown_run", "There is no run %q.", id)
	}
	b, err := os.ReadFile(filepath.Join(s.runDir(id), "run.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return info, NotFound("unknown_run", "There is no run %s. It may have been deleted to free disk space.", id)
	}
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(b, &info)
}

// runs lists the saved runs, oldest first.
func (s *store) runs() ([]RunInfo, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, "runs"))
	if err != nil {
		return nil, err
	}
	list := []RunInfo{}
	for _, e := range entries {
		if info, err := s.loadRun(e.Name()); err == nil {
			list = append(list, info)
		}
	}
	// The IDs start with the time, but only to the second.
	slices.SortStableFunc(list, func(a, b RunInfo) int { return a.Started.Compare(b.Started.Time) })
	return list, nil
}

// closeCrashed marks runs that a crash left open.
func (s *store) closeCrashed(now Time) error {
	list, err := s.runs()
	if err != nil {
		return err
	}
	for _, info := range list {
		if info.Ended == nil {
			info.Ended, info.EndReason = &now, "service_crashed"
			if err := s.saveRun(info); err != nil {
				return err
			}
		}
	}
	return nil
}

// pin keeps a folder from being deleted until release is called.
func (s *store) pin(dir string) (release func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pinned == nil {
		s.pinned = map[string]int{}
	}
	s.pinned[dir]++
	return sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.pinned[dir]--; s.pinned[dir] == 0 {
			delete(s.pinned, dir)
		}
	})
}

// collect deletes the oldest runs and bundles until the rest fits in the limit. What is in use stays.
func (s *store) collect() (deleted []string, err error) {
	type item struct {
		dir  string
		size int64
		used time.Time
	}
	var items []item
	var total int64
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, kind := range []string{"runs", "bundles"} {
		entries, err := os.ReadDir(filepath.Join(s.dir, kind))
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			it := item{dir: filepath.Join(s.dir, kind, e.Name())}
			err := filepath.WalkDir(it.dir, func(_ string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				info, err := d.Info()
				if err != nil {
					return err
				}
				if !d.IsDir() {
					it.size += info.Size()
					if info.ModTime().After(it.used) {
						it.used = info.ModTime()
					}
				}
				return nil
			})
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			items = append(items, it)
			total += it.size
		}
	}
	slices.SortFunc(items, func(a, b item) int { return a.used.Compare(b.used) })
	for _, it := range items {
		if total <= s.limit {
			break
		}
		if s.pinned[it.dir] > 0 {
			continue
		}
		if err := os.RemoveAll(it.dir); err != nil {
			return deleted, err
		}
		total -= it.size
		deleted = append(deleted, strings.TrimPrefix(it.dir, s.dir+"/"))
	}
	return deleted, nil
}

// writeRecord sends a run's folder as a compressed tar.
func (s *store) writeRecord(id string, w io.Writer) error {
	dir := s.runDir(id)
	zw := gzip.NewWriter(w)
	tw := tar.NewWriter(zw)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		head := &tar.Header{Name: id + "/" + rel, Mode: 0o644, Size: info.Size(), ModTime: info.ModTime()}
		if err := tw.WriteHeader(head); err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.CopyN(tw, f, info.Size())
		return err
	})
	return errors.Join(err, tw.Close(), zw.Close())
}

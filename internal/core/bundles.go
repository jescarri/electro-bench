package core

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/jescarri/electro-bench/internal/bundle"
)

// BundleInfo describes a stored bundle.
type BundleInfo struct {
	Bundle string         `json:"bundle" jsonschema:"ID derived from the content"`
	Chip   string         `json:"chip"`
	Bytes  int64          `json:"bytes"`
	Flash  bundle.Flash   `json:"flash"`
	Images []bundle.Image `json:"images"`
	Used   Time           `json:"last_used"`
}

type uploadOut struct {
	BundleInfo
	New bool `json:"new" jsonschema:"false when the same build was uploaded before"`
}

func (s *store) bundleDir(id string) string { return filepath.Join(s.dir, "bundles", id) }

func describeBundle(m bundle.Manifest, used time.Time) BundleInfo {
	return BundleInfo{Bundle: m.ID(), Chip: m.Chip, Bytes: m.Size(), Flash: m.Flash, Images: m.Images, Used: Time{used}}
}

var uploadOperation = &Operation{Name: "bundle.upload", NeedsHold: true}

// UploadLimit is the largest bundle archive the jig takes.
func (c *Core) UploadLimit() int64 { return c.opts.UploadLimit }

// Upload stores a bundle that arrives as a tar archive. It is not in the operation list, because its input
// is no JSON; it follows the same rules otherwise. open is called once the client may upload.
func (c *Core) Upload(ctx context.Context, client, runID string, open func() io.Reader) Result {
	return c.perform(ctx, uploadOperation, Request{Client: client, RunID: runID}, map[string]any{}, nil,
		func(_ context.Context, run string) (any, error) {
			tmp, err := os.MkdirTemp(filepath.Join(c.store.dir, "tmp"), "upload-")
			if err != nil {
				return nil, err
			}
			defer func() { _ = os.RemoveAll(tmp) }()
			m, err := bundle.Unpack(open(), tmp, c.store.open)
			if err != nil {
				return nil, uploadError(err, c.opts.UploadLimit)
			}
			id := m.ID()
			dir := c.store.bundleDir(id)
			c.useBundle(run, id) // before it is there, so that it is never deleted in between
			out := uploadOut{BundleInfo: describeBundle(m, c.clock.Now())}
			err = os.Rename(tmp, dir)
			switch {
			case err == nil:
				out.New = true
			case errors.Is(err, fs.ErrExist):
				now := time.Now()
				err = os.Chtimes(filepath.Join(dir, bundle.ManifestFile), now, now)
			}
			if err != nil {
				return nil, err
			}
			c.collect()
			return out, nil
		})
}

func uploadError(err error, limit int64) error {
	var bad *bundle.Invalid
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return TooLarge(limit)
	case errors.As(err, &bad):
		return &Error{Code: "invalid_bundle", Reason: bad.Error(), Class: ClassInput}
	}
	return err
}

// TooLarge refuses a request body above a limit.
func TooLarge(limit int64) *Error {
	return &Error{Code: "too_large", Reason: "The request body is over the limit.", Class: ClassTooLarge,
		Details: map[string]any{"limit_bytes": limit}}
}

// useBundle notes a bundle in the run's record and keeps it until the run has ended.
func (c *Core) useBundle(runID, id string) {
	unpin := c.store.pin(c.store.bundleDir(id))
	c.mu.Lock()
	r := c.run
	if r == nil || r.info.ID != runID {
		c.mu.Unlock()
		unpin()
		return
	}
	r.unpin = append(r.unpin, unpin)
	if !slices.Contains(r.info.Bundles, id) {
		r.info.Bundles = append(r.info.Bundles, id)
	}
	info := r.info
	info.Bundles = slices.Clone(info.Bundles)
	c.mu.Unlock()
	if err := c.store.saveRun(info); err != nil {
		c.log.Error("the run's record does not name a bundle", "run", runID, "bundle", id, "error", err)
	}
}

var bundleID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Bundle returns a stored bundle and its folder, and keeps it until the run has ended.
func (c *Core) Bundle(runID, id string) (bundle.Manifest, string, error) {
	missing := NotFound("unknown_bundle", "There is no bundle %q. Upload it first; old bundles are deleted when the disk limit is reached.", id)
	if !bundleID.MatchString(id) {
		return bundle.Manifest{}, "", missing
	}
	dir := c.store.bundleDir(id)
	defer c.store.pin(dir)()
	m, err := bundle.Load(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return m, "", missing
	}
	if err == nil {
		now := time.Now()
		err = os.Chtimes(filepath.Join(dir, bundle.ManifestFile), now, now)
		c.useBundle(runID, id)
	}
	return m, dir, err
}

type bundleList struct {
	Bundles []BundleInfo `json:"bundles"`
}

func (c *Core) listBundles(context.Context, *Call, noInput) (bundleList, error) {
	out := bundleList{Bundles: []BundleInfo{}}
	entries, err := os.ReadDir(filepath.Join(c.store.dir, "bundles"))
	if err != nil {
		return out, err
	}
	for _, e := range entries {
		dir := c.store.bundleDir(e.Name())
		m, err := bundle.Load(dir)
		if err != nil {
			continue // deleted just now
		}
		info, err := os.Stat(filepath.Join(dir, bundle.ManifestFile))
		if err != nil {
			continue
		}
		out.Bundles = append(out.Bundles, describeBundle(m, info.ModTime()))
	}
	slices.SortFunc(out.Bundles, func(a, b BundleInfo) int { return cmp.Or(a.Used.Compare(b.Used.Time), cmp.Compare(a.Bundle, b.Bundle)) })
	return out, nil
}

package httpapi_test

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/jigtest"
)

type file struct {
	name, content string
	kind          byte
	link          string
}

func archive(t *testing.T, files ...file) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, f := range files {
		h := &tar.Header{Name: f.name, Typeflag: f.kind, Linkname: f.link, Mode: 0o644}
		if f.kind == 0 {
			h.Size = int64(len(f.content))
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if f.kind == 0 {
			if _, err := w.Write([]byte(f.content)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// manifest describes one image at 0x1000.
func manifest(content string) file {
	return file{name: "manifest.json", content: fmt.Sprintf(
		`{"format":1,"chip":"esp32","flash":{"mode":"dio","freq":"40m","size":"4MB"},"images":[{"offset":4096,"length":%d,"sha256":"%x"}]}`,
		len(content), sha256.Sum256([]byte(content)))}
}

func good(t *testing.T, content string) []byte {
	return archive(t, manifest(content), file{name: "0x1000.bin", content: content})
}

func TestAnArchiveThatIsNoCorrectBundleIsRefusedAndWritesNothing(t *testing.T) {
	const image = "firmware"
	m := manifest(image)
	im := file{name: "0x1000.bin", content: image}
	edit := func(from, to string) file {
		if !strings.Contains(m.content, from) {
			t.Fatalf("no %s in the manifest", from)
		}
		return file{name: m.name, content: strings.Replace(m.content, from, to, 1)}
	}
	whole := archive(t, m, im)
	for name, body := range map[string][]byte{
		"no archive":         []byte("hello"),
		"empty":              nil,
		"cut off":            whole[:1200],
		"no manifest":        archive(t, im),
		"manifest not first": archive(t, im, m),
		"image missing":      archive(t, m),
		"absolute path":      archive(t, m, file{name: "/tmp/evil", content: image}),
		"parent path":        archive(t, m, file{name: "../../evil", content: image}),
		"parent in name":     archive(t, m, file{name: "x/../0x1000.bin", content: image}),
		"symlink":            archive(t, m, file{name: "0x1000.bin", kind: tar.TypeSymlink, link: "/etc/passwd"}),
		"hard link":          archive(t, m, file{name: "0x1000.bin", kind: tar.TypeLink, link: "manifest.json"}),
		"folder":             archive(t, m, file{name: "0x1000.bin", kind: tar.TypeDir}),
		"device":             archive(t, m, file{name: "0x1000.bin", kind: tar.TypeChar}),
		"extra file":         archive(t, m, im, file{name: "evil", content: "x"}),
		"extra link":         archive(t, m, im, file{name: "evil", kind: tar.TypeSymlink, link: "/"}),
		"image twice":        archive(t, m, im, im),
		"wrong content":      archive(t, m, file{name: im.name, content: "firmwarf"}),
		"wrong length":       archive(t, m, file{name: im.name, content: "firmware+"}),
		"unknown field":      archive(t, edit(`"format"`, `"extra":1,"format"`), im),
		"other format":       archive(t, edit(`"format":1`, `"format":2`), im),
		"option as chip":     archive(t, edit(`"esp32"`, `"--port"`), im),
		"option as mode":     archive(t, edit(`"dio"`, `"--erase-all"`), im),
		"negative offset":    archive(t, edit(`"offset":4096`, `"offset":-4096`), im),
		"huge length":        archive(t, edit(`"length":8`, `"length":9223372036854775807`), im),
		"no images":          archive(t, file{name: m.name, content: `{"format":1,"chip":"esp32","flash":{"mode":"dio","freq":"40m","size":"4MB"},"images":[]}`}),
	} {
		t.Run(name, func(t *testing.T) {
			outer := t.TempDir()
			dir := filepath.Join(outer, "a", "b", "data")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			holder := jigtest.Start(t, core.Options{DataDir: dir}).Take()
			r := holder.Do(http.MethodPut, "/v1/bundles", bytes.NewReader(body))
			if r.Status != http.StatusBadRequest || r.Error.Code != "invalid_bundle" {
				t.Fatalf("%d %s", r.Status, r.Body)
			}
			_ = filepath.WalkDir(outer, func(p string, d fs.DirEntry, _ error) error {
				if strings.HasSuffix(p, ".bin") || strings.Contains(p, "evil") || strings.Contains(p, "upload-") || d.Type()&fs.ModeSymlink != 0 {
					t.Errorf("left behind: %s", p)
				}
				return nil
			})
			if _, err := os.Stat("/tmp/evil"); err == nil {
				t.Error("/tmp/evil exists")
			}
		})
	}
}

// endless is an upload that says nothing about its length and counts what is taken from it.
type endless struct {
	head  io.Reader
	taken atomic.Int64
}

func (e *endless) Read(p []byte) (int, error) {
	if n, _ := e.head.Read(p); n > 0 {
		return n, nil
	}
	time.Sleep(time.Millisecond)
	e.taken.Add(int64(len(p)))
	return len(p), nil
}

func TestAnUploadAboveTheLimitIsRefusedWhileReading(t *testing.T) {
	holder := jigtest.Start(t, core.Options{UploadLimit: 1 << 20}).Take()
	if r := holder.Do(http.MethodPut, "/v1/bundles", bytes.NewReader(good(t, "small"))); !r.OK {
		t.Fatal(r.Body)
	}
	if r := holder.Do(http.MethodPut, "/v1/bundles", bytes.NewReader(make([]byte, 2<<20))); r.Status != 413 || r.Error.Code != "too_large" {
		t.Fatalf("with its length known: %d %s", r.Status, r.Body)
	}

	head := archive(t, file{name: "manifest.json", content: fmt.Sprintf(
		`{"format":1,"chip":"esp32","flash":{"mode":"dio","freq":"40m","size":"4MB"},"images":[{"offset":0,"length":%d,"sha256":"%064d"}]}`, 1<<30, 0)})
	head = head[:len(head)-1024] // without the end of the archive
	var h bytes.Buffer
	_ = tar.NewWriter(&h).WriteHeader(&tar.Header{Name: "0x0.bin", Size: 1 << 30, Mode: 0o644})
	body := &endless{head: io.MultiReader(bytes.NewReader(head), &h)}
	req, _ := http.NewRequest(http.MethodPut, holder.URL+"/v1/bundles", body)
	req.Header.Set("Authorization", "Bearer "+holder.Token)
	req.Header.Set("Jig-Run", holder.Run)
	resp, err := http.DefaultClient.Do(req)
	if err == nil { // the connection may also just break: the jig stops listening
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("%d %s", resp.StatusCode, b)
		}
	}
	if n := body.taken.Load(); n > 20<<20 {
		t.Fatalf("the jig took %d bytes of an endless upload", n)
	}
	if left, _ := filepath.Glob(filepath.Join(holder.DataDir, "tmp", "*")); len(left) > 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestOldBundlesAreDeletedButNeverOneInUseNorTheCurrentRun(t *testing.T) {
	jig := jigtest.Start(t, core.Options{DiskLimit: 28_000})
	put := func(j *jigtest.Jig, fill string) string {
		t.Helper()
		r := j.Do(http.MethodPut, "/v1/bundles", bytes.NewReader(good(t, strings.Repeat(fill, 10_000))))
		if !r.OK {
			t.Fatal(r.Body)
		}
		time.Sleep(10 * time.Millisecond) // so that the files differ in age
		return strings.Split(strings.Split(r.Body, `"bundle":"`)[1], `"`)[0]
	}
	stored := func() string { return jig.Op("bundle.list", "").Body }

	first := jig.Take()
	a, b, c := put(first, "a"), put(first, "b"), put(first, "c") // 30 KB, but all in use
	for _, id := range []string{a, b, c} {
		if !strings.Contains(stored(), id) {
			t.Fatalf("a bundle of the current run was deleted: %s", stored())
		}
	}
	if r := first.Op("run.timeline", ""); !r.OK {
		t.Fatalf("the current run was deleted: %s", r.Body)
	}
	first.Observe("hold.release", "", nil)
	if s := stored(); strings.Contains(s, a) || !strings.Contains(s, b) || !strings.Contains(s, c) {
		t.Fatalf("after the run, want only the oldest gone: %s", s)
	}

	second := jig.Take()
	put(second, "b") // used again, so c is the oldest now
	second.Observe("hold.release", "", nil)
	d := put(jig.Take(), "d")
	if s := stored(); strings.Contains(s, c) || !strings.Contains(s, b) || !strings.Contains(s, d) {
		t.Fatalf("want c gone: %s", s)
	}
	if r := jig.Op("run.list", ""); !strings.Contains(r.Body, b) {
		t.Fatalf("the run does not name its bundles: %s", r.Body)
	}
}

func TestAFullDiskDuringAnUploadIsAJigError(t *testing.T) {
	jig := jigtest.Start(t, core.Options{OpenFile: func(name string, flag int, perm fs.FileMode) (*os.File, error) {
		if strings.HasSuffix(name, "0x1000.bin") {
			return os.OpenFile("/dev/full", os.O_WRONLY, 0)
		}
		return os.OpenFile(name, flag, perm)
	}})
	r := jig.Take().Do(http.MethodPut, "/v1/bundles", bytes.NewReader(good(t, "x")))
	if r.Status != 503 || r.Error.Code != "disk_full" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
}

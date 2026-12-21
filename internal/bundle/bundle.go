// Package bundle defines the one firmware format the jig accepts: a tar with manifest.json first, then the
// images, each named after its flash offset.
package bundle

import (
	"archive/tar"
	"bytes"
	"cmp"
	"crypto/sha256"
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
)

// Format is the version of the bundle format.
const Format = 1

// ManifestFile is the name of the manifest, in the archive and in the store.
const ManifestFile = "manifest.json"

const (
	maxManifest = 64 << 10
	maxImages   = 32
	sectorSize  = 4096 // the smallest piece of flash that can be erased
)

// Manifest describes a firmware build.
type Manifest struct {
	Format int     `json:"format"`
	Chip   string  `json:"chip"`
	Flash  Flash   `json:"flash"`
	Images []Image `json:"images"` // by offset
}

// Flash is how the build tool wants the flash chip to be used. "keep" stands for what is in the image.
type Flash struct {
	Mode string `json:"mode"`
	Freq string `json:"freq"`
	Size string `json:"size"`
}

// Image is a file written to one place in the flash.
type Image struct {
	Offset int64  `json:"offset"`
	Length int64  `json:"length"`
	SHA256 string `json:"sha256"`
}

// File is the image's name in the archive and in the store.
func (i Image) File() string { return fmt.Sprintf("%#x.bin", i.Offset) }

// ID identifies the content: the SHA-256 of the manifest in a fixed form.
func (m Manifest) ID() string {
	b, _ := json.Marshal(m) // fixed field order, no spaces; cannot fail for these types
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Size is the length of all images together.
func (m Manifest) Size() (n int64) {
	for _, i := range m.Images {
		n += i.Length
	}
	return n
}

// End is the first flash address after the last image.
func (m Manifest) End() (end int64) {
	for _, i := range m.Images {
		end = max(end, i.Offset+i.Length)
	}
	return end
}

// Overlap returns two images that would overwrite each other, if there are any. Flash is erased in sectors
// of 4 KB, so two images in one sector do that too.
func (m Manifest) Overlap() (a, b Image, found bool) {
	for i := 1; i < len(m.Images); i++ {
		a, b = m.Images[i-1], m.Images[i]
		if (a.Offset+a.Length+sectorSize-1)/sectorSize > b.Offset/sectorSize {
			return a, b, true
		}
	}
	return Image{}, Image{}, false
}

var (
	chipName  = regexp.MustCompile(`^esp[0-9a-z]{2,10}$`)
	flashMode = regexp.MustCompile(`^(keep|qio|qout|dio|dout)$`)
	flashFreq = regexp.MustCompile(`^(keep|[0-9]{1,3}m)$`)
	flashSize = regexp.MustCompile(`^(keep|detect|[0-9]{1,3}[KM]B(-c1)?)$`)
	sha       = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Check says what is wrong with a manifest.
func (m Manifest) Check() error {
	switch {
	case m.Format != Format:
		return fmt.Errorf("format %d is not supported, only %d", m.Format, Format)
	case !chipName.MatchString(m.Chip):
		return fmt.Errorf("chip %q is not a chip name such as esp32", m.Chip)
	case !flashMode.MatchString(m.Flash.Mode), !flashFreq.MatchString(m.Flash.Freq), !flashSize.MatchString(m.Flash.Size):
		return fmt.Errorf("flash settings %+v are not valid", m.Flash)
	case len(m.Images) == 0 || len(m.Images) > maxImages:
		return fmt.Errorf("it has %d images; 1 to %d are possible", len(m.Images), maxImages)
	}
	for i, im := range m.Images {
		switch {
		case im.Offset < 0 || im.Offset > 1<<32 || im.Length <= 0 || im.Length > 1<<32 || im.Offset+im.Length > 1<<32:
			return fmt.Errorf("image %d has offset %d and length %d", i+1, im.Offset, im.Length)
		case !sha.MatchString(im.SHA256):
			return fmt.Errorf("image %d has no valid sha256", i+1)
		case i > 0 && im.Offset <= m.Images[i-1].Offset:
			return errors.New("the images are not in the order of their offsets")
		}
	}
	return nil
}

// Source is an image that a build tool made.
type Source struct {
	Offset int64
	Data   []byte
}

// Pack makes a bundle and returns its manifest and archive.
func Pack(chip string, flash Flash, images []Source) (Manifest, []byte, error) {
	images = slices.Clone(images)
	slices.SortFunc(images, func(a, b Source) int { return cmp.Compare(a.Offset, b.Offset) })
	m := Manifest{Format: Format, Chip: chip, Flash: flash}
	for _, s := range images {
		sum := sha256.Sum256(s.Data)
		m.Images = append(m.Images, Image{Offset: s.Offset, Length: int64(len(s.Data)), SHA256: hex.EncodeToString(sum[:])})
	}
	if err := m.Check(); err != nil {
		return m, nil, err
	}
	head, err := json.Marshal(m)
	if err != nil {
		return m, nil, err
	}
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	add := func(name string, b []byte) {
		err = errors.Join(err, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b))}))
		_, e := tw.Write(b)
		err = errors.Join(err, e)
	}
	add(ManifestFile, head)
	for i, s := range images {
		add(m.Images[i].File(), s.Data)
	}
	err = errors.Join(err, tw.Close()) // before out.Bytes(): it writes the end of the archive
	return m, out.Bytes(), err
}

// Invalid is an archive that is not a correct bundle.
type Invalid struct{ Reason string }

func (e *Invalid) Error() string { return "the bundle is not valid: " + e.Reason }

func invalid(format string, args ...any) error { return &Invalid{fmt.Sprintf(format, args...)} }

// Unpack reads an archive from the network into an empty folder and checks every length and SHA-256. File
// names in the archive are only compared, never used, so nothing can be written outside the folder.
func Unpack(r io.Reader, dir string, open func(string, int, fs.FileMode) (*os.File, error)) (Manifest, error) {
	var m Manifest
	tr := tar.NewReader(r)
	h, err := next(tr)
	if err != nil {
		return m, err
	}
	if h == nil || h.Name != ManifestFile || h.Size > maxManifest {
		return m, invalid("the first file is not a %s of at most %d bytes", ManifestFile, maxManifest)
	}
	b, err := io.ReadAll(tr)
	if err != nil {
		return m, broken(err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, invalid("%s: %v", ManifestFile, err)
	}
	if err := m.Check(); err != nil {
		return m, invalid("%s: %v", ManifestFile, err)
	}
	fixed, err := json.Marshal(m)
	if err != nil {
		return m, err
	}
	if err := save(open, filepath.Join(dir, ManifestFile), bytes.NewReader(fixed), nil); err != nil {
		return m, err
	}
	for _, im := range m.Images {
		h, err := next(tr)
		if err != nil {
			return m, err
		}
		if h == nil {
			return m, invalid("%s is missing", im.File())
		}
		if h.Name != im.File() {
			return m, invalid("it has the file %q where %s should be", h.Name, im.File())
		}
		if h.Size != im.Length {
			return m, invalid("%s has %d bytes, not the %d in the manifest", im.File(), h.Size, im.Length)
		}
		sum := sha256.New()
		if err := save(open, filepath.Join(dir, im.File()), tr, sum); err != nil {
			return m, err
		}
		if hex.EncodeToString(sum.Sum(nil)) != im.SHA256 {
			return m, invalid("%s does not have the SHA-256 in the manifest", im.File())
		}
	}
	if h, err := next(tr); err != nil {
		return m, err
	} else if h != nil {
		return m, invalid("it has the extra file %q", h.Name)
	}
	return m, nil
}

// next returns the next file, or nil at the end. Only plain files are allowed.
func next(tr *tar.Reader) (*tar.Header, error) {
	h, err := tr.Next()
	if errors.Is(err, io.EOF) {
		return nil, nil
	}
	if err != nil {
		return nil, broken(err)
	}
	if h.Typeflag != tar.TypeReg {
		return nil, invalid("%q is not a plain file", h.Name)
	}
	for k := range h.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") { // a few bytes would become a file of any size
			return nil, invalid("%q is a sparse file", h.Name)
		}
	}
	return h, nil
}

// broken tells a malformed archive from a failure to read it, such as a lost connection.
func broken(err error) error {
	if errors.Is(err, tar.ErrHeader) || errors.Is(err, io.ErrUnexpectedEOF) || strings.HasPrefix(err.Error(), "archive/tar:") {
		return invalid("it is not a complete tar archive: %v", err)
	}
	return err
}

func save(open func(string, int, fs.FileMode) (*os.File, error), path string, r io.Reader, sum io.Writer) error {
	f, err := open(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := io.Writer(f)
	if sum != nil {
		w = io.MultiWriter(f, sum)
	}
	if _, err := io.Copy(w, r); err != nil {
		_ = f.Close()
		return broken(err)
	}
	return errors.Join(f.Sync(), f.Close())
}

// Load reads a manifest from the store.
func Load(dir string) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

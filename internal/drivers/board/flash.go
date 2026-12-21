package board

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/bundle"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/proc"
)

type flashIn struct {
	Board  string `json:"board,omitempty" jsonschema:"board ID; default the connected board"`
	Bundle string `json:"bundle" jsonschema:"bundle ID that the upload returned"`
	Erase  bool   `json:"erase,omitempty" jsonschema:"erase the whole flash first"`
}

type flashOut struct {
	Board     string  `json:"board"`
	Bundle    string  `json:"bundle"`
	Chip      string  `json:"chip" jsonschema:"the connected chip"`
	FlashSize string  `json:"flash_size" jsonschema:"size of the board's flash"`
	Erased    bool    `json:"erased" jsonschema:"whether the whole flash was erased first"`
	Bytes     int64   `json:"bytes"`
	Seconds   float64 `json:"seconds"`
	Position  int64   `json:"position" jsonschema:"where the log of the boot after the flash starts: read or wait from here"`
}

func (d *Driver) haveEsptool() *core.Error {
	if info, err := os.Stat(d.opts.Esptool); err != nil {
		return core.Broken("esptool_missing", "The jig cannot flash, because esptool is not installed: %v", err)
	} else if info.IsDir() || info.Mode()&0o111 == 0 {
		return core.Broken("esptool_missing", "The jig cannot flash, because %s is not a program.", d.opts.Esptool)
	}
	return nil
}

func (d *Driver) flash(_ context.Context, call *core.Call, in flashIn) (func(context.Context, *core.Job) (flashOut, error), error) {
	m, dir, err := d.core.Bundle(call.RunID, in.Bundle)
	if err != nil {
		return nil, err
	}
	if err := d.haveEsptool(); err != nil {
		return nil, err
	}
	b, why := d.conn.state(in.Board)
	if why != nil {
		return nil, why
	}
	if m.Chip != b.Chip {
		return nil, chipMismatch(m.Chip, b.Chip)
	}
	if one, two, found := m.Overlap(); found {
		return nil, core.Refuse("images_overlap", false, "The images at %#x (%d bytes) and %#x overlap, or share a flash sector of 4096 bytes.",
			one.Offset, one.Length, two.Offset)
	}
	return func(ctx context.Context, job *core.Job) (flashOut, error) { return d.runFlash(ctx, job, in, m, dir) }, nil
}

func chipMismatch(bundle, connected string) error {
	return core.Refuse("chip_mismatch", false, "The bundle is for %s, but the board has an %s.", bundle, connected)
}

// flashJob is one use of esptool on a board.
type flashJob struct {
	esptool string
	dev     string
	board   *benchconfig.Board
	job     *core.Job
	tmp     string // where esptool unpacks itself
}

func (d *Driver) runFlash(ctx context.Context, job *core.Job, in flashIn, m bundle.Manifest, dir string) (flashOut, error) {
	began := time.Now()
	out := flashOut{Bundle: in.Bundle, Erased: in.Erase, Bytes: m.Size()}
	b, dev, giveBack, err := d.conn.lend(in.Board, "A flash job")
	if err != nil {
		return out, err
	}
	out.Board = b.ID
	f := &flashJob{esptool: d.opts.Esptool, dev: dev, board: b, job: job}
	// esptool is one file that unpacks itself, and leaves 24 MB behind when it is killed.
	tmp, flashErr := os.MkdirTemp("", "jig-esptool-")
	if flashErr == nil {
		f.tmp = tmp
		flashErr = f.run(ctx, &out, in.Erase, m, dir)
		_ = os.RemoveAll(tmp)
	}
	job.Progress("reset", 0)
	// The recorder gets the port back whatever happened. If it cannot, that is the better explanation for a
	// failed flash too: the board was unplugged.
	if err := giveBack(); err != nil {
		return out, err
	}
	if flashErr != nil && ctx.Err() != nil {
		return out, flashErr
	}
	// esptool leaves the board in its bootloader, also when nothing was written.
	reset, err := d.resetTo(in.Board, "firmware")
	if flashErr != nil {
		return out, flashErr
	}
	out.Position = reset.Position
	out.Seconds = float64(time.Since(began).Milliseconds()) / 1000
	return out, err
}

var (
	chipLine    = regexp.MustCompile(`^Detecting chip type\.* *(ESP[0-9A-Za-z-]+)`)
	sizeLine    = regexp.MustCompile(`^Detected flash size: ([0-9]+)([KM])B`)
	percentLine = regexp.MustCompile(`^Writing at 0x[0-9a-f]+ .*?([0-9]+(?:\.[0-9]+)?)%`)
)

func (f *flashJob) run(ctx context.Context, out *flashOut, erase bool, m bundle.Manifest, dir string) error {
	f.job.Progress("check", 0)
	var size int64
	err := f.call(ctx, 60*time.Second, []string{"flash-id"}, func(line string) {
		if g := chipLine.FindStringSubmatch(line); g != nil {
			out.Chip = strings.ReplaceAll(strings.ToLower(g[1]), "-", "")
		}
		if g := sizeLine.FindStringSubmatch(line); g != nil {
			size, _ = strconv.ParseInt(g[1], 10, 64)
			size *= map[string]int64{"K": 1 << 10, "M": 1 << 20}[g[2]]
			out.FlashSize = g[1] + g[2] + "B"
		}
	})
	switch {
	case err != nil:
		return err
	case out.Chip == "" || size == 0:
		return core.Fail("flash_failed", "esptool did not say which chip and flash size the board has.")
	case out.Chip != m.Chip:
		return chipMismatch(m.Chip, out.Chip)
	case m.End() > size:
		return core.Refuse("image_too_big", false, "The bundle reaches up to %#x, but the board's flash ends at %#x.", m.End(), size)
	}
	if erase {
		f.job.Progress("erase", 0)
		if err := f.call(ctx, 5*time.Minute, []string{"erase-flash"}, nil); err != nil {
			return err
		}
	}

	f.job.Progress("write", 0)
	args := []string{"write-flash", "--flash-mode", m.Flash.Mode, "--flash-freq", m.Flash.Freq, "--flash-size", m.Flash.Size}
	for _, im := range m.Images {
		args = append(args, fmt.Sprintf("%#x", im.Offset), filepath.Join(dir, im.File()))
	}
	var done int64 // bytes of the images that are finished
	verified := 0
	limit := 2*time.Minute + 4*time.Duration(m.Size()*10/int64(f.board.FlashBaud))*time.Second
	err = f.call(ctx, limit, args, func(line string) {
		if strings.HasPrefix(line, "Hash of data verified") && verified < len(m.Images) {
			done += m.Images[verified].Length
			verified++
		}
		if g := percentLine.FindStringSubmatch(line); g != nil && verified < len(m.Images) {
			part, _ := strconv.ParseFloat(g[1], 64)
			total := (100*float64(done) + part*float64(m.Images[verified].Length)) / float64(m.Size())
			f.job.Progress("write", math.Round(total*10)/10)
		}
	})
	if err == nil && verified != len(m.Images) {
		return core.Fail("flash_failed", "esptool verified %d of %d images.", verified, len(m.Images))
	}
	return err
}

// call runs esptool. The board stays in the bootloader afterwards, so that no boot output is lost while
// nobody listens.
func (f *flashJob) call(ctx context.Context, limit time.Duration, args []string, line func(string)) error {
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	all := append([]string{"--chip", "auto", "--port", f.dev, "--baud", strconv.Itoa(f.board.FlashBaud),
		"--before", "default-reset", "--after", "no-reset"}, args...)
	err := proc.Run(limited, f.esptool, all, line, "TMPDIR="+f.tmp)
	var failed *proc.Failed
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case limited.Err() != nil:
		return core.Fail("flash_failed", "esptool %s did not finish within %s.", args[0], limit)
	case errors.As(err, &failed):
		return core.Fail("flash_failed", "esptool %s failed (%v): %s", args[0], failed.Err, failed.Tail)
	}
	return core.Fail("flash_failed", "esptool %s failed: %v", args[0], err)
}

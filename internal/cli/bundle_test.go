package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// project copies saved build output to where the build tool would have left it.
func project(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), filepath.Base(name))
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("../bundle/testdata", name))); err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(name, "platformio") {
		if err := os.MkdirAll(filepath.Join(dir, ".pio"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(dir, "pio-build"), filepath.Join(dir, ".pio/build")); err != nil {
			t.Fatal(err)
		}
		found, _ := filepath.Glob(filepath.Join(dir, ".pio/build/*/idedata.json"))
		for _, f := range found {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(strings.ReplaceAll(string(b), "@ROOT@", dir)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

type uploaded struct {
	OK       bool
	Observed struct {
		Bundle, Chip string
		New          bool
		Flash        struct{ Mode, Freq, Size string }
		Images       []struct{ Offset, Length int64 }
	}
}

func (b *bench) upload(args ...string) uploaded {
	b.t.Helper()
	exit, out := b.jig("", append([]string{"bundle", "upload"}, args...)...)
	var u uploaded
	if err := json.Unmarshal([]byte(out), &u); err != nil || exit != 0 {
		b.t.Fatalf("upload %v: exit %d, %s", args, exit, out)
	}
	return u
}

func TestTheOutputOfEachBuildToolBecomesABundle(t *testing.T) {
	for _, c := range []struct{ project, chip, flash, offsets string }{
		// The offsets are the ones in idedata.json, flasher_args.json and flash_args.
		{"platformio-esp32", "esp32", "{keep keep keep}", "0x1000 0x8000 0xe000 0x10000"},
		{"platformio-esp8266", "esp8266", "{keep keep keep}", "0x0"},
		{"esp-idf", "esp32", "{dio 40m 2MB}", "0x1000 0x8000 0x10000"},
		{"arduino/sketch", "esp32", "{dio 80m 4MB}", "0x1000 0x8000 0xe000 0x10000"},
	} {
		t.Run(c.project, func(t *testing.T) {
			b := start(t).take()
			dir := project(t, c.project)
			first := b.upload(dir)
			var offsets []string
			for _, im := range first.Observed.Images {
				offsets = append(offsets, fmt.Sprintf("%#x", im.Offset))
			}
			got := first.Observed
			if got.Chip != c.chip || fmt.Sprint(got.Flash) != c.flash || strings.Join(offsets, " ") != c.offsets || !got.New {
				t.Fatalf("%+v", first)
			}
			// Built again without a change: the same bundle.
			later := time.Now().Add(time.Hour)
			_ = filepath.Walk(dir, func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, later, later) })
			again := b.upload(dir)
			if again.Observed.Bundle != got.Bundle || again.Observed.New {
				t.Fatalf("uploaded again: %+v", again)
			}
			if _, out := b.jig("", "bundle", "list"); strings.Count(out, got.Bundle) != 1 {
				t.Fatalf("not stored once: %s", out)
			}
		})
	}
}

func TestMissingOrUnclearBuildOutputIsAUsageErrorThatNamesTheFile(t *testing.T) {
	remove := func(files ...string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			for _, f := range files {
				if err := os.RemoveAll(filepath.Join(dir, f)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	replace := func(file, from, to string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			p := filepath.Join(dir, file)
			b, err := os.ReadFile(p)
			if err != nil || !strings.Contains(string(b), from) {
				t.Fatalf("%v: no %q in %s", err, from, p)
			}
			if err := os.WriteFile(p, []byte(strings.Replace(string(b), from, to, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	touch := func(file string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(filepath.Join(dir, file), later, later); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name, project string
		change        func(*testing.T, string)
		args          []string
		want          string
	}{
		{"PlatformIO, not built", "platformio-esp32", remove(".pio"), nil, ".pio/build/*/firmware.bin"},
		{"PlatformIO, no idedata", "platformio-esp32", remove(".pio/build/d1_mini32/idedata.json"), nil, "d1_mini32/idedata.json; run pio run -t idedata"},
		{"PlatformIO, idedata too old", "platformio-esp32", func(t *testing.T, dir string) {
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(filepath.Join(dir, "platformio.ini"), later, later); err != nil {
				t.Fatal(err)
			}
		}, nil, "older than platformio.ini"},
		{"PlatformIO, partitions newer", "platformio-esp32", touch(".pio/build/d1_mini32/partitions.bin"), nil, "older than"},
		{"PlatformIO, partition table newer", "platformio-esp32", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "partitions.csv"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			touch("partitions.csv")(t, dir)
		}, nil, "older than partitions.csv"},
		{"PlatformIO, two environments", "platformio-esp32", func(t *testing.T, dir string) {
			if err := os.CopyFS(filepath.Join(dir, ".pio/build/other"), os.DirFS(filepath.Join(dir, ".pio/build/d1_mini32"))); err != nil {
				t.Fatal(err)
			}
		}, nil, "choose one with --env"},
		{"PlatformIO, no app offset", "platformio-esp32", replace(".pio/build/d1_mini32/idedata.json", "application_offset", "x"), nil, "application_offset"},
		{"ESP-IDF, not built", "esp-idf", remove("build"), nil, "build/flasher_args.json; run idf.py build"},
		{"ESP-IDF, image gone", "esp-idf", remove("build/hello.bin"), nil, "hello.bin"},
		{"ESP-IDF, image for another chip", "esp-idf", replace("build/flasher_args.json", `"esp32"`, `"esp32s3"`), nil, "the build output is for esp32s3, but the image at"},
		{"Arduino, not built", "arduino/sketch", remove("build"), nil, "flash_args; run arduino-cli compile --export-binaries"},
		{"no project", "esp-idf", remove("build", "CMakeLists.txt"), nil, "no PlatformIO, ESP-IDF or Arduino project"},
		{"no folder", "esp-idf", func(t *testing.T, dir string) { remove("../esp-idf")(t, dir) }, nil, "is not a folder"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := start(t).take()
			dir := project(t, c.project)
			c.change(t, dir)
			exit, out := b.jig("", append([]string{"bundle", "upload", dir}, c.args...)...)
			if exit != 2 || !strings.Contains(out, c.want) {
				t.Fatalf("exit %d, want %q in %s", exit, c.want, out)
			}
		})
	}
}

func TestAnEnvironmentOrBuildFolderCanBeChosen(t *testing.T) {
	b := start(t).take()
	dir := project(t, "platformio-esp32")
	if err := os.CopyFS(filepath.Join(dir, ".pio/build/other"), os.DirFS(filepath.Join(dir, ".pio/build/d1_mini32"))); err != nil {
		t.Fatal(err)
	}
	b.upload(dir, "--env", "d1_mini32")
	sketch := project(t, "arduino/sketch")
	b.upload(sketch, "--build-dir", filepath.Join(sketch, "build/esp32.esp32.d1_mini32"))
}

func TestUploadingNeedsTheHold(t *testing.T) {
	exit, out := start(t).jig("", "bundle", "upload", project(t, "esp-idf"))
	if exit != 4 || !strings.Contains(out, "no_hold") {
		t.Fatalf("exit %d, %s", exit, out)
	}
}

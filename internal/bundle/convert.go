package bundle

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// NoBuild says which build output was looked for and how to make it.
type NoBuild struct{ Reason string }

func (e *NoBuild) Error() string { return e.Reason }

func noBuild(format string, args ...any) error { return &NoBuild{fmt.Sprintf(format, args...)} }

// Build is what a build tool reported about its output.
type Build struct {
	Tool   string
	Chip   string
	Flash  Flash
	Images []Source
}

// Choice picks one of several builds in a project.
type Choice struct {
	Env      string // PlatformIO environment
	BuildDir string // where the build output is, if not in the usual place
}

// FromProject reads the build output of a PlatformIO, ESP-IDF or Arduino project. Offsets come from the
// files the build tool wrote.
func FromProject(dir string, pick Choice) (Build, error) {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return Build{}, noBuild("%s is not a folder", dir)
	}
	build := pick.BuildDir
	if exists(dir, "platformio.ini") {
		return platformIO(dir, build, pick.Env)
	}
	if pick.Env != "" {
		return Build{}, noBuild("--env is for PlatformIO projects, and there is no %s", filepath.Join(dir, "platformio.ini"))
	}
	if build == "" {
		build = filepath.Join(dir, "build")
	}
	if exists(build, "flasher_args.json") {
		return espIDF(build)
	}
	if exists(build, "flash_args") {
		return arduino(build)
	}
	found, err := filepath.Glob(filepath.Join(build, "*", "flash_args"))
	if err != nil {
		return Build{}, err
	}
	switch sketches, _ := filepath.Glob(filepath.Join(dir, "*.ino")); {
	case len(found) == 1:
		return arduino(filepath.Dir(found[0]))
	case len(found) > 1:
		return Build{}, noBuild("there are builds for several boards: %s; choose one with --build-dir", strings.Join(found, ", "))
	case len(sketches) > 0:
		return Build{}, noBuild("no build output: looked for %s; run arduino-cli compile --export-binaries", filepath.Join(build, "*", "flash_args"))
	case exists(dir, "CMakeLists.txt"):
		return Build{}, noBuild("no build output: looked for %s; run idf.py build", filepath.Join(build, "flasher_args.json"))
	}
	return Build{}, noBuild("%s is no PlatformIO, ESP-IDF or Arduino project: looked for platformio.ini, %s, CMakeLists.txt and *.ino",
		dir, filepath.Join(build, "flasher_args.json"))
}

func exists(elem ...string) bool {
	_, err := os.Stat(filepath.Join(elem...))
	return err == nil
}

func platformIO(dir, build, env string) (Build, error) {
	const make = "run pio run -t idedata"
	if build == "" {
		build = filepath.Join(dir, ".pio", "build")
	}
	if env == "" {
		found, err := filepath.Glob(filepath.Join(build, "*", "firmware.bin"))
		if err != nil {
			return Build{}, err
		}
		if len(found) == 0 {
			return Build{}, noBuild("no build output: looked for %s; run pio run, then pio run -t idedata", filepath.Join(build, "*", "firmware.bin"))
		}
		if len(found) > 1 {
			var envs []string
			for _, f := range found {
				envs = append(envs, filepath.Base(filepath.Dir(f)))
			}
			return Build{}, noBuild("there are builds of several environments: %s; choose one with --env", strings.Join(envs, ", "))
		}
		env = filepath.Base(filepath.Dir(found[0]))
	}
	path := filepath.Join(build, env, "idedata.json")
	var data struct {
		Compiler string `json:"cc_path"`
		Program  string `json:"prog_path"`
		Extra    struct {
			Images []struct{ Offset, Path string } `json:"flash_images"`
			App    string                          `json:"application_offset"`
		} `json:"extra"`
	}
	if err := readJSON(path, &data, make+" -e "+env); err != nil {
		return Build{}, err
	}
	if older(path, filepath.Join(dir, "platformio.ini")) {
		return Build{}, noBuild("%s is older than platformio.ini, so its offsets may be wrong; %s -e %s", path, make, env)
	}
	// The app's offset can come from the partition table, and pio run alone does not write it down again.
	tables, err := filepath.Glob(filepath.Join(dir, "*.csv"))
	if err != nil {
		return Build{}, err
	}
	for _, im := range data.Extra.Images {
		if strings.Contains(filepath.Base(im.Path), "partition") {
			tables = append(tables, im.Path)
		}
	}
	for _, table := range tables {
		if older(path, table) {
			return Build{}, noBuild("%s is older than %s, so its offsets may be wrong; %s -e %s", path, filepath.Base(table), make, env)
		}
	}
	b := Build{Tool: "platformio", Flash: Flash{Mode: "keep", Freq: "keep", Size: "keep"}}
	app := data.Extra.App
	if strings.Contains(filepath.Base(data.Compiler), "lx106") { // the compiler of the ESP8266, whose images name no chip
		b.Chip = "esp8266"
		if app == "" && len(data.Extra.Images) == 0 {
			app = "0x0" // PlatformIO reports none: this chip can only start from the beginning of its flash
		}
	}
	if app == "" {
		return Build{}, noBuild("%s has no application_offset; %s -e %s with a current PlatformIO", path, make, env)
	}
	for _, im := range data.Extra.Images {
		if err := b.add(im.Offset, im.Path); err != nil {
			return Build{}, err
		}
	}
	if err := b.add(app, strings.TrimSuffix(data.Program, filepath.Ext(data.Program))+".bin"); err != nil {
		return Build{}, err
	}
	return b, b.checkChip()
}

func espIDF(build string) (Build, error) {
	path := filepath.Join(build, "flasher_args.json")
	var data struct {
		Files    map[string]string `json:"flash_files"`
		Settings struct {
			Mode string `json:"flash_mode"`
			Freq string `json:"flash_freq"`
			Size string `json:"flash_size"`
		} `json:"flash_settings"`
		Extra struct {
			Chip string `json:"chip"`
		} `json:"extra_esptool_args"`
	}
	if err := readJSON(path, &data, "run idf.py build"); err != nil {
		return Build{}, err
	}
	if len(data.Files) == 0 || data.Extra.Chip == "" {
		return Build{}, noBuild("%s names no files or no chip; run idf.py build", path)
	}
	b := Build{Tool: "esp-idf", Chip: data.Extra.Chip, Flash: Flash(data.Settings)}
	for offset, file := range data.Files {
		if err := b.add(offset, inside(build, file)); err != nil {
			return Build{}, err
		}
	}
	return b, b.checkChip()
}

// arduino reads flash_args: options in the first line, then an offset and a file in each line.
func arduino(build string) (Build, error) {
	path := filepath.Join(build, "flash_args")
	text, err := os.ReadFile(path)
	if err != nil {
		return Build{}, noBuild("no build output: %v; run arduino-cli compile --export-binaries", err)
	}
	b := Build{Tool: "arduino", Flash: Flash{Mode: "keep", Freq: "keep", Size: "keep"}}
	for _, line := range strings.Split(string(text), "\n") {
		words := strings.Fields(line)
		switch {
		case len(words) == 0:
		case strings.HasPrefix(words[0], "--"):
			for i := 0; i+1 < len(words); i += 2 {
				switch strings.ReplaceAll(words[i], "_", "-") {
				case "--flash-mode":
					b.Flash.Mode = words[i+1]
				case "--flash-freq":
					b.Flash.Freq = words[i+1]
				case "--flash-size":
					b.Flash.Size = words[i+1]
				}
			}
		default:
			offset, file, _ := strings.Cut(strings.TrimSpace(line), " ")
			if err := b.add(offset, inside(build, strings.Trim(strings.TrimSpace(file), `"`))); err != nil {
				return Build{}, err
			}
		}
	}
	if len(b.Images) == 0 {
		return Build{}, noBuild("%s names no images; run arduino-cli compile --export-binaries", path)
	}
	return b, b.checkChip()
}

func inside(dir, file string) string {
	if filepath.IsAbs(file) {
		return file
	}
	return filepath.Join(dir, file)
}

func readJSON(path string, v any, how string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return noBuild("no build output: looked for %s; %s", path, how)
	}
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		return noBuild("%s: %v; %s", path, err, how)
	}
	return nil
}

func older(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && x.ModTime().Before(y.ModTime())
}

func (b *Build) add(offset, file string) error {
	n, err := strconv.ParseInt(offset, 0, 64)
	if err != nil {
		return noBuild("the build output gives %q as the offset of %s", offset, file)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return noBuild("the build output names a file that cannot be read: %v; build the project again", err)
	}
	b.Images = append(b.Images, Source{Offset: n, Data: data})
	return nil
}

// chipIDs are the chip IDs in the header of an app or bootloader image, as in esptool's IMAGE_CHIP_ID.
var chipIDs = map[uint16]string{0: "esp32", 2: "esp32s2", 5: "esp32c3", 9: "esp32s3", 12: "esp32c2", 13: "esp32c6",
	16: "esp32h2", 18: "esp32p4", 20: "esp32c61", 23: "esp32c5"}

const (
	imageMagic  = 0xe9
	imageHeader = 24 // bytes, with the chip ID at 12
)

// checkChip compares the chip IDs in the images with the chip the build tool named. If it named none, the
// IDs decide. The images of an ESP8266 have no chip ID.
func (b *Build) checkChip() error {
	named := b.Chip != ""
	if b.Chip == "esp8266" {
		return nil
	}
	for _, im := range b.Images {
		if len(im.Data) < imageHeader || im.Data[0] != imageMagic {
			continue // a partition table or other data
		}
		id := binary.LittleEndian.Uint16(im.Data[12:])
		chip, known := chipIDs[id]
		switch {
		case !known && named:
			// A chip newer than this program: the build tool knows better.
		case !known:
			return noBuild("the image at %#x is for an unknown chip (ID %d)", im.Offset, id)
		case b.Chip == "":
			b.Chip = chip
		case b.Chip != chip:
			return noBuild("the build output is for %s, but the image at %#x is for %s; build the project again", b.Chip, im.Offset, chip)
		}
	}
	if b.Chip == "" {
		return noBuild("no image in the build output says which chip it is for")
	}
	return nil
}

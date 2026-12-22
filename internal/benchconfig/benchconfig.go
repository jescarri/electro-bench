// Package benchconfig reads the bench config: the known boards and their wiring.
package benchconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Config is the content of the bench config file.
type Config struct {
	Boards []Board `yaml:"boards"`
}

// Board is a board the jig knows.
type Board struct {
	ID        string          `yaml:"id"`
	Chip      string          `yaml:"chip"`
	USB       USB             `yaml:"usb"`
	Baud      int             `yaml:"baud"`       // of the serial log after a reset; default 115200
	FlashBaud int             `yaml:"flash_baud"` // default 460800
	GPIO      map[string]Line `yaml:"gpio"`
}

// USB identifies the board's USB adapter. Path, such as 1-1.1, is the physical port; it tells adapters with
// the same serial number apart.
type USB struct {
	Vendor  string `yaml:"vendor"`
	Product string `yaml:"product"`
	Serial  string `yaml:"serial"`
	Path    string `yaml:"path"`
}

// Line is a Pi pin wired to the board.
type Line struct {
	Pin       *int   `yaml:"pin"` // BCM number
	Direction string `yaml:"direction"`
	Drive     string `yaml:"drive"`
	Pull      string `yaml:"pull"`
	Active    string `yaml:"active"`
	Idle      string `yaml:"idle"`
}

// Chips lists the chips the jig knows, by esptool's names.
var Chips = []string{"esp8266", "esp32", "esp32s2", "esp32s3", "esp32c2", "esp32c3", "esp32c5", "esp32c6", "esp32c61", "esp32h2", "esp32p4"}

// Bluetooth says whether a chip has Bluetooth LE. The ESP8266, ESP32-S2 and ESP32-P4 have none.
func Bluetooth(chip string) bool {
	return slices.Contains(Chips, chip) && !slices.Contains([]string{"esp8266", "esp32s2", "esp32p4"}, chip)
}

var (
	name = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	hex4 = regexp.MustCompile(`^[0-9a-f]{4}$`)
)

// Load reads and checks a bench config file.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("bench config %s: %w", path, err)
	}
	return c, nil
}

// Parse reads and checks a bench config.
func Parse(b []byte) (*Config, error) {
	c := &Config{}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	for i := range c.Boards {
		b := &c.Boards[i]
		b.USB.Vendor, b.USB.Product = strings.ToLower(b.USB.Vendor), strings.ToLower(b.USB.Product)
		if b.Baud == 0 {
			b.Baud = 115200
		}
		if b.FlashBaud == 0 {
			b.FlashBaud = 460800
		}
		if err := b.check(); err != nil {
			return nil, fmt.Errorf("board %d (%s): %w", i+1, b.ID, err)
		}
		for _, other := range c.Boards[:i] {
			if other.ID == b.ID {
				return nil, fmt.Errorf("two boards have the ID %s", b.ID)
			}
			if !differ(other.USB, b.USB) {
				return nil, fmt.Errorf("boards %s and %s cannot be told apart by USB identity; give both a usb path", other.ID, b.ID)
			}
		}
	}
	return c, nil
}

// differ reports whether no USB device can match both.
func differ(a, b USB) bool {
	set := func(x, y string) bool { return x != "" && y != "" && x != y }
	return a.Vendor != b.Vendor || a.Product != b.Product || set(a.Serial, b.Serial) || set(a.Path, b.Path)
}

func (b *Board) check() error {
	if !name.MatchString(b.ID) {
		return errors.New("id: use small letters, digits and dashes")
	}
	if !slices.Contains(Chips, b.Chip) {
		return fmt.Errorf("chip %q is none of %v", b.Chip, Chips)
	}
	if !hex4.MatchString(b.USB.Vendor) || !hex4.MatchString(b.USB.Product) {
		return errors.New(`usb vendor and product: write them as 4 hex digits in quotes, such as "10c4"`)
	}
	if b.Baud < 0 || b.FlashBaud < 0 {
		return errors.New("baud and flash_baud must be positive")
	}
	pins := map[int]string{}
	for n, l := range b.GPIO {
		if !name.MatchString(n) {
			return fmt.Errorf("gpio line %q: use small letters, digits and dashes", n)
		}
		if err := l.check(); err != nil {
			return fmt.Errorf("gpio line %s: %w", n, err)
		}
		if other, taken := pins[*l.Pin]; taken {
			return fmt.Errorf("gpio lines %s and %s use the same pin %d", min(n, other), max(n, other), *l.Pin)
		}
		pins[*l.Pin] = n
	}
	return nil
}

func (l Line) check() error {
	if l.Pin == nil {
		return errors.New("pin is missing")
	}
	if *l.Pin < 0 || *l.Pin > 27 {
		return fmt.Errorf("pin %d is not a BCM number from 0 to 27", *l.Pin)
	}
	one := func(field, value string, allowed ...string) error {
		if !slices.Contains(allowed, value) {
			return fmt.Errorf("%s %q is none of %v", field, value, allowed)
		}
		return nil
	}
	err := errors.Join(
		one("direction", l.Direction, "input", "output"),
		one("pull", l.Pull, "", "none", "up", "down"),
		one("active", l.Active, "high", "low"))
	if l.Direction == "output" {
		return errors.Join(err, one("drive", l.Drive, "open-drain", "push-pull"), one("idle", l.Idle, "active", "inactive"))
	}
	if l.Drive != "" || l.Idle != "" {
		err = errors.Join(err, errors.New("an input has no drive and no idle state"))
	}
	return err
}

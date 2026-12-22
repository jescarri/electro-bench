package ble

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jescarri/electro-bench/internal/core"
)

// Profile is the Bluetooth LE device that the jig becomes.
type Profile struct {
	Name      string    `json:"name" jsonschema:"the name the jig advertises: 1 to 26 bytes, less what advertise takes"`
	Services  []Service `json:"services" jsonschema:"1 to 16 services"`
	Advertise []string  `json:"advertise,omitempty" jsonschema:"UUIDs of services to name in the advertisement. It holds 31 bytes: 3 for flags, 2 plus the name, and 2 plus 2 for each 16-bit or 16 for each 128-bit UUID. Default none"`
}

// Service is a GATT service of the profile.
type Service struct {
	UUID            string           `json:"uuid" jsonschema:"16-bit, such as 180d, or 128-bit UUID"`
	Characteristics []Characteristic `json:"characteristics" jsonschema:"1 to 32 characteristics"`
}

// Characteristic is a GATT characteristic of the profile.
type Characteristic struct {
	UUID     string   `json:"uuid" jsonschema:"16-bit or 128-bit UUID, unique in the profile"`
	Flags    []string `json:"flags" jsonschema:"what the board may do: read, write, write-without-response, notify, indicate. Nothing that needs pairing"`
	Value    string   `json:"value,omitempty" jsonschema:"first value, as text"`
	ValueHex string   `json:"value_hex,omitempty" jsonschema:"first value, as hex bytes, instead of value"`
}

var flagNames = []string{"read", "write", "write-without-response", "notify", "indicate"}

const (
	maxValue    = 512 // the longest attribute value in Bluetooth LE
	advertSpace = 31
)

var (
	uuid16  = regexp.MustCompile(`^[0-9a-f]{4}$`)
	uuid32  = regexp.MustCompile(`^[0-9a-f]{8}$`)
	uuid128 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

const baseUUID = "-0000-1000-8000-00805f9b34fb"

// UUID returns a UUID in the one form the jig uses: 4 hex digits for a 16-bit one, else the full 128 bits, in lower
// case. A 128-bit UUID on the Bluetooth base becomes 16 bits again, so either form finds the same characteristic.
func UUID(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case uuid16.MatchString(s):
		return s, true
	case uuid32.MatchString(s):
		if strings.HasPrefix(s, "0000") {
			return s[4:], true
		}
		return s + baseUUID, true
	case uuid128.MatchString(s):
		if strings.HasSuffix(s, baseUUID) && strings.HasPrefix(s, "0000") {
			return s[4:8], true
		}
		return s, true
	}
	return "", false
}

// bad is an invalid profile: it names the field.
func bad(field, format string, args ...any) error {
	return core.BadInput("%s: %s", field, fmt.Sprintf(format, args...)).With("field", field)
}

// value returns the bytes of a value given as text or hex.
func value(field, text, hexText string) ([]byte, error) {
	if text != "" && hexText != "" {
		return nil, bad(field, "give value or value_hex, not both")
	}
	v := []byte(text)
	if hexText != "" {
		var err error
		if v, err = hex.DecodeString(strings.ReplaceAll(hexText, " ", "")); err != nil {
			return nil, bad(field+"_hex", "not hex bytes: %v", err)
		}
	}
	if len(v) > maxValue {
		return nil, bad(field, "%d bytes; at most %d", len(v), maxValue)
	}
	return v, nil
}

// check validates the profile and puts its UUIDs in the jig's form. Nothing is advertised before it passes.
func (p *Profile) check() error {
	if p.Name == "" || !utf8.ValidString(p.Name) {
		return bad("profile.name", "give a name of 1 to 26 bytes of UTF-8")
	}
	if len(p.Services) == 0 || len(p.Services) > 16 {
		return bad("profile.services", "give 1 to 16 services; there are %d", len(p.Services))
	}
	seen := map[string]string{}
	for i := range p.Services {
		s := &p.Services[i]
		field := fmt.Sprintf("profile.services[%d]", i)
		u, ok := UUID(s.UUID)
		if !ok {
			return bad(field+".uuid", "%q is not a 16-bit or 128-bit UUID", s.UUID)
		}
		if at, dup := seen[u]; dup {
			return bad(field+".uuid", "%s is also at %s", u, at)
		}
		s.UUID, seen[u] = u, field
		if len(s.Characteristics) == 0 || len(s.Characteristics) > 32 {
			return bad(field+".characteristics", "give 1 to 32 characteristics; there are %d", len(s.Characteristics))
		}
		for j := range s.Characteristics {
			c := &s.Characteristics[j]
			field := fmt.Sprintf("%s.characteristics[%d]", field, j)
			u, ok := UUID(c.UUID)
			if !ok {
				return bad(field+".uuid", "%q is not a 16-bit or 128-bit UUID", c.UUID)
			}
			if at, dup := seen[u]; dup {
				return bad(field+".uuid", "%s is also at %s; every UUID in a profile is unique, so that the jig can name it", u, at)
			}
			c.UUID, seen[u] = u, field
			if len(c.Flags) == 0 {
				return bad(field+".flags", "give at least one of %s", strings.Join(flagNames, ", "))
			}
			for k, f := range c.Flags {
				if !slices.Contains(flagNames, f) {
					return bad(fmt.Sprintf("%s.flags[%d]", field, k), "%q is not one of %s; the jig offers nothing that needs pairing", f,
						strings.Join(flagNames, ", "))
				}
			}
			if _, err := value(field+".value", c.Value, c.ValueHex); err != nil {
				return err
			}
		}
	}
	space := advertSpace - 3 - 2 - len(p.Name)
	if space < 0 {
		return bad("profile.name", "%d bytes; with the advertisement's flags at most 26 fit", len(p.Name))
	}
	var n16, n128 int
	for i, a := range p.Advertise {
		u, ok := UUID(a)
		field := fmt.Sprintf("profile.advertise[%d]", i)
		if !ok {
			return bad(field, "%q is not a 16-bit or 128-bit UUID", a)
		}
		if !slices.ContainsFunc(p.Services, func(s Service) bool { return s.UUID == u }) {
			return bad(field, "%s is not a service of the profile", u)
		}
		p.Advertise[i] = u
		if len(u) == 4 {
			n16++
		} else {
			n128++
		}
	}
	need := 0
	if n16 > 0 {
		need += 2 + 2*n16
	}
	if n128 > 0 {
		need += 2 + 16*n128
	}
	if need > space {
		return bad("profile.advertise", "these UUIDs need %d bytes and the name leaves %d of the advertisement's 31; name fewer services or shorten the name",
			need, space)
	}
	return nil
}

// shown is a value as the timeline and the results show it: hex always, and text when it is printable.
func shown(v []byte, into map[string]any) map[string]any {
	into["value_hex"] = hex.EncodeToString(v)
	if text, ok := printable(v); ok {
		into["value"] = text
	}
	return into
}

func printable(v []byte) (string, bool) {
	if len(v) == 0 || !utf8.Valid(v) {
		return "", false
	}
	for _, r := range string(v) {
		if r < 0x20 && r != '\n' && r != '\r' && r != '\t' || r == 0x7f {
			return "", false
		}
	}
	return string(v), true
}

// Value is a characteristic's value in a result.
type Value struct {
	ValueHex string `json:"value_hex"`
	Value    string `json:"value,omitempty" jsonschema:"the value as text, when it is printable"`
}

func valueOf(v []byte) Value {
	text, _ := printable(v)
	return Value{ValueHex: hex.EncodeToString(v), Value: text}
}

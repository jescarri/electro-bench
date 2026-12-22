package benchconfig_test

import (
	"os"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/benchconfig"
)

func TestTheExampleConfigIsValid(t *testing.T) {
	c, err := benchconfig.Load("../../deploy/bench.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Boards) == 0 || c.Boards[0].FlashBaud != 460800 {
		t.Fatalf("%+v", c)
	}
}

func TestMistakesInTheConfigAreNamed(t *testing.T) {
	const board = "- {id: a, chip: esp32, usb: {vendor: '10c4', product: 'ea60', serial: '0001'}}\n"
	for _, c := range []struct{ yaml, want string }{
		{"boards:\n" + board + strings.Replace(board, "id: a", "id: b", 1), "boards a and b cannot be told apart"},
		{"boards:\n" + strings.Replace(board, "serial: '0001'", "path: 1-1.1", 1) + strings.Replace(board, "id: a", "id: b", 1), "cannot be told apart"},
		{"boards:\n" + board + board, "two boards have the ID a"},
		{"boards:\n" + strings.Replace(board, "esp32", "esp33", 1), `chip "esp33"`},
		{"boards:\n" + strings.Replace(board, "chip", "chjp", 1), "chjp"},
		{"boards:\n" + strings.Replace(board, "'10c4'", "'10c'", 1), "4 hex digits"},
		{"boards:\n" + strings.Replace(board, "}}", "}, gpio: {x: {pin: 40, direction: input, active: low}}}", 1), "pin 40"},
		{"boards:\n" + strings.Replace(board, "}}", "}, gpio: {x: {direction: input, active: low}}}", 1), "pin is missing"},
		{"boards:\n" + strings.Replace(board, "}}", "}, gpio: {x: {pin: 4, direction: output, active: low}}}", 1), "drive"},
		{"boards:\n" + strings.Replace(board, "}}", "}, gpio: {x: {pin: 4, direction: input, active: low, pull: sideways}}}", 1), `pull "sideways"`},
		{"boards:\n" + strings.Replace(board, "}}", "}, gpio: {x: {pin: 4, direction: input, active: low, debounce: 5}}}", 1), "debounce"},
		{"boards:\n" + strings.Replace(board, "}}", "}, gpio: {x: {pin: 4, direction: input, active: low}, y: {pin: 4, direction: input, active: low}}}", 1), "same pin 4"},
	} {
		if _, err := benchconfig.Parse([]byte(c.yaml)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want %q, got %v for\n%s", c.want, err, c.yaml)
		}
	}
	two := "boards:\n" + strings.Replace(board, "}}", ", path: 1-1.1}}", 1) + strings.Replace(strings.Replace(board, "id: a", "id: b", 1), "}}", ", path: 1-1.2}}", 1)
	if _, err := benchconfig.Parse([]byte(two)); err != nil {
		t.Errorf("same serial number, different paths: %v", err)
	}
	if _, err := os.Stat("../../deploy/bench.example.yaml"); err != nil {
		t.Error(err)
	}
}

package gpio

import (
	"errors"
	"strings"
	"time"

	"github.com/warthog618/go-gpiocdev"
	"golang.org/x/sys/unix"
)

// LineConfig is how a pin is opened.
type LineConfig struct {
	Output    bool
	OpenDrain bool   // an output that is pulled low or released, never driven high
	Pull      string // none, up or down
	ActiveLow bool
	Initial   bool // whether an output starts active
}

// Line is an open pin. Active and inactive are what the bench config calls so, not levels.
type Line interface {
	Set(active bool) error
	Get() (active bool, err error) // the level on the wire, also of an output
	Close() error                  // the pin keeps its level
}

// Edge is a change that the kernel saw on an input.
type Edge struct {
	Active bool
	At     time.Time // when the pin changed, which is a little before the jig heard of it
	Lost   int       // edges just before this one that came too fast for the jig
}

// openPin opens a pin of the Pi's header by its BCM number. onEdge is called for an input, one edge at a time.
func openPin(pin int, cfg LineConfig, onEdge func(Edge)) (Line, error) {
	chip, err := headerChip()
	if err != nil {
		return nil, err
	}
	bias := map[string]gpiocdev.LineReqOption{"up": gpiocdev.WithPullUp, "down": gpiocdev.WithPullDown}[cfg.Pull]
	if bias == nil {
		bias = gpiocdev.WithBiasDisabled
	}
	opts := []gpiocdev.LineReqOption{gpiocdev.WithConsumer("jigd"), bias}
	if cfg.ActiveLow {
		opts = append(opts, gpiocdev.AsActiveLow)
	}
	if cfg.Output {
		if cfg.OpenDrain {
			opts = append(opts, gpiocdev.AsOpenDrain)
		}
		// The pin becomes an output with this value at once, so it never shows another level.
		opts = append(opts, gpiocdev.AsOutput(value(cfg.Initial)))
	} else {
		opts = append(opts, gpiocdev.AsInput, gpiocdev.WithBothEdges, gpiocdev.WithEventBufferSize(1024),
			gpiocdev.WithEventHandler(edges(onEdge)))
	}
	l, err := gpiocdev.RequestLine(chip, pin, opts...)
	if err != nil {
		return nil, err
	}
	return kernelLine{l}, nil
}

func edges(onEdge func(Edge)) gpiocdev.EventHandler {
	var last uint32
	return func(e gpiocdev.LineEvent) {
		var now unix.Timespec
		at := time.Now()
		if unix.ClockGettime(unix.CLOCK_MONOTONIC, &now) == nil {
			at = at.Add(e.Timestamp - time.Duration(now.Nano()))
		}
		lost := int(e.LineSeqno - last - 1)
		last = e.LineSeqno
		onEdge(Edge{Active: e.Type == gpiocdev.LineEventRisingEdge, At: at, Lost: lost})
	}
}

// headerChip finds the chip of the Pi's 40-pin header, whose number differs between kernels.
func headerChip() (string, error) {
	for _, name := range gpiocdev.Chips() {
		c, err := gpiocdev.NewChip(name)
		if err != nil {
			continue
		}
		label := c.Label
		_ = c.Close()
		if strings.HasPrefix(label, "pinctrl-bcm2") {
			return name, nil
		}
	}
	return "", errors.New("this machine has no Raspberry Pi GPIO chip")
}

type kernelLine struct{ l *gpiocdev.Line }

func (k kernelLine) Set(active bool) error { return k.l.SetValue(value(active)) }
func (k kernelLine) Close() error          { return k.l.Close() }
func (k kernelLine) Get() (bool, error) {
	v, err := k.l.Value()
	return v != 0, err
}

func value(active bool) int {
	if active {
		return 1
	}
	return 0
}

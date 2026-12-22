package ble

import (
	"context"
	"sync"
	"testing"

	"github.com/jescarri/electro-bench/internal/core"
)

// Starts of Bluetooth LE that end at the same moment neither free the radio while one still runs, nor leave it claimed
// when none runs (found by the verifier). The race is between the driver's own goroutines, which requests through the
// HTTP API cannot time, so this test calls the driver's bookkeeping directly.
func TestStartsEndingTogetherKeepTheRadioRight(t *testing.T) {
	d := New(Options{})
	c, err := core.New(core.Options{DataDir: t.TempDir()}, d)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	other := core.Claim{Resource: "radio", Driver: "other", Use: "on"}
	for round := 0; round < 3000; round++ {
		var wg sync.WaitGroup
		var mu sync.Mutex
		var taken bool
		for k := 0; k < 4; k++ {
			wg.Go(func() {
				if done, err := d.useRadio("scan"); err == nil {
					done()
				}
			})
		}
		wg.Go(func() {
			done, err := d.useRadio("client")
			if err != nil {
				return
			}
			for range 20 {
				if c.Claim(other) == nil {
					mu.Lock()
					taken = true
					mu.Unlock()
					c.Unclaim("radio", "other")
				}
			}
			done()
		})
		wg.Wait()
		if taken {
			t.Fatalf("round %d: another driver took the radio while a connection was starting", round)
		}
		if err := c.Claim(other); err != nil {
			t.Fatalf("round %d: the radio is still claimed with nothing running: %v", round, err)
		}
		c.Unclaim("radio", "other")
	}
}

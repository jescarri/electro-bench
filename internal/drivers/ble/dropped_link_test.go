package ble_test

import (
	"testing"

	"github.com/jescarri/electro-bench/internal/drivers/ble/fakebluez"
)

func TestADroppedLinkIsTriedAgain(t *testing.T) {
	b := start(t, fakebluez.Options{})
	b.bluez.Add(testfwServer())
	b.bluez.NextLinks(fakebluez.Drops)
	j := b.Take()
	var s struct {
		Services []struct{ UUID string }
	}
	j.Observe("ble.connect", `{"address":"`+peripheral+`","timeout_ms":5000}`, &s)
	if len(s.Services) != 1 {
		t.Errorf("services %+v", s)
	}
	j.Observe("ble.read", `{"characteristic":"e1ec7b00-0000-4000-8000-000000000002"}`, nil)
}

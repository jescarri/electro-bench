package ble

import (
	"github.com/godbus/dbus/v5"

	"github.com/jescarri/electro-bench/internal/core"
)

// client is the jig as a Bluetooth LE client of the board.
type client struct{}

func (*client) has(dbus.ObjectPath) bool { return false }
func (*client) lost(dbus.ObjectPath)     {}

func (d *Driver) stopClient(string) {}

func (d *Driver) clientOps() []core.Operation { return nil }

func (d *Driver) notified(dbus.ObjectPath, []byte) {}

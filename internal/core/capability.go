package core

import (
	"net/netip"
)

// AccessPoint is what a driver that runs the test WiFi's access point offers to drivers that need it, such as the
// broker, which do not know that driver.
type AccessPoint interface {
	// AccessPoint returns the Pi's address on the running access point, or a refusal that names the current mode.
	AccessPoint() (netip.Addr, error)
	// OnAccessPointEnd calls f, from another goroutine, each time access point mode ends. The returned function stops that.
	OnAccessPointEnd(f func()) (cancel func())
}

// Offer makes a capability, such as AccessPoint, available to the other drivers. Drivers offer theirs in Start.
func (c *Core) Offer(capability any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.capabilities = append(c.capabilities, capability)
}

// Capability finds a capability that a driver offers.
func Capability[T any](c *Core) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range c.capabilities {
		if t, ok := v.(T); ok {
			return t, true
		}
	}
	var zero T
	return zero, false
}

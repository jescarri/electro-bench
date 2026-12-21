package core

import (
	"sync"
	"time"
)

// Clock tells the time. Now never goes backwards, also when the system clock is set back.
type Clock interface{ Now() time.Time }

// SteadyClock starts at the system time and advances with the monotonic clock only.
type SteadyClock struct {
	mu   sync.Mutex
	wall func() time.Time     // the system clock, which may be changed at any moment
	mono func() time.Duration // time since some fixed moment
	base time.Time
}

// NewClock starts a clock at the system time.
func NewClock() *SteadyClock {
	start := time.Now()
	return ClockFrom(time.Now, func() time.Duration { return time.Since(start) })
}

// ClockFrom makes a clock from a system clock and a monotonic one.
func ClockFrom(wall func() time.Time, mono func() time.Duration) *SteadyClock {
	return &SteadyClock{wall: wall, mono: mono, base: wall().Round(0).Add(-mono())}
}

// Now is the time on this clock.
func (c *SteadyClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.base.Add(c.mono())
}

// Sync catches up with a system clock that was set forward. The Pi has no battery-backed clock, so the
// service may start with a wrong time. Called between runs only: within a run, time does not jump.
func (c *SteadyClock) Sync() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if base := c.wall().Round(0).Add(-c.mono()); base.After(c.base) {
		c.base = base
	}
}

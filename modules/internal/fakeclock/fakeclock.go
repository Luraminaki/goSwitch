// Package fakeclock provides a manually advanced clock for tests, so time-dependent
// behaviour (session TTL, idle timeouts) can be exercised without sleeping.
package fakeclock

import (
	"sync"
	"time"
)

// Clock is a concurrency-safe clock that only moves when Advance is called.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// New returns a Clock frozen at start.
func New(start time.Time) *Clock {
	return &Clock{now: start}
}

// Now returns the clock's current time; its signature matches time.Now so it can be
// injected wherever a func() time.Time is expected.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

// Advance moves the clock forward by d.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

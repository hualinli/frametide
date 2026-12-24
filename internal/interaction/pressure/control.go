// Package pressure converts committed throughput and backlog into a partition budget.
package pressure

import (
	"math"
	"time"
)

const (
	Normal = -1
	Stop   = 0
)

type Sample struct {
	Elapsed            time.Duration
	Committed, Backlog int
	Oldest             time.Duration
}
type Controller struct {
	capacity                 float64
	bad, good, stalled, held time.Duration
	rate                     int
}

func (c *Controller) Observe(s Sample) int {
	if s.Elapsed <= 0 {
		return Stop
	}
	if s.Backlog > 0 && s.Committed == 0 {
		c.stalled += s.Elapsed
	} else {
		c.stalled = 0
	}
	if c.stalled >= 3*time.Second {
		c.rate = 0
		c.good = 0
		c.held = 0
		c.bad = time.Second
		return Stop
	}
	// Only a worker with queued work gives a useful capacity estimate. Never
	// estimate spare capacity from idle time or a partially filled first window.
	if s.Committed > 0 && s.Backlog > 0 && s.Oldest >= s.Elapsed {
		speed := float64(s.Committed) / s.Elapsed.Seconds()
		alpha := .15
		if speed < c.capacity {
			alpha = .5
		}
		if c.capacity == 0 {
			alpha = 1
		}
		c.capacity += alpha * (speed - c.capacity)
	}
	drain := float64(s.Backlog) / max(1, c.capacity)
	if s.Oldest >= 500*time.Millisecond || c.capacity > 0 && drain >= 1 {
		c.bad += s.Elapsed
	} else {
		c.bad = 0
	}
	if c.rate == 0 {
		if c.capacity == 0 || c.bad < time.Second {
			return Normal
		}
	} else {
		c.held += s.Elapsed
		if s.Oldest <= 100*time.Millisecond && drain <= .2 {
			c.good += s.Elapsed
		} else {
			c.good = 0
		}
		if c.good >= 2500*time.Millisecond && c.held >= 3*time.Second {
			c.rate = 0
			c.held = 0
			c.good = 0
			c.bad = 0
			return Normal
		}
	}
	target := max(1, int(math.Floor(.8*c.capacity)))
	if c.rate == 0 || math.Abs(float64(target-c.rate)) >= .1*float64(c.rate) {
		c.rate = target
	}
	return c.rate
}

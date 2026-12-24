package main

import "math"

type sample struct {
	sec, age                    float64
	arrivals, admitted, done, q int
	busy, offline               bool
}
type control struct {
	kind, mode                         string
	rate, cap, stay, sinceProbe, stale float64
	bad, good, slack                   int
}

func newControl(kind string) *control { return &control{kind: kind, mode: "normal", rate: -1} }
func (c *control) set(mode string, rate float64) {
	rate = math.Round(rate)
	if c.mode != mode {
		c.stay = 0
		c.bad = 0
		c.good = 0
		c.slack = 0
		c.sinceProbe = 0
	}
	if c.mode != mode || rate <= 0 || math.Abs(rate-c.rate) >= 0.1*c.rate {
		c.rate = rate
	}
	c.mode = mode
}
func (c *control) observe(s sample) {
	if c.kind == "A" {
		return
	}
	c.stay += s.sec
	c.sinceProbe += s.sec
	if s.offline {
		c.stale += s.sec
		if c.stale >= 3 {
			c.set("stop", 0)
		}
		return
	}
	c.stale = 0
	speed := float64(s.done) / s.sec
	if c.kind == "B" {
		c.mode, c.rate = "direct", speed
		return
	}
	if s.busy && speed > 0 {
		a := .15
		if speed < c.cap {
			a = .5
		}
		if c.cap == 0 {
			a = 1
		}
		c.cap += a * (speed - c.cap)
	}
	if c.mode == "stop" {
		if s.done == 0 && s.q > 0 {
			return
		}
		c.set("limit", max(50, c.cap*.8))
		return
	}
	if c.cap == 0 {
		return
	}
	drain := float64(s.q) / c.cap
	if s.age >= .5 || drain >= 1 {
		c.bad++
	} else {
		c.bad = 0
	}
	if s.age <= .1 && drain <= .2 {
		c.good++
	} else {
		c.good = 0
	}
	probe := c.kind == "D" || c.kind == "C+" || c.kind == "fast"
	if c.mode == "normal" && c.bad < 2 {
		return
	}
	if c.mode == "probe" && c.bad < 2 {
		if float64(s.arrivals) < c.rate*s.sec*.9 && s.q == 0 {
			c.slack++
		} else {
			c.slack = 0
		}
		if c.slack >= 3 {
			c.set("normal", -1)
			return
		}
		if c.sinceProbe >= 1 && s.age < .5 && drain < 1 {
			step := .10
			if c.kind == "fast" {
				step = .25
			}
			c.set("probe", math.Ceil(c.rate+max(50, step*c.rate)))
			c.sinceProbe = 0
		}
		return
	}
	if c.mode == "limit" && c.good >= 5 && c.stay >= 3 {
		if probe {
			c.set("probe", max(c.rate, c.cap*.8))
		} else {
			c.set("normal", -1)
		}
		return
	}
	target := c.cap * .8
	if c.kind == "D" || c.kind == "fast" || c.kind == "D-" {
		target = max(0, min(.9*c.cap, c.cap-float64(s.q)/5))
	}
	c.set("limit", target)
}

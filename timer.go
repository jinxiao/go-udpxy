package main

import (
	"os"
	"time"
)

// Only the pump changes the clock. The registry closes the underlying
// descriptor on cancellation. Fall back permanently if timerfd is unavailable.
type batchClock struct {
	timer  *os.File
	ticker *time.Ticker
}

func (c *batchClock) reset(period time.Duration) {
	if c.ticker != nil {
		c.ticker.Reset(period)
		return
	}
	if c.timer == nil || !armTimer(c.timer, period) {
		c.ticker = time.NewTicker(period)
	}
}

func (c *batchClock) wait(done <-chan struct{}, period time.Duration) bool {
	if c.ticker == nil {
		var buf [8]byte
		if _, err := c.timer.Read(buf[:]); err == nil {
			return true
		}
		select {
		case <-done:
			return false
		default:
		}
		c.ticker = time.NewTicker(period)
	}
	select {
	case <-done:
		return false
	case <-c.ticker.C:
		return true
	}
}

func (c *batchClock) stop() {
	if c.ticker != nil {
		c.ticker.Stop()
	}
}

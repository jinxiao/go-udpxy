package main

import "time"

// Estimate how long this channel takes to fill 96 KiB. Measure the entire
// drain cycle because a single tick may produce several output blocks.
func batchInterval(current, ceiling, elapsed time.Duration, bytes int) time.Duration {
	const target = 96 << 10
	if bytes == 0 {
		return min(2*current, ceiling)
	}
	desired := time.Duration(float64(elapsed) * target / float64(bytes))
	desired = max(time.Millisecond, min(desired, ceiling))
	// React immediately to a large rate increase. Smooth smaller changes and
	// leave the ticker running through ordinary packet and scheduler jitter.
	switch {
	case desired < current*3/4:
		return desired
	case desired > current-current/32 && desired < current+current/32:
		return current
	default:
		return current + (desired-current)/4
	}
}

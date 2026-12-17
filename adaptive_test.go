package main

import (
	"testing"
	"time"
)

func TestBatchIntervalRateChange(t *testing.T) {
	const ceiling = 75 * time.Millisecond
	// 1316-byte datagrams, first 1000/s, then 4000/s and back.
	current := ceiling
	for i, pps := range []int{1000, 4000, 1000} {
		for step := 0; step < 20; step++ {
			packets := int(current * time.Duration(pps) / time.Second)
			current = batchInterval(current, ceiling, current, 1316*packets)
			if pps == 4000 && current > 20*time.Millisecond {
				t.Fatalf("step %d at %d packets/s: slow response %v", step, pps, current)
			}
		}
		expected := time.Second * (96 << 10) / time.Duration(1316*pps)
		if current < expected*95/100 || current > expected*105/100 {
			t.Fatalf("phase %d: got %v, want close to %v", i, current, expected)
		}
	}
}

func TestBatchIntervalBounds(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name                      string
		current, ceiling, elapsed time.Duration
		bytes                     int
		want                      time.Duration
	}{
		{"scheduler delay", 20 * ms, 75 * ms, 40 * ms, 192 << 10, 20 * ms},
		{"packet jitter", 20 * ms, 75 * ms, 20 * ms, 97 << 10, 20 * ms},
		{"burst", 75 * ms, 75 * ms, 75 * ms, 384 << 10, 18750 * time.Microsecond},
		{"minimum", 10 * ms, 75 * ms, 10 * ms, 2 << 20, ms},
		{"empty", 10 * ms, 75 * ms, 10 * ms, 0, 20 * ms},
		{"empty at ceiling", 40 * ms, 75 * ms, 40 * ms, 0, 75 * ms},
		{"low rate", 20 * ms, 40 * ms, 20 * ms, 64, 25 * ms},
		{"custom ceiling", 4 * ms, 4 * ms, 4 * ms, 1, 4 * ms},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := batchInterval(tc.current, tc.ceiling, tc.elapsed, tc.bytes); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

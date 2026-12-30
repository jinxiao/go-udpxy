package main

import (
	"testing"
	"time"
)

func TestBatchClock(t *testing.T) {
	for _, useFD := range []bool{false, true} {
		t.Run(map[bool]string{false: "fallback", true: "timerfd"}[useFD], func(t *testing.T) {
			var c batchClock
			if useFD {
				c.timer = openTimer()
				if c.timer == nil {
					t.Skip("timerfd unavailable")
				}
				defer c.timer.Close()
			}
			defer c.stop()
			done := make(chan struct{})
			c.reset(time.Hour)
			c.reset(time.Millisecond)
			if useFD && c.ticker != nil {
				t.Skip("timerfd_settime unavailable")
			}
			if !c.wait(done, time.Millisecond) {
				t.Fatal("missing tick")
			}
			c.reset(time.Hour)
			stopped := make(chan bool, 1)
			go func() { stopped <- !c.wait(done, time.Hour) }()
			close(done)
			if c.timer != nil {
				c.timer.Close()
			}
			select {
			case ok := <-stopped:
				if !ok {
					t.Fatal("unexpected tick")
				}
				if useFD && c.ticker != nil {
					t.Fatal("unexpected fallback ticker on shutdown")
				}
			case <-time.After(time.Second):
				t.Fatal("clock did not stop")
			}
		})
	}
}

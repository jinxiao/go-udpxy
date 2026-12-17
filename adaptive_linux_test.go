package main

import (
	"net/netip"
	"testing"
	"time"
)

func TestAdaptiveHTTPAcrossRenewals(t *testing.T) {
	pool := &streams{period: 75 * time.Millisecond, adaptive: true, active: make(map[netip.AddrPort]*stream)}
	testStream(t, 100*time.Millisecond, pool)
	pool.Lock()
	defer pool.Unlock()
	if len(pool.active) != 0 {
		t.Fatal("adaptive stream retained after disconnect")
	}
}

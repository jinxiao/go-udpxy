package main

import (
	"bytes"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestSharedHTTPAcrossRenewals(t *testing.T) {
	pool := &streams{period: 15 * time.Millisecond, active: make(map[streamKey]*stream)}
	testStream(t, 100*time.Millisecond, pool)
	pool.Lock()
	defer pool.Unlock()
	if len(pool.active) != 0 {
		t.Fatal("last HTTP client left a shared receiver behind")
	}
}

func TestSharedSlowViewer(t *testing.T) {
	iface, err := net.InterfaceByName("lo")
	if err != nil {
		t.Fatal(err)
	}
	pool := &streams{period: 5 * time.Millisecond, active: make(map[streamKey]*stream)}
	s := relay{source: &renewals{iface: iface}, idle: 2 * time.Second, shared: pool}
	local := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	probe, err := net.ListenUDP("udp4", local)
	if err != nil {
		t.Fatal(err)
	}
	addr := netip.AddrPortFrom(netip.MustParseAddr("239.255.42.113"), probe.LocalAddr().(*net.UDPAddr).AddrPort().Port())
	probe.Close()
	key := streamKey{addr: addr}
	h, slow, err := s.subscribe(key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { pool.Lock(); defer pool.Unlock(); pool.stop(key, h) }()
	same, fast, err := s.subscribe(key)
	if err != nil || same != h {
		t.Fatalf("did not reuse receiver: %v", err)
	}
	sender, err := net.DialUDP("udp4", local, net.UDPAddrFromAddrPort(addr))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	// Never consume from slow. The other viewer must still receive full packets.
	for i := 0; i < cap(slow)+3; i++ {
		payload := bytes.Repeat([]byte{byte(i)}, 65507)
		if _, err := sender.Write(payload); err != nil {
			t.Fatal(err)
		}
		select {
		case b := <-fast:
			if b == nil || !bytes.Equal(b.buf[:b.n], payload) {
				t.Fatalf("bad block %d", i)
			}
			b.release()
		case <-time.After(time.Second):
			t.Fatal("fast viewer stalled")
		}
	}
	pool.Lock()
	defer pool.Unlock()
	if _, ok := h.viewers[slow]; ok || len(h.viewers) != 1 {
		t.Fatal("expected only the fast viewer")
	}
	for i := 0; i < cap(slow); i++ {
		b := <-slow
		if b == nil || b.buf[0] != byte(i) {
			t.Fatalf("reused queued block %d", i)
		}
		b.release()
	}
	if _, open := <-slow; open {
		t.Fatal("slow viewer queue left open")
	}
}

func TestSharedRTPHTTP(t *testing.T) {
	testRTPHTTP(t, &streams{period: 25 * time.Millisecond, adaptive: true, active: make(map[streamKey]*stream)})
}

// A prejoined socket must keep receiving with no viewers. Registering a
// viewer must split the cached and live portions at exactly one boundary.
func TestPrejoinHandoff(t *testing.T) {
	iface, err := net.InterfaceByName("lo")
	if err != nil {
		t.Skip("loopback required")
	}
	local := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	probe, err := net.ListenUDP("udp4", local)
	if err != nil {
		t.Fatal(err)
	}
	key := streamKey{addr: netip.AddrPortFrom(netip.MustParseAddr("239.255.42.114"), probe.LocalAddr().(*net.UDPAddr).AddrPort().Port()), rtp: true}
	probe.Close()
	pool := &streams{period: 10 * time.Millisecond, active: make(map[streamKey]*stream), favorites: map[streamKey]bool{key: true}, prebuffer: time.Second}
	s := relay{source: &renewals{iface: iface}, idle: 2 * time.Second, shared: pool}
	pool.Lock()
	h, err := s.openShared(key)
	pool.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { pool.Lock(); defer pool.Unlock(); pool.stop(key, h) }()
	sender, err := net.DialUDP("udp4", local, net.UDPAddrFromAddrPort(key.addr))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	send := func(seq byte) []byte {
		ts := testTS()
		ts[3] = seq
		if _, err := sender.Write(append([]byte{0x80, 33, 0, seq, 0, 0, 0, 0, 0, 0, 0, 1}, ts...)); err != nil {
			t.Fatal(err)
		}
		return ts
	}
	first := send(1)
	until := time.Now().Add(time.Second)
	for {
		pool.Lock()
		ready := len(h.recent) > 0
		pool.Unlock()
		if ready {
			break
		}
		if time.Now().After(until) {
			t.Fatal("prejoin did not collect data")
		}
		time.Sleep(time.Millisecond)
	}
	same, ch, err := s.subscribe(key)
	if err != nil || same != h || len(ch) != 1 || cap(ch) != 9 {
		t.Fatalf("bad subscription, %d cached: %v", len(ch), err)
	}
	initial := <-ch
	if !bytes.Equal(initial.buf[:initial.n], first) {
		t.Fatal("wrong cached payload")
	}
	initial.release()
	second := send(2)
	select {
	case b := <-ch:
		if b == nil || !bytes.Equal(b.buf[:b.n], second) {
			t.Fatal("live handoff lost or duplicated data")
		}
		b.release()
	case <-time.After(time.Second):
		t.Fatal("missing live block")
	}
	pool.unsubscribe(key, h, ch)
	pool.Lock()
	defer pool.Unlock()
	if pool.active[key] != h || len(h.viewers) != 0 {
		t.Fatal("favorite not retained independently of viewers")
	}
}

package main

import (
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestRenewalInterval(t *testing.T) {
	for value, want := range map[string]time.Duration{"0": 0, "120": 2 * time.Minute, "2m": 2 * time.Minute, "1s": time.Second} {
		if got, err := parseRenewal(value); err != nil || got != want {
			t.Errorf("%q got %v, %v", value, got, err)
		}
	}
	for _, value := range []string{"-1", "-2s", "1ms", "bad", "99999999999999999"} {
		if _, err := parseRenewal(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestRenewalRestoresMemberships(t *testing.T) {
	iface, err := net.InterfaceByName("lo")
	if err != nil {
		t.Fatal(err)
	}
	r := &renewals{iface: iface, interval: 100 * time.Millisecond}
	addr := netip.MustParseAddrPort("239.255.42.101:0")
	first, closeFirst, err := r.listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFirst()
	second, closeSecond, err := r.listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSecond()

	// Simulate lost subscriptions on two ports. Neither socket can receive
	// the multicast probe until the timer has restored its membership.
	r.mu.Lock()
	sub := r.groups[addr.Addr()]
	if sub == nil || len(sub.sockets) != 2 {
		r.mu.Unlock()
		t.Fatal("expected one subscription with two sockets")
	}
	for _, c := range []*net.UDPConn{first, second} {
		if err := membership(c, iface, addr.Addr(), false); err != nil {
			r.mu.Unlock()
			t.Fatal(err)
		}
	}
	r.mu.Unlock()
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	for _, c := range []*net.UDPConn{first, second} {
		dst := &net.UDPAddr{IP: addr.Addr().AsSlice(), Port: c.LocalAddr().(*net.UDPAddr).Port}
		until := time.Now().Add(3 * time.Second)
		for {
			if _, err := sender.WriteToUDP([]byte("ping"), dst); err != nil {
				t.Fatal(err)
			}
			if err := c.SetReadDeadline(time.Now().Add(25 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 8)
			n, err := c.Read(buf)
			if err == nil && string(buf[:n]) == "ping" {
				break
			}
			if time.Now().After(until) {
				t.Fatalf("membership not restored: %v", err)
			}
		}
	}
	closeFirst()
	closeSecond()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.groups) != 0 {
		t.Fatal("subscription retained after last viewer disconnected")
	}
}

func TestHTTPAcrossRenewals(t *testing.T) {
	testStream(t, 100*time.Millisecond, nil)
}

func TestRenewalRejoinFailureDetachesSocket(t *testing.T) {
	iface, err := net.InterfaceByName("lo")
	if err != nil {
		t.Fatal(err)
	}
	r := &renewals{iface: iface, interval: time.Hour}
	addr := netip.MustParseAddrPort("239.255.42.102:0")
	first, closeFirst, err := r.listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	oldSub := r.groups[addr.Addr()]
	r.mu.Unlock()
	if oldSub == nil || len(oldSub.sockets) != 1 {
		closeFirst()
		t.Fatal("expected one subscription with one socket")
	}

	// Close the socket directly so refresh fails to rejoin it before release runs.
	if err := first.Close(); err != nil {
		closeFirst()
		t.Fatal(err)
	}
	r.refresh(addr.Addr(), oldSub)

	r.mu.Lock()
	if len(oldSub.sockets) != 0 {
		r.mu.Unlock()
		closeFirst()
		t.Fatalf("expected failed socket to be detached, got %d remaining", len(oldSub.sockets))
	}
	if _, ok := r.groups[addr.Addr()]; ok {
		r.mu.Unlock()
		closeFirst()
		t.Fatal("expected empty subscription to be removed after rejoin failure")
	}
	r.mu.Unlock()

	// A delayed release from the old socket must not drop a replacement subscription.
	second, closeSecond, err := r.listen(addr)
	if err != nil {
		closeFirst()
		t.Fatal(err)
	}
	defer closeSecond()
	closeFirst()

	r.mu.Lock()
	newSub := r.groups[addr.Addr()]
	r.mu.Unlock()
	if newSub == nil || newSub == oldSub {
		t.Fatal("delayed release removed replacement subscription")
	}
	if _, ok := newSub.sockets[second]; !ok || len(newSub.sockets) != 1 {
		t.Fatalf("unexpected replacement sockets: %d", len(newSub.sockets))
	}
}

package main

import (
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestMulticastDestinationIsolation(t *testing.T) {
	iface, err := net.InterfaceByName("lo")
	if err != nil {
		t.Fatal(err)
	}
	r := &renewals{iface: iface}
	listen := func(group string, port uint16) *net.UDPConn {
		t.Helper()
		c, closeStream, err := r.listen(netip.AddrPortFrom(netip.MustParseAddr(group), port))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(closeStream)
		return c
	}
	const first = "239.255.42.102"
	const second = "239.255.42.103"
	a := listen(first, 0)
	port := a.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	b := listen(second, port)
	anotherA := listen(first, port)
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	// Put unicast first so a wildcard listener exposes it before valid data.
	for _, dst := range []string{"127.0.0.1", second, first} {
		addr := netip.AddrPortFrom(netip.MustParseAddr(dst), port)
		if _, err := sender.WriteToUDPAddrPort([]byte(dst), addr); err != nil {
			t.Fatal(err)
		}
	}
	for c, want := range map[*net.UDPConn]string{a: first, b: second, anotherA: first} {
		if err := c.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var buf [64]byte
		n, err := c.Read(buf[:])
		if err != nil {
			t.Fatal(err)
		}
		if got := string(buf[:n]); got != want {
			t.Errorf("listener for %s received data sent to %s", want, got)
		}
	}
}

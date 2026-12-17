//go:build !linux

package main

import (
	"errors"
	"net"
	"net/netip"
)

// Use the platform's native multicast delivery policy.
func listenGroup(iface *net.Interface, addr netip.AddrPort) (*net.UDPConn, error) {
	return net.ListenMulticastUDP("udp4", iface, net.UDPAddrFromAddrPort(addr))
}

func membership(*net.UDPConn, *net.Interface, netip.Addr, bool) error {
	return errors.New("multicast renewal requires Linux")
}

//go:build !linux

package main

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"time"
)

// Use the platform's native multicast delivery policy.
func listenGroup(iface *net.Interface, addr netip.AddrPort, _ bool) (multicastSocket, error) {
	return net.ListenMulticastUDP("udp4", iface, net.UDPAddrFromAddrPort(addr))
}

func membership(multicastSocket, *net.Interface, netip.Addr, bool) error {
	return errors.New("multicast renewal requires Linux")
}

func drain(multicastSocket, []byte, *decoder) (int, error) {
	return 0, errors.New("shared batch mode requires Linux")
}

func openTimer() *os.File                   { return nil }
func armTimer(*os.File, time.Duration) bool { return false }

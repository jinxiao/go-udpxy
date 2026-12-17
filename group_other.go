//go:build !linux

package main

import (
	"errors"
	"net"
	"net/netip"
)

// Use the platform's native multicast delivery policy.
func isolateGroup(*net.UDPConn) error { return nil }

func membership(*net.UDPConn, *net.Interface, netip.Addr, bool) error {
	return errors.New("multicast renewal requires Linux")
}

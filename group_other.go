//go:build !linux

package main

import "net"

// Use the platform's native multicast delivery policy.
func isolateGroup(*net.UDPConn) error { return nil }

package main

import (
	"net"
	"syscall"
)

// Linux otherwise delivers traffic for other groups sharing this port.
func isolateGroup(c *net.UDPConn) error {
	const ipMulticastAll = 49 // IP_MULTICAST_ALL in linux/in.h
	raw, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		sockErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, ipMulticastAll, 0)
	}); err != nil {
		return err
	}
	return sockErr
}

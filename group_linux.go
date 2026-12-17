package main

import (
	"net"
	"net/netip"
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

func membership(c *net.UDPConn, iface *net.Interface, group netip.Addr, join bool) error {
	req := syscall.IPMreqn{Multiaddr: group.As4()}
	if iface != nil {
		req.Ifindex = int32(iface.Index)
	}
	opt := syscall.IP_DROP_MEMBERSHIP
	if join {
		opt = syscall.IP_ADD_MEMBERSHIP
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		sockErr = syscall.SetsockoptIPMreqn(int(fd), syscall.IPPROTO_IP, opt, &req)
	}); err != nil {
		return err
	}
	if join && sockErr == syscall.EADDRINUSE {
		return nil
	}
	return sockErr
}

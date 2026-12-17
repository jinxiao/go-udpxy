package main

import (
	"net"
	"net/netip"
	"os"
	"syscall"
)

// net.ListenMulticastUDP binds to 0.0.0.0 and also accepts unicast.
// Bind to the group itself so Linux filters the destination before queuing.
func listenGroup(iface *net.Interface, addr netip.AddrPort) (*net.UDPConn, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, syscall.IPPROTO_UDP)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "multicast")
	defer file.Close()
	// Allow multiple viewers of the same channel.
	if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		return nil, err
	}
	// Enforce membership on this socket and interface, including during renewal.
	const ipMulticastAll = 49 // IP_MULTICAST_ALL in linux/in.h
	if err := syscall.SetsockoptInt(fd, syscall.IPPROTO_IP, ipMulticastAll, 0); err != nil {
		return nil, err
	}
	local := &syscall.SockaddrInet4{Addr: addr.Addr().As4(), Port: int(addr.Port())}
	if err := syscall.Bind(fd, local); err != nil {
		return nil, err
	}

	// FilePacketConn duplicates the descriptor for the Go network poller.
	packet, err := net.FilePacketConn(file)
	if err != nil {
		return nil, err
	}
	c := packet.(*net.UDPConn)
	if err := membership(c, iface, addr.Addr(), true); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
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

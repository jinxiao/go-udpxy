package main

import (
	"net"
	"net/netip"
	"os"
	"syscall"
)

// net.ListenMulticastUDP binds to 0.0.0.0 and also accepts unicast.
// Bind to the group itself so Linux filters the destination before queuing.
func listenGroup(iface *net.Interface, addr netip.AddrPort, batch bool) (multicastSocket, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, syscall.IPPROTO_UDP)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "multicast")
	keep := false
	defer func() {
		if !keep {
			file.Close()
		}
	}()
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

	if batch {
		if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF, 2<<20); err != nil {
			return nil, err
		}
	}
	if err := membership(file, iface, addr.Addr(), true); err != nil {
		return nil, err
	}
	if batch {
		// Wrap the blocking descriptor before switching to nonblocking mode.
		// Only the batch timer needs to wake the reader, not Go's network poller.
		if err := syscall.SetNonblock(fd, true); err != nil {
			return nil, err
		}
		keep = true
		return &batchSocket{File: file}, nil
	}
	packet, err := net.FilePacketConn(file)
	if err != nil {
		return nil, err
	}
	c := packet.(*net.UDPConn)
	return c, nil
}

func membership(c multicastSocket, iface *net.Interface, group netip.Addr, join bool) error {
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

const (
	datagramSize = 1 << 16
	drainLimit   = 1024 // Bound work even for empty packets.
)

// Only the channel pump reads from this socket.
type batchSocket struct {
	*os.File
	receiver
}

func drain(c multicastSocket, buf []byte, dec *decoder) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var total int
	var readErr error
	err = raw.Control(func(fd uintptr) {
		total, readErr = c.(*batchSocket).read(fd, buf, dec)
	})
	if err != nil {
		return 0, err
	}
	return total, readErr
}

func readSingle(fd uintptr, buf []byte, dec *decoder) (int, error) {
	total := 0
	for i := 0; i < drainLimit && len(buf)-total >= datagramSize; i++ {
		n, err := syscall.Read(int(fd), buf[total:])
		switch err {
		case nil:
			payload := dec.payload(buf[total : total+n])
			if len(payload) != n {
				copy(buf[total:], payload)
			}
			total += len(payload)
		case syscall.EAGAIN:
			return total, nil
		case syscall.EINTR:
			continue
		default:
			return total, err
		}
	}
	return total, nil
}

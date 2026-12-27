package main

import (
	"sync"
	"syscall"
	"unsafe"
)

// Linux amd64 struct mmsghdr. The trailing length has four bytes of
// implicit alignment padding before the next message.
type mmsg struct {
	header syscall.Msghdr
	size   uint32
}

const batchWidth = 16

// A 64 KiB stride maps all 16 packet prefixes to the same L1 cache sets.
// Stagger slots by four cache lines so their starts span a 4 KiB page.
// The iovec still exposes exactly datagramSize bytes to the kernel.
const slotStride = datagramSize + 256

type messages struct {
	headers [batchWidth]mmsg
	vectors [batchWidth]syscall.Iovec
	data    [batchWidth][slotStride]byte
}

// Reuse full-sized slots across channels without reserving 1 MiB per stream.
var messagePool = sync.Pool{New: func() any {
	m := new(messages)
	for i := range m.headers {
		m.vectors[i] = syscall.Iovec{Base: &m.data[i][0], Len: datagramSize}
		m.headers[i].header = syscall.Msghdr{Iov: &m.vectors[i], Iovlen: 1}
	}
	return m
}}

func recvmmsg(fd uintptr, m *messages) (int, syscall.Errno) {
	n, _, errno := syscall.Syscall6(syscall.SYS_RECVMMSG, fd, uintptr(unsafe.Pointer(&m.headers[0])), batchWidth, syscall.MSG_DONTWAIT, 0, 0)
	return int(n), errno
}

type receiver struct {
	single      bool
	pending     *messages
	next, count int
}

func (r *receiver) read(fd uintptr, buf []byte, dec *decoder) (int, error) {
	return r.receive(fd, buf, dec, recvmmsg)
}

func (r *receiver) receive(fd uintptr, buf []byte, dec *decoder, recv func(uintptr, *messages) (int, syscall.Errno)) (int, error) {
	if r.single {
		return readSingle(fd, buf, dec)
	}
	m := r.pending
	if m == nil {
		m = messagePool.Get().(*messages)
	}
	r.pending = nil
	defer func() {
		if r.pending == nil {
			messagePool.Put(m)
		}
	}()
	total := 0
	for i := 0; i < drainLimit/batchWidth; i++ {
		if r.next == r.count {
			n, err := recv(fd, m)
			switch err {
			case syscall.EAGAIN:
				return total, nil
			case syscall.EINTR:
				continue
			case syscall.ENOSYS, syscall.EPERM, syscall.EACCES:
				// Older kernels or sandbox rules can disable recvmmsg.
				r.single = true
				extra, e := readSingle(fd, buf[total:], dec)
				return total + extra, e
			case 0:
				if n == 0 {
					return total, nil
				}
				r.next, r.count = 0, n
			default:
				return total, err
			}
		}
		for r.next < r.count {
			size := int(m.headers[r.next].size)
			if size > len(buf)-total {
				// Keep unread slots when one syscall spans two output blocks.
				r.pending = m
				return total, nil
			}
			total += copy(buf[total:], dec.payload(m.data[r.next][:size]))
			r.next++
		}
		// A short nonblocking vector normally means the kernel already
		// reached EAGAIN. Avoid another syscall just to confirm it.
		if r.count < batchWidth {
			return total, nil
		}
	}
	return total, nil
}

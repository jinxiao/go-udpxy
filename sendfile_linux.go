package main

import (
	"io"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// Copy once into a new anonymous file, never modify pages handed to TCP.
// Closing the file after the last writer leaves in-flight pages kernel-owned.
func stageBlock(data []byte) *os.File {
	fd, err := unix.MemfdCreate("go-udpxy", unix.MFD_CLOEXEC)
	if err != nil {
		return nil
	}
	f := os.NewFile(uintptr(fd), "multicast block")
	if _, err = f.Write(data); err != nil {
		f.Close()
		return nil
	}
	return f
}

// Each viewer advances its own offset while the block reference keeps the
// shared memfd open. Never fall back after transmitting part of the block.
func (b *block) sendTo(raw syscall.RawConn) (bool, error) {
	file := int(b.file.Fd())
	var offset int64
	var sendErr error
	err := raw.Write(func(fd uintptr) bool {
		for offset < int64(b.n) {
			n, err := unix.Sendfile(int(fd), file, &offset, b.n-int(offset))
			switch err {
			case unix.EINTR:
				continue
			case unix.EAGAIN:
				return false // netpoll waits using the HTTP write deadline
			case nil:
				if n > 0 {
					continue
				}
				sendErr = io.ErrUnexpectedEOF
			default:
				sendErr = err
			}
			return true
		}
		return true
	})
	if err != nil {
		return true, err
	}
	if offset == 0 {
		switch sendErr {
		case unix.ENOSYS, unix.EINVAL, unix.EOPNOTSUPP, unix.EPERM, unix.EXDEV:
			return false, nil
		}
	}
	return true, sendErr
}

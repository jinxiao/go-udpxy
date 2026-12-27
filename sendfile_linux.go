package main

import (
	"io"
	"syscall"

	"golang.org/x/sys/unix"
)

// Each block owns one fresh memfd until the final reference is released.
// Never recycle pages while TCP may still hold them. The descriptor may be
// zero and needs neither a poller nor a Go file finalizer.
func stageBlock(data []byte) stagedFile {
	fd, err := unix.MemfdCreate("go-udpxy", unix.MFD_CLOEXEC)
	if err != nil {
		return stagedFile{}
	}
	for {
		n, err := unix.Write(fd, data)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n != len(data) {
			unix.Close(fd)
			return stagedFile{}
		}
		return stagedFile{fd: fd, valid: true}
	}
}

func (f *stagedFile) close() {
	if f.valid {
		unix.Close(f.fd)
		*f = stagedFile{}
	}
}

// One synchronous RawConn callback per viewer. The writer goroutine owns
// this state, avoiding a new escaping closure and offset on every block.
type fileSender struct {
	raw    syscall.RawConn
	write  func(uintptr) bool
	file   int
	size   int
	offset int64
	err    error
}

func newFileSender(raw syscall.RawConn) *fileSender {
	if raw == nil {
		return nil
	}
	s := &fileSender{raw: raw}
	s.write = s.transfer
	return s
}

func (s *fileSender) transfer(fd uintptr) bool {
	for s.offset < int64(s.size) {
		n, err := unix.Sendfile(int(fd), s.file, &s.offset, s.size-int(s.offset))
		switch err {
		case unix.EINTR:
			continue
		case unix.EAGAIN:
			return false // netpoll waits using the HTTP write deadline
		case nil:
			if n > 0 {
				continue
			}
			s.err = io.ErrUnexpectedEOF
		default:
			s.err = err
		}
		return true
	}
	return true
}

// Never fall back after transmitting part of the block.
func (b *block) sendTo(s *fileSender) (bool, error) {
	s.file, s.size, s.offset, s.err = b.file.fd, b.n, 0, nil
	if err := s.raw.Write(s.write); err != nil {
		return true, err
	}
	if s.offset == 0 {
		switch s.err {
		case unix.ENOSYS, unix.EINVAL, unix.EOPNOTSUPP, unix.EPERM, unix.EXDEV:
			return false, nil
		}
	}
	return true, s.err
}

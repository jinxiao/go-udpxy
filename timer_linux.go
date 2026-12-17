package main

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// A periodic descriptor lets netpoll sleep until the actual batch boundary.
// Keep it nonblocking so Close can interrupt a pending Read.
func openTimer() *os.File {
	fd, err := unix.TimerfdCreate(unix.CLOCK_MONOTONIC, unix.TFD_NONBLOCK|unix.TFD_CLOEXEC)
	if err != nil {
		return nil
	}
	return os.NewFile(uintptr(fd), "batch timer")
}

func armTimer(f *os.File, period time.Duration) bool {
	raw, err := f.SyscallConn()
	if err != nil {
		return false
	}
	interval := unix.NsecToTimespec(int64(period))
	spec := unix.ItimerSpec{Interval: interval, Value: interval}
	var setErr error
	err = raw.Control(func(fd uintptr) { setErr = unix.TimerfdSettime(int(fd), 0, &spec, nil) })
	return err == nil && setErr == nil
}

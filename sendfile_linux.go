package main

import (
	"os"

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

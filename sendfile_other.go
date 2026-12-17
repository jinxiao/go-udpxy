//go:build !linux

package main

import (
	"os"
	"syscall"
)

func stageBlock([]byte) *os.File { return nil }

func (*block) sendTo(syscall.RawConn) (bool, error) { return false, nil }

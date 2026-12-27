//go:build !linux

package main

import "syscall"

func stageBlock([]byte) stagedFile { return stagedFile{} }
func (*stagedFile) close()         {}

type fileSender struct{}

func newFileSender(syscall.RawConn) *fileSender { return nil }
func (*block) sendTo(*fileSender) (bool, error) { return false, nil }

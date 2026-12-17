//go:build !linux

package main

import "os"

func stageBlock([]byte) *os.File { return nil }

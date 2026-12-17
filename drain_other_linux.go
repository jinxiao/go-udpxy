//go:build !amd64

package main

type receiver struct{}

func (*receiver) read(fd uintptr, buf []byte, dec *decoder) (int, error) {
	return readSingle(fd, buf, dec)
}

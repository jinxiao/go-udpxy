package main

import (
	"bytes"
	"net"
	"syscall"
	"testing"
)

func TestReceiveBatches(t *testing.T) {
	for _, denial := range []syscall.Errno{0, syscall.ENOSYS, syscall.EPERM, syscall.EACCES} {
		t.Run(denial.Error(), func(t *testing.T) {
			local := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
			c, err := net.ListenUDP("udp4", local)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			raw, err := c.SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			sender, err := net.DialUDP("udp4", local, c.LocalAddr().(*net.UDPAddr))
			if err != nil {
				t.Fatal(err)
			}
			defer sender.Close()
			var want, got []byte
			// Cross a message batch, then a destination block. The maximum-size
			// datagram and its successor must both survive the block boundary.
			for i := 0; i < batchWidth+4; i++ {
				size := 1316
				switch i {
				case 1, batchWidth:
					size = 0
				case 2:
					size = 188
				case batchWidth + 2:
					size = 65507
				}
				payload := bytes.Repeat([]byte{byte(i + 1)}, size)
				if i == batchWidth+3 {
					payload = testTS()
					want = append(want, payload...)
					payload = append([]byte{0x80, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}, payload...)
				} else {
					want = append(want, payload...)
				}
				if _, err := sender.Write(payload); err != nil {
					t.Fatal(err)
				}
			}
			var dec decoder
			calls := 0
			receive := func(fd uintptr, m *messages) (int, syscall.Errno) {
				calls++
				if denial != 0 {
					return 0, denial
				}
				return recvmmsg(fd, m)
			}
			var r receiver
			buf := make([]byte, datagramSize)
			for i := 0; i < batchWidth+5; i++ {
				var n int
				var readErr error
				if err := raw.Control(func(fd uintptr) { n, readErr = r.receive(fd, buf, &dec, receive) }); err != nil {
					t.Fatal(err)
				}
				if readErr != nil {
					t.Fatal(readErr)
				}
				if n == 0 {
					break
				}
				got = append(got, buf[:n]...)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("wrong packet data, got %d bytes, want %d", len(got), len(want))
			}
			if denial != 0 && calls != 1 {
				t.Fatalf("denied syscall attempted %d times", calls)
			}
			if denial == 0 && calls > 5 {
				t.Fatalf("expected batched receives, got %d calls", calls)
			}
		})
	}
}

// A short nonblocking recvmmsg already attempted to fill the entire vector.
// Preserve a packet left for a new output block without probing an empty socket.
func TestShortReceiveBatch(t *testing.T) {
	var r receiver
	var dec decoder
	calls := 0
	receive := func(_ uintptr, m *messages) (int, syscall.Errno) {
		calls++
		if calls > 1 {
			return 0, syscall.EAGAIN
		}
		for i := range 2 {
			m.headers[i].size = 1316
			for j := range 1316 {
				m.data[i][j] = byte(i + 1)
			}
		}
		return 2, 0
	}
	for i := range 2 {
		var out [1316]byte
		n, err := r.receive(0, out[:], &dec, receive)
		if err != nil || n != len(out) || !bytes.Equal(out[:], bytes.Repeat([]byte{byte(i + 1)}, len(out))) {
			t.Fatalf("block %d: n=%d err=%v", i, n, err)
		}
	}
	if calls != 1 {
		t.Fatalf("short read made %d calls", calls)
	}
}

// Isolate packet layout from kernel and socket scheduling. Mimic a full
// vector of RTP datagrams being filled, decoded and copied into a block.
func BenchmarkReceiveLayout(b *testing.B) {
	for _, layout := range []struct {
		name   string
		stride int
	}{{"aligned", datagramSize}, {"staggered", slotStride}} {
		b.Run(layout.name, func(b *testing.B) {
			var dec decoder
			src := make([]byte, 12+7*188)
			src[0], src[1] = 0x80, 33
			for i := 12; i < len(src); i += 188 {
				src[i] = 0x47
			}
			buf := make([]byte, batchWidth*layout.stride)
			out := make([]byte, blockSize)
			offset := 0
			b.SetBytes(batchWidth * 1316)
			for b.Loop() {
				for i := range batchWidth {
					copy(buf[i*layout.stride:], src)
				}
				if offset+batchWidth*1316 > len(out) {
					offset = 0
				}
				for i := range batchWidth {
					start := i * layout.stride
					offset += copy(out[offset:], dec.payload(buf[start:start+len(src)]))
				}
			}
			if offset == 0 || out[offset-188] != 0x47 {
				b.Fatal("missing TS payload")
			}
		})
	}
}

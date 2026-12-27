package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSendfileReaders(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 8192)
	b := &block{n: len(data), file: stageBlock(data)}
	if !b.file.valid {
		t.Skip("memfd unavailable")
	}
	f := b.file
	var original unix.Stat_t
	if err := unix.Fstat(f.fd, &original); err != nil {
		t.Fatal(err)
	}
	copy(b.buf[:], data)
	const readers = 8
	b.refs.Store(readers)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer b.release()
		w.Header().Set("Transfer-Encoding", "identity")
		w.Header().Set("Content-Type", "application/octet-stream")
		raw := streamSocket(w, r)
		if raw == nil {
			t.Error("missing TCP connection")
			return
		}
		if err := b.writeTo(w, http.NewResponseController(w), raw); err != nil {
			t.Error(err)
		}
	}))
	srv.Config.ConnContext = withTCP
	srv.Start()
	var wg sync.WaitGroup
	for range readers {
		wg.Go(func() {
			resp, err := srv.Client().Get(srv.URL)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || !bytes.Equal(body, data) {
				t.Errorf("corrupt response (%d bytes): %v", len(body), err)
			}
		})
	}
	wg.Wait()
	srv.Close()
	// A concurrent HTTP client may have reused the descriptor number.
	var current unix.Stat_t
	if err := unix.Fstat(f.fd, &current); err != unix.EBADF && (err != nil || current.Dev == original.Dev && current.Ino == original.Ino) {
		t.Fatal("anonymous file retained after last reader")
	}
}

func TestNoSendfile(t *testing.T) {
	b := &block{n: 3}
	copy(b.buf[:], "abc")
	w := httptest.NewRecorder()
	if err := b.writeTo(w, http.NewResponseController(w), nil); err != nil || w.Body.String() != "abc" {
		t.Fatalf("fallback: %v, %q", err, w.Body.String())
	}
}

func TestUnsubscribeReleasesQueuedFiles(t *testing.T) {
	addr := streamKey{addr: netip.MustParseAddrPort("239.255.42.61:4567")}
	for _, evicted := range []bool{false, true} {
		ch := make(chan *block, 1)
		h := &stream{viewers: map[chan *block]struct{}{ch: {}, make(chan *block): {}}}
		p := &streams{active: map[streamKey]*stream{addr: h}}
		f := stageBlock([]byte("pending"))
		if !f.valid {
			t.Skip("memfd unavailable")
		}
		b := &block{file: f}
		b.refs.Store(1)
		ch <- b
		if evicted {
			delete(h.viewers, ch)
			close(ch)
		}
		p.unsubscribe(addr, h, ch)
		if err := unix.Fstat(f.fd, &unix.Stat_t{}); err != unix.EBADF {
			t.Fatal("queued file leaked")
		}
		if len(h.viewers) != 1 || p.active[addr] != h {
			t.Fatal("unrelated viewer interrupted")
		}
	}
}

// A truncated source sends its prefix exactly once. Buffered fallback here
// would corrupt the stream by duplicating bytes already sent to TCP.
func TestSendfileShortSource(t *testing.T) {
	b := &block{n: 6, file: stageBlock([]byte("abc"))}
	if !b.file.valid {
		t.Skip("memfd unavailable")
	}
	defer b.file.close()
	copy(b.buf[:], "abcdef")
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Transfer-Encoding", "identity")
		w.Header().Set("Content-Type", "application/octet-stream")
		raw := streamSocket(w, r)
		if err := b.writeTo(w, http.NewResponseController(w), raw); err != io.ErrUnexpectedEOF {
			t.Errorf("expected short source error, got %v", err)
		}
	}))
	srv.Config.ConnContext = withTCP
	srv.Start()
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || string(data) != "abc" {
		t.Fatalf("unexpected response %q, %v", data, err)
	}
}

// A stalled reader must not hold a block indefinitely after EAGAIN.
func TestSendfileWriteDeadline(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	conn, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetWriteBuffer(4096); err != nil {
		t.Fatal(err)
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	b := &block{n: blockSize}
	b.file = stageBlock(b.buf[:])
	if !b.file.valid {
		t.Skip("memfd unavailable")
	}
	defer b.file.close()
	if err := conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	sender := newFileSender(raw)
	for {
		handled, err := b.sendTo(sender)
		if !handled {
			t.Fatal("unexpected fallback")
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestSendfileConsecutiveBlocks(t *testing.T) {
	dst, err := os.CreateTemp(t.TempDir(), "sendfile")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	raw, err := dst.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	sender := newFileSender(raw)
	var want []byte
	b := new(block)
	for _, part := range []string{"first", "other block", "end"} {
		want = append(want, part...)
		b.file = stageBlock([]byte(part))
		if !b.file.valid {
			t.Skip("memfd unavailable")
		}
		b.n = len(part)
		handled, err := b.sendTo(sender)
		b.file.close()
		if !handled {
			t.Skip("sendfile to file unavailable")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dst.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(dst)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("received %q: %v", got, err)
	}
}

func BenchmarkStageBlock(b *testing.B) {
	buf := make([]byte, 96<<10)
	b.ReportAllocs()
	for b.Loop() {
		f := stageBlock(buf)
		if !f.valid {
			b.Skip("memfd unavailable")
		}
		f.close()
	}
}

func BenchmarkSendfileBlock(b *testing.B) {
	dst, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer dst.Close()
	raw, err := dst.SyscallConn()
	if err != nil {
		b.Fatal(err)
	}
	sender := newFileSender(raw)
	chunk := &block{n: 96 << 10}
	chunk.file = stageBlock(chunk.buf[:chunk.n])
	if !chunk.file.valid {
		b.Skip("memfd unavailable")
	}
	defer chunk.file.close()
	b.ReportAllocs()
	for b.Loop() {
		handled, err := chunk.sendTo(sender)
		if err != nil {
			b.Fatal(err)
		}
		if !handled {
			b.Skip("sendfile unsupported")
		}
	}
}

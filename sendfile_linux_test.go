package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
)

func TestSendfileReaders(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 8192)
	b := &block{n: len(data), file: stageBlock(data)}
	if b.file == nil {
		t.Skip("memfd unavailable")
	}
	f := b.file
	copy(b.buf[:], data)
	const readers = 8
	b.refs.Store(readers)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer b.release()
		w.Header().Set("Transfer-Encoding", "identity")
		w.Header().Set("Content-Type", "application/octet-stream")
		if err := b.writeTo(w, true); err != nil {
			t.Error(err)
		}
	}))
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
	if _, err := f.Stat(); err == nil {
		t.Fatal("anonymous file retained after last reader")
	}
}

func TestNoSendfile(t *testing.T) {
	b := &block{n: 3}
	copy(b.buf[:], "abc")
	w := httptest.NewRecorder()
	if err := b.writeTo(w, true); err != nil || w.Body.String() != "abc" {
		t.Fatalf("fallback: %v, %q", err, w.Body.String())
	}
}

func TestUnsubscribeReleasesQueuedFiles(t *testing.T) {
	addr := netip.MustParseAddrPort("239.255.42.61:4567")
	for _, evicted := range []bool{false, true} {
		ch := make(chan *block, 1)
		h := &stream{viewers: map[chan *block]struct{}{ch: {}, make(chan *block): {}}}
		p := &streams{active: map[netip.AddrPort]*stream{addr: h}}
		f := stageBlock([]byte("pending"))
		if f == nil {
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
		if _, err := f.Stat(); err == nil {
			t.Fatal("queued file leaked")
		}
		if len(h.viewers) != 1 || p.active[addr] != h {
			t.Fatal("unrelated viewer interrupted")
		}
	}
}

package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// A registry belongs to one receiving interface. Each route, address and port
// has a single reader, independent of the number of HTTP clients.
type streams struct {
	sendfile bool

	sync.Mutex
	period   time.Duration
	adaptive bool
	active   map[streamKey]*stream
}

const blockSize = 256 << 10

type stagedFile struct {
	fd    int
	valid bool
}

// A reader owns the block until publication. Each queued writer then
// owns a reference, including blocks it must release on cancellation.
type block struct {
	file stagedFile
	refs atomic.Int32
	n    int
	buf  [blockSize]byte
}

var blocks = sync.Pool{New: func() any { return new(block) }}

func (b *block) release() {
	if b.refs.Add(-1) == 0 {
		b.file.close()
		blocks.Put(b)
	}
}

type stream struct {
	conn        multicastSocket
	closeSocket func()
	done        chan struct{}
	timer       *os.File
	viewers     map[chan *block]struct{}
	failed      bool
}

func (s relay) subscribe(key streamKey) (*stream, chan *block, error) {
	pool := s.shared
	pool.Lock()
	defer pool.Unlock()
	h := pool.active[key]
	if h == nil {
		c, closeSocket, err := s.source.open(key.addr, true)
		if err != nil {
			return nil, nil, err
		}
		h = &stream{conn: c, closeSocket: closeSocket, done: make(chan struct{}), viewers: make(map[chan *block]struct{})}
		// A periodic descriptor avoids intermediate Go poll timeouts for
		// fixed and adaptive batches alike. A nil timer uses a Go ticker.
		h.timer = openTimer()
		pool.active[key] = h
		go s.pump(key, h)
	}
	ch := make(chan *block, 8)
	h.viewers[ch] = struct{}{}
	return h, ch, nil
}

// Called with the registry locked. A stale reader must not close a replacement.
func (p *streams) stop(key streamKey, h *stream) {
	if p.active[key] != h {
		return
	}
	delete(p.active, key)
	close(h.done)
	if h.timer != nil {
		h.timer.Close()
	}
	h.closeSocket()
	for ch := range h.viewers {
		delete(h.viewers, ch)
		close(ch)
	}
}

func (s relay) pump(key streamKey, h *stream) {
	p := s.shared
	dec := decoder{explicit: key.rtp}
	defer dec.report(key.addr)
	period := p.period
	if p.adaptive {
		period = min(period, 10*time.Millisecond)
	}
	tick := batchClock{timer: h.timer}
	tick.reset(period)
	defer tick.stop()
	last := time.Now()
	sampled := last

	for {
		if !tick.wait(h.done, period) {
			return
		}
		total := 0
		for {
			b := blocks.Get().(*block)
			n, err := drain(h.conn, b.buf[:], &dec)
			if p.sendfile && n >= 32<<10 {
				b.file = stageBlock(b.buf[:n])
			}
			p.Lock()
			if p.active[key] != h {
				b.file.close()
				p.Unlock()
				return
			}
			if n > 0 {
				last = time.Now()
				// A full queue only evicts its own viewer.
				b.n = n
				b.refs.Store(int32(len(h.viewers)))
				for ch := range h.viewers {
					select {
					case ch <- b:
					default:
						b.release()
						delete(h.viewers, ch)
						close(ch)
					}
				}
			} else {
				blocks.Put(b)
			}
			if err != nil || len(h.viewers) == 0 || time.Since(last) >= s.idle {
				h.failed = err != nil
				p.stop(key, h)
				p.Unlock()
				return
			}
			p.Unlock()
			total += n
			if n < blockSize-65536 {
				break
			}
		}
		if p.adaptive {
			now := time.Now()
			next := batchInterval(period, p.period, now.Sub(sampled), total)
			sampled = now
			if next != period {
				period = next
				tick.reset(period)
			}
		}
	}
}

// Release queued file references even when the viewer cancels or is evicted.
func (p *streams) unsubscribe(key streamKey, h *stream, ch chan *block) {
	p.Lock()
	if _, ok := h.viewers[ch]; ok {
		delete(h.viewers, ch)
		close(ch)
	}
	if len(h.viewers) == 0 {
		p.stop(key, h)
	}
	p.Unlock()
	for b := range ch {
		b.release()
	}
}

func (s relay) serveShared(w http.ResponseWriter, r *http.Request, key streamKey) {
	h, ch, err := s.subscribe(key)
	if err != nil {
		http.Error(w, "Could not join multicast group", 502)
		return
	}
	defer s.shared.unsubscribe(key, h, ch)
	ctrl := http.NewResponseController(w)
	var raw *fileSender
	started := false
	for {
		select {
		case <-r.Context().Done():
			return
		case data, ok := <-ch:
			if !ok {
				if !started {
					if h.failed {
						http.Error(w, "Multicast receive failed", 502)
					} else {
						http.Error(w, "No multicast data received", 504)
					}
				}
				return
			}
			if !started {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Cache-Control", "no-store")
				if r.ProtoMajor == 1 {
					w.Header().Set("Transfer-Encoding", "identity")
				}
				raw = streamSocket(w, r)
				started = true
			}
			err := ctrl.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err == nil {
				err = data.writeTo(w, ctrl, raw)
			}
			data.release()
			if err != nil {
				return
			}
			if ctrl.Flush() != nil {
				return
			}
			if ctrl.SetWriteDeadline(time.Time{}) != nil {
				return
			}
		}
	}
}

type tcpKey struct{}

// Only the plain TCP server with sendfile enabled installs this hook.
func withTCP(ctx context.Context, conn net.Conn) context.Context {
	if tcp, ok := conn.(*net.TCPConn); ok {
		if raw, err := tcp.SyscallConn(); err == nil {
			return context.WithValue(ctx, tcpKey{}, raw)
		}
	}
	return ctx
}

// Raw writes require an unencoded, close-delimited HTTP/1 stream.
func streamSocket(w http.ResponseWriter, r *http.Request) *fileSender {
	h := w.Header()
	if r.Method != http.MethodGet || r.ProtoMajor != 1 || r.TLS != nil || h.Get("Transfer-Encoding") != "identity" || h.Get("Content-Length") != "" || h.Get("Content-Encoding") != "" {
		return nil
	}
	raw, _ := r.Context().Value(tcpKey{}).(syscall.RawConn)
	return newFileSender(raw)
}

func (b *block) writeTo(w http.ResponseWriter, ctrl *http.ResponseController, raw *fileSender) error {
	if raw != nil && b.file.valid {
		// Commit headers and flush any buffered body before bypassing net/http.
		if err := ctrl.Flush(); err != nil {
			return err
		}
		if handled, err := b.sendTo(raw); handled {
			return err
		}
	}
	_, err := w.Write(b.buf[:b.n])
	return err
}

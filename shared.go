package main

import (
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// A registry belongs to one receiving interface. Each address and port
// has a single reader, independent of the number of HTTP clients.
type streams struct {
	sync.Mutex
	period   time.Duration
	adaptive bool
	active   map[netip.AddrPort]*stream
}

const blockSize = 256 << 10

// A reader owns the block until publication. Afterwards each queued writer
// owns one reference. A canceled viewer can abandon its queue safely: those
// blocks will be garbage collected instead of being returned to the pool.
type block struct {
	refs atomic.Int32
	n    int
	buf  [blockSize]byte
}

var blocks = sync.Pool{New: func() any { return new(block) }}

func (b *block) release() {
	if b.refs.Add(-1) == 0 {
		blocks.Put(b)
	}
}

type stream struct {
	conn        multicastSocket
	closeSocket func()
	done        chan struct{}
	viewers     map[chan *block]struct{}
	failed      bool
}

func (s relay) subscribe(addr netip.AddrPort) (*stream, chan *block, error) {
	pool := s.shared
	pool.Lock()
	defer pool.Unlock()
	h := pool.active[addr]
	if h == nil {
		c, closeSocket, err := s.source.open(addr, true)
		if err != nil {
			return nil, nil, err
		}
		h = &stream{conn: c, closeSocket: closeSocket, done: make(chan struct{}), viewers: make(map[chan *block]struct{})}
		pool.active[addr] = h
		go s.pump(addr, h)
	}
	ch := make(chan *block, 8)
	h.viewers[ch] = struct{}{}
	return h, ch, nil
}

// Called with the registry locked. A stale reader must not close a replacement.
func (p *streams) stop(addr netip.AddrPort, h *stream) {
	if p.active[addr] != h {
		return
	}
	delete(p.active, addr)
	close(h.done)
	h.closeSocket()
	for ch := range h.viewers {
		close(ch)
	}
}

func (s relay) pump(addr netip.AddrPort, h *stream) {
	p := s.shared
	period := p.period
	if p.adaptive {
		period = min(period, 10*time.Millisecond)
	}
	tick := time.NewTicker(period)
	defer tick.Stop()
	last := time.Now()
	sampled := last

	for {
		select {
		case <-h.done:
			return
		case <-tick.C:
		}
		total := 0
		for {
			b := blocks.Get().(*block)
			n, err := drain(h.conn, b.buf[:])
			p.Lock()
			if p.active[addr] != h {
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
				p.stop(addr, h)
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
				tick.Reset(period)
			}
		}
	}
}

func (s relay) serveShared(w http.ResponseWriter, r *http.Request, addr netip.AddrPort) {
	h, ch, err := s.subscribe(addr)
	if err != nil {
		http.Error(w, "Could not join multicast group", 502)
		return
	}
	defer func() {
		p := s.shared
		p.Lock()
		defer p.Unlock()
		delete(h.viewers, ch)
		if len(h.viewers) == 0 {
			p.stop(addr, h)
		}
	}()
	ctrl := http.NewResponseController(w)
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
				started = true
			}
			err := ctrl.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err == nil {
				_, err = w.Write(data.buf[:data.n])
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

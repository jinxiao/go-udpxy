package main

import (
	"fmt"
	"log"
	"net/netip"
	"strings"
	"time"
)

func parseFavorite(value string) (streamKey, error) {
	scheme, target, ok := strings.Cut(value, "://")
	addr, err := netip.ParseAddrPort(strings.TrimPrefix(target, "@"))
	if !ok || (scheme != "rtp" && scheme != "udp") || err != nil || !addr.Addr().Is4() || !addr.Addr().IsMulticast() || addr.Port() == 0 {
		return streamKey{}, fmt.Errorf("expected rtp://group:port or udp://group:port, got %q", value)
	}
	return streamKey{addr: addr, rtp: scheme == "rtp"}, nil
}

// The existing pump owns the only socket, including during membership
// renewal. If an idle timeout or receive failure stops it, retry with backoff.
func (s relay) keepJoined(key streamKey) {
	for {
		s.shared.Lock()
		h, err := s.openShared(key)
		s.shared.Unlock()
		if err != nil {
			log.Printf("prejoin %s: %v", key.addr, err)
		} else {
			<-h.done
		}
		time.Sleep(2 * time.Second)
	}
}

// Bound retained blocks even for very short batch intervals. A gap resets
// history so a viewer cannot start on stale video after a source outage.
const maxHistory = 128
const staleAfter = 500 * time.Millisecond

type recentBlock struct {
	at   time.Time
	data *block
}

type history []recentBlock

func (h *history) drop() {
	(*h)[0].data.release()
	(*h)[0] = recentBlock{}
	*h = (*h)[1:]
}

func (h *history) clear() {
	for len(*h) > 0 {
		h.drop()
	}
}

func (h *history) expire(now time.Time, span time.Duration) {
	if n := len(*h); n > 0 && now.Sub((*h)[n-1].at) > staleAfter {
		h.clear()
	}
	for len(*h) > 0 && now.Sub((*h)[0].at) >= span {
		h.drop()
	}
}

// The pump supplies one reference for the history itself.
func (h *history) add(now time.Time, span time.Duration, b *block) {
	h.expire(now, span)
	if len(*h) == maxHistory {
		h.drop()
	}
	*h = append(*h, recentBlock{now, b})
}

const liveQueue = 8

// The registry lock makes the boundary between replay and live delivery
// atomic. Allow enough space to drain the burst over a link slower than
// loopback. Once caught up, the pump enforces the usual live queue limit.
func (h *history) subscribe(now time.Time, span time.Duration) chan *block {
	h.expire(now, span)
	ch := make(chan *block, len(*h)+liveQueue)
	for _, entry := range *h {
		entry.data.refs.Add(1)
		ch <- entry.data
	}
	return ch
}

package main

import (
	"testing"
	"time"
)

func TestFavoriteAddress(t *testing.T) {
	for _, good := range []string{"rtp://239.3.1.129:8008", "udp://@239.3.1.129:8008"} {
		k, err := parseFavorite(good)
		if err != nil || k.addr.String() != "239.3.1.129:8008" || k.rtp != (good[:3] == "rtp") {
			t.Errorf("unexpected favorite %v: %v", k, err)
		}
	}
	for _, bad := range []string{"rtp://127.0.0.1:1234", "rtp://239.0.0.1:0", "udp://[ff02::1]:5000", "http://239.0.0.1:5000", "rtp://bad"} {
		if _, err := parseFavorite(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestHistoryLimits(t *testing.T) {
	var h history
	now := time.Now()
	const span = time.Second
	b := new(block)
	// Simulate multiple references without allocating 32 MiB in this test.
	b.refs.Store(maxHistory + 1)
	for range maxHistory + 1 {
		h.add(now, span, b)
	}
	if len(h) != maxHistory || b.refs.Load() != maxHistory {
		t.Fatal("history limit not enforced")
	}
	snapshot := h.subscribe(now, span)
	if len(snapshot) != maxHistory || b.refs.Load() != 2*maxHistory {
		t.Fatal("snapshot does not own blocks")
	}
	if len(h.subscribe(now.Add(staleAfter+time.Millisecond), span)) != 0 || b.refs.Load() != maxHistory {
		t.Fatal("stalled history retained")
	}
	close(snapshot)
	for item := range snapshot {
		item.release()
	}
	if b.refs.Load() != 0 {
		t.Fatal("snapshot leak")
	}
}

func TestHistoryAge(t *testing.T) {
	var h history
	now := time.Now()
	for i := range 3 {
		b := &block{n: i + 1}
		b.refs.Store(1)
		h.add(now.Add(time.Duration(i)*time.Millisecond), 2*time.Millisecond, b)
	}
	if len(h) != 2 || h[0].data.n != 2 || h[1].data.n != 3 {
		t.Fatal("incorrect history window")
	}
	h.clear()
}

func TestLiveLimitAfterBurst(t *testing.T) {
	h := &stream{warm: true, viewers: make(map[chan *block]bool)}
	now := time.Now()
	for range liveQueue + 4 {
		h.publish(new(block), now, time.Second)
	}
	ch := h.recent.subscribe(now, time.Second)
	h.viewers[ch] = true
	h.publish(new(block), now, time.Second)
	if len(ch) != liveQueue+5 {
		t.Fatal("burst dropped before playback")
	}
	for len(ch) > 0 {
		(<-ch).release()
	}
	for range liveQueue + 1 {
		h.publish(new(block), now, time.Second)
	}
	if len(h.viewers) != 0 || len(ch) != liveQueue {
		t.Fatal("live queue not bounded after startup")
	}
	h.recent.clear()
	for b := range ch {
		b.release()
	}
}

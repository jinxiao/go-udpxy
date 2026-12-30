package main

import (
	"fmt"
	"log"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"
)

func parseRenewal(value string) (time.Duration, error) {
	if _, err := strconv.ParseUint(value, 10, 64); err == nil {
		value += "s"
	}
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 || (d > 0 && d < time.Second) {
		return 0, fmt.Errorf("renewal interval must be zero or at least one second")
	}
	if d != 0 && runtime.GOOS != "linux" {
		return 0, fmt.Errorf("multicast renewal requires Linux")
	}
	return d, nil
}

// One registry serves one receiving interface. Linux counts memberships by
// interface and group, regardless of UDP port. Drop every local membership
// before adding any back so the kernel can issue a fresh IGMP report.
type renewals struct {
	interval time.Duration
	iface    *net.Interface
	mu       sync.Mutex
	groups   map[netip.Addr]*subscription
}

type multicastSocket interface {
	syscall.Conn
	Close() error
}

type subscription struct {
	sockets map[multicastSocket]struct{}
	timer   *time.Timer
}

func (r *renewals) listen(addr netip.AddrPort) (*net.UDPConn, func(), error) {
	c, release, err := r.open(addr, false)
	if err != nil {
		return nil, nil, err
	}
	return c.(*net.UDPConn), release, nil
}

func (r *renewals) open(addr netip.AddrPort, batch bool) (multicastSocket, func(), error) {
	if r.interval != 0 {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	c, err := listenGroup(r.iface, addr, batch)
	if err != nil {
		return nil, nil, err
	}
	if r.interval == 0 {
		return c, func() { c.Close() }, nil
	}
	group := addr.Addr()
	if r.groups == nil {
		r.groups = make(map[netip.Addr]*subscription)
	}
	sub := r.groups[group]
	if sub == nil {
		sub = &subscription{sockets: make(map[multicastSocket]struct{})}
		r.groups[group] = sub
		sub.timer = time.AfterFunc(r.interval, func() { r.refresh(group, sub) })
	}
	sub.sockets[c] = struct{}{}
	return c, sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		c.Close()
		r.detach(group, sub, c)
	}), nil
}

// Called with r.mu locked. Guard against deleting a replacement subscription
// when a delayed release runs after refresh already detached the last socket.
func (r *renewals) detach(group netip.Addr, sub *subscription, c multicastSocket) {
	delete(sub.sockets, c)
	if len(sub.sockets) == 0 && r.groups[group] == sub {
		sub.timer.Stop()
		delete(r.groups, group)
	}
}

func (r *renewals) refresh(group netip.Addr, sub *subscription) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.groups[group] != sub {
		return
	}
	for c := range sub.sockets {
		if err := membership(c, r.iface, group, false); err != nil {
			log.Printf("leave %s: %v", group, err)
		}
	}
	for c := range sub.sockets {
		if err := membership(c, r.iface, group, true); err != nil {
			log.Printf("rejoin %s: %v; closing affected socket", group, err)
			c.Close()
			r.detach(group, sub, c)
		}
	}
	if r.groups[group] != sub {
		return
	}
	sub.timer.Reset(r.interval)
}

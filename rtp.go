package main

import (
	"encoding/binary"
	"log"
	"net/netip"
)

// One decoder per receiving socket. Keep the explicit and automatic routes
// separate even when viewers request the same group and port.
type streamKey struct {
	addr netip.AddrPort
	rtp  bool
}

type decoder struct {
	explicit   bool
	detected   bool
	ssrc       uint32
	next       uint16
	gaps, late uint64
}

// RFC 3550 section 5.1. All offsets refer to one UDP datagram.
func rtpPayload(p []byte) []byte {
	if len(p) < 12 || p[0]>>6 != 2 {
		return nil
	}
	start := 12 + 4*int(p[0]&15)
	if p[0]&0x10 != 0 {
		if start+4 > len(p) {
			return nil
		}
		start += 4 + 4*int(binary.BigEndian.Uint16(p[start+2:]))
	}
	end := len(p)
	if p[0]&0x20 != 0 {
		padding := int(p[end-1])
		if padding == 0 {
			return nil
		}
		end -= padding
	}
	if start >= end {
		return nil
	}
	return p[start:end]
}

func transportStream(p []byte) bool {
	if len(p) == 0 || len(p)%188 != 0 {
		return false
	}
	for i := 0; i < len(p); i += 188 {
		if p[i] != 0x47 {
			return false
		}
	}
	return true
}

func (d *decoder) payload(p []byte) []byte {
	if len(p) == 0 {
		return nil
	}
	if p[0]>>6 == 2 && len(p) >= 12 {
		pt := p[1] & 0x7f
		if pt == 33 || pt >= 96 {
			if ts := rtpPayload(p); transportStream(ts) {
				d.observe(binary.BigEndian.Uint32(p[8:]), binary.BigEndian.Uint16(p[2:]))
				return ts
			}
		}
	}
	// Once RTP is identified, never splice malformed or control packets
	// into the TS. Some playlists label plain MPEG-TS as RTP.
	if d.detected || (d.explicit && !transportStream(p)) {
		return nil
	}
	return p
}

func (d *decoder) observe(ssrc uint32, seq uint16) {
	if d.detected && d.ssrc == ssrc {
		delta := seq - d.next
		if delta >= 1<<15 {
			d.late++
			return
		}
		d.gaps += uint64(delta)
	}
	d.detected = true
	d.ssrc = ssrc
	d.next = seq + 1
}

func (d *decoder) report(addr netip.AddrPort) {
	if d.gaps != 0 || d.late != 0 {
		log.Printf("RTP %s: sequence gaps=%d late or duplicate=%d", addr, d.gaps, d.late)
	}
}

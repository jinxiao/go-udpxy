package main

import (
	"bytes"
	"testing"
)

func testTS() []byte {
	packet := make([]byte, 188)
	packet[0] = 0x47
	return bytes.Repeat(packet, 7)
}

func TestRTPHeaders(t *testing.T) {
	ts := testTS()
	// Marker, dynamic payload type, one CSRC, a two-word extension and padding.
	header := []byte{0xb1, 0xe0, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0, 1, 1, 2, 3, 4, 0xbe, 0xde, 0, 2, 1, 2, 3, 4, 5, 6, 7, 8}
	packet := append(append(header, ts...), 0, 0, 0, 4)
	for _, explicit := range []bool{false, true} {
		d := decoder{explicit: explicit}
		if !bytes.Equal(d.payload(packet), ts) {
			t.Fatal("RTP overhead in output")
		}
		if d.payload([]byte("junk")) != nil {
			t.Fatal("invalid packet in active RTP stream")
		}
		next := append([]byte{0x80, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}, ts...)
		if !bytes.Equal(d.payload(next), ts) || d.gaps != 0 || d.late != 0 {
			t.Fatal("sequence wrap")
		}
		d.observe(1, 3)
		d.observe(1, 2)
		d.observe(1, 4)
		d.observe(2, 12)
		if d.gaps != 2 || d.late != 1 {
			t.Fatal("wrong gap or late count")
		}
	}
}

func TestRTPInvalid(t *testing.T) {
	ts := testTS()
	d := decoder{explicit: true}
	if !bytes.Equal(d.payload(ts), ts) {
		t.Fatal("plain MPEG-TS fallback")
	}
	ts[188] = 0
	for _, p := range [][]byte{
		nil, {0x80, 33}, {0x40, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		{0x81, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1},
		{0x90, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1},
		{0x90, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 255, 255, 1},
		{0xa0, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0},
		{0xa0, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 3},
		append([]byte{0x80, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, ts...),
		append([]byte{0x80, 200, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, testTS()...),
	} {
		if d.payload(p) != nil {
			t.Errorf("accepted invalid datagram of %d bytes", len(p))
		}
		var auto decoder
		if !bytes.Equal(auto.payload(p), p) {
			t.Error("changed unidentified UDP payload")
		}
	}
}

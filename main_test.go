package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestInvalidRequest(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/rtp/127.0.0.1:8008", 400}, {"POST", "/rtp/239.3.1.129:8008", 405}, {"GET", "/", 404}, {"POST", "/udp/239.1.1.1:5000", 405},
		{"GET", "/udp/127.0.0.1:80", 400}, {"GET", "/udp/localhost:80", 400},
		{"GET", "/udp/239.1.2.3:0", 400}, {"GET", "/udp/239.1.2.3:65536", 400},
		{"GET", "/udp/[ff02::1]:5000", 400}, {"GET", "/udp/239.1.2.3", 400},
	} {
		w := httptest.NewRecorder()
		relay{}.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Errorf("%s %s got %d, want %d", tc.method, tc.path, w.Code, tc.status)
		}
	}
}

func TestMulticast(t *testing.T) {
	testStream(t, 0, nil)
}

func testStream(t *testing.T, interval time.Duration, shared *streams) {
	testPayload(t, interval, shared, "/udp/", "\x47\x00\xffstream", "\x47\x00\xffstream")
}

func TestRTPHTTP(t *testing.T) {
	testRTPHTTP(t, nil)
}

func testRTPHTTP(t *testing.T, shared *streams) {
	ts := string(testTS())
	for _, route := range []string{"/rtp/", "/udp/"} {
		testPayload(t, 0, shared, route, "\x80\x21"+string(make([]byte, 10))+ts, ts)
	}
}

func testPayload(t *testing.T, interval time.Duration, shared *streams, route, packet, payload string) {
	iface, err := net.InterfaceByName("lo")
	if err != nil {
		t.Skip("requires loopback device lo")
	}
	local := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	probe, err := net.ListenUDP("udp4", local)
	if err != nil {
		t.Fatal(err)
	}
	group := fmt.Sprintf("239.255.42.99:%d", probe.LocalAddr().(*net.UDPAddr).Port)
	probe.Close()
	srv := httptest.NewServer(relay{shared: shared, source: &renewals{iface: iface, interval: interval}, idle: 500 * time.Millisecond})
	defer srv.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	url := srv.URL + route + group
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 504 {
		t.Fatalf("idle stream returned %d", resp.StatusCode)
	}

	dst, err := net.ResolveUDPAddr("udp4", group)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := net.DialUDP("udp4", local, dst)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()

	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if _, err := sender.Write([]byte(packet)); err != nil {
					return
				}
			}
		}
	}()
	resp, err = client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("stream returned %d", resp.StatusCode)
	}
	buf := make([]byte, 2*len(payload))
	// With renewal enabled, keep reading the same response across several cycles.
	until := time.Now().Add(3 * interval)
	for {
		if _, err := io.ReadFull(resp.Body, buf); err != nil {
			t.Fatal(err)
		}
		if string(buf) != payload+payload {
			t.Fatalf("unexpected bytes %x", buf)
		}
		if !time.Now().Before(until) {
			break
		}
	}
}

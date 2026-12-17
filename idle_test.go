package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEmptyPacketsDoNotExtendIdleTimeout(t *testing.T) {
	iface, err := net.InterfaceByName("lo")
	if err != nil {
		t.Skip("requires loopback device lo")
	}
	local := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	probe, err := net.ListenUDP("udp4", local)
	if err != nil {
		t.Fatal(err)
	}
	dst := &net.UDPAddr{IP: net.IPv4(239, 255, 42, 108), Port: probe.LocalAddr().(*net.UDPAddr).Port}
	probe.Close()
	srv := httptest.NewServer(relay{source: &renewals{iface: iface}, idle: 200 * time.Millisecond})
	defer srv.Close()
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"startup", http.StatusGatewayTimeout},
		{"active", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sender, err := net.DialUDP("udp4", local, dst)
			if err != nil {
				t.Fatal(err)
			}
			defer sender.Close()
			// Send data until the active stream starts, then only empty packets.
			empty := make(chan struct{})
			if tc.status == http.StatusGatewayTimeout {
				close(empty)
			}
			stop := make(chan struct{})
			sent := make(chan error, 1)
			defer func() {
				close(stop)
				if err := <-sent; err != nil {
					t.Error(err)
				}
			}()
			go func() {
				tick := time.NewTicker(10 * time.Millisecond)
				defer tick.Stop()
				payload := []byte("x")
				for {
					select {
					case <-stop:
						sent <- nil
						return
					case <-tick.C:
						select {
						case <-empty:
							payload = nil
						default:
						}
						if _, err := sender.Write(payload); err != nil {
							sent <- err
							return
						}
					}
				}
			}()
			client := http.Client{Timeout: time.Second}
			resp, err := client.Get(srv.URL + "/udp/" + dst.String())
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, tc.status)
			}
			if tc.status == http.StatusOK {
				close(empty)
				n, err := io.Copy(io.Discard, resp.Body)
				if err != nil || n == 0 {
					t.Fatalf("expected data followed by clean EOF, got %d bytes, %v", n, err)
				}
			}
		})
	}
}

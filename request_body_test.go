package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRejectIncompleteRequestBody(t *testing.T) {
	server := httptest.NewServer(relay{source: &renewals{}, idle: 100 * time.Millisecond})
	defer server.Close()
	for _, framing := range []string{"Content-Length: 1", "Transfer-Encoding: chunked"} {
		t.Run(framing, func(t *testing.T) {
			conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			// Send only the headers. The server should respond and close the connection
			// even though the client never sends the body or closes its write side.
			if _, err := fmt.Fprintf(conn, "GET /udp/239.255.42.107:5042 HTTP/1.1\r\nHost: localhost\r\n%s\r\n\r\n", framing); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(conn)
			resp, err := http.ReadResponse(reader, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest || !resp.Close {
				t.Fatalf("got status %d, close %t", resp.StatusCode, resp.Close)
			}
			if _, err := io.Copy(io.Discard, resp.Body); err != nil {
				t.Fatal(err)
			}
			if _, err := reader.ReadByte(); err != io.EOF {
				t.Fatalf("expected server to close connection, got %v", err)
			}
		})
	}
}

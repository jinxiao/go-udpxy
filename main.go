package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"time"
)

func main() {
	sendfile := flag.Bool("sendfile", false, "use Linux sendfile for large shared HTTP blocks (requires -batch)")
	listen := flag.String("listen", "127.0.0.1:4022", "HTTP listen address")
	device := flag.String("interface", "", "multicast interface name (default system route)")
	idle := flag.Duration("idle", 30*time.Second, "maximum wait for non-empty UDP data")
	batch := flag.Duration("batch", 0, "Linux shared stream batching interval (1ms to 100ms, 0 disables)")
	adaptive := flag.Bool("adaptive", false, "adapt each shared stream to its bitrate, with -batch as the maximum interval")
	favorites := make(map[streamKey]bool)
	flag.Func("prejoin", "keep a favorite rtp://group:port or udp://group:port joined (repeatable, requires -batch)", func(value string) error {
		key, err := parseFavorite(value)
		if err == nil {
			favorites[key] = true
		}
		return err
	})
	prebuffer := flag.Duration("prebuffer", 2500*time.Millisecond, "recent data to send on prejoined channels (0 disables replay)")
	var interval string
	flag.StringVar(&interval, "renew", "0", "Linux multicast renewal interval (e.g. 2m, 0 disables)")
	flag.StringVar(&interval, "M", "0", "multicast renewal interval in seconds")
	flag.Parse()
	renew, err := parseRenewal(interval)
	if err != nil {
		log.Fatal(err)
	}
	if *idle <= 0 {
		log.Fatal("-idle must be positive")
	}
	var iface *net.Interface
	if *device != "" {
		iface, err = net.InterfaceByName(*device)
		if err != nil {
			log.Fatal(err)
		}
	}
	source := &renewals{iface: iface, interval: renew}
	handler := relay{source: source, idle: *idle}
	if *adaptive && *batch == 0 {
		log.Fatal("-adaptive requires a positive -batch interval")
	}
	if len(favorites) > 0 && *batch == 0 {
		log.Fatal("-prejoin requires -batch")
	}
	if *prebuffer < 0 {
		log.Fatal("-prebuffer cannot be negative")
	}
	if *batch != 0 {
		if runtime.GOOS != "linux" || *batch < time.Millisecond || *batch > 100*time.Millisecond || *batch >= *idle {
			log.Fatal("-batch requires Linux and a duration from 1ms to 100ms shorter than -idle")
		}
		handler.shared = &streams{favorites: favorites, prebuffer: *prebuffer, period: *batch, adaptive: *adaptive, active: make(map[streamKey]*stream)}
	}
	server := http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       time.Minute,
	}
	if *sendfile {
		if handler.shared == nil {
			log.Fatal("-sendfile requires -batch")
		}
		handler.shared.sendfile = true
		server.ConnContext = withTCP
	}
	for key := range favorites {
		go handler.keepJoined(key)
	}
	log.Printf("Listening on %s", *listen)
	log.Fatal(server.ListenAndServe())
}

type relay struct {
	shared *streams
	source *renewals
	idle   time.Duration
}

func (s relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 {
		// net/http may drain an unread body after the handler returns. End
		// body reads immediately without limiting the lifetime of valid streams.
		if r.ProtoMajor == 1 {
			w.Header().Set("Connection", "close")
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		http.Error(w, "Request bodies are not supported", http.StatusBadRequest)
		return
	}
	target, rtp := strings.CutPrefix(r.URL.Path, "/rtp/")
	if !rtp {
		var ok bool
		target, ok = strings.CutPrefix(r.URL.Path, "/udp/")
		if !ok {
			http.NotFound(w, r)
			return
		}
	}
	target = strings.TrimPrefix(target, "@")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET required", 405)
		return
	}
	addr, err := netip.ParseAddrPort(target)
	if err != nil || !addr.Addr().Is4() || !addr.Addr().IsMulticast() || addr.Port() == 0 {
		http.Error(w, "Expected an IPv4 multicast group and port", 400)
		return
	}
	if s.shared != nil {
		s.serveShared(w, r, streamKey{addr: addr, rtp: rtp})
		return
	}
	conn, closeStream, err := s.source.listen(addr)
	if err != nil {
		http.Error(w, "Could not join multicast group", 502)
		return
	}
	defer closeStream()
	defer context.AfterFunc(r.Context(), closeStream)()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	control := http.NewResponseController(w)
	buf := make([]byte, 65535)
	dec := decoder{explicit: rtp}
	defer dec.report(addr)
	started := false
	for {
		var payload []byte
		err := conn.SetReadDeadline(time.Now().Add(s.idle))
		// Discarded datagrams must not extend the idle deadline.
		for err == nil && len(payload) == 0 {
			var n int
			n, err = conn.Read(buf)
			if err == nil {
				payload = dec.payload(buf[:n])
			}
		}
		if err != nil {
			if !started && errors.Is(err, net.ErrClosed) && r.Context().Err() == nil {
				http.Error(w, "Multicast renewal failed", 502)
			} else if !started && !errors.Is(err, net.ErrClosed) {
				http.Error(w, "No multicast data received", 504)
			}
			return
		}
		started = true
		if err := control.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}
		if _, err := w.Write(payload); err != nil {
			return
		}
		if err := control.Flush(); err != nil {
			return
		}
		if err := control.SetWriteDeadline(time.Time{}); err != nil {
			return
		}
	}
}

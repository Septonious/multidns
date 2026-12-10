package core

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/proxy"
)

// BenchmarkRev4Duplex exercises the authenticated SOCKS path using isolated
// loopback DNS frontends, one real Rev4 server, and independent sink counters.
func BenchmarkRev4Duplex(b *testing.B) {
	for _, paths := range []int{8, 24, 48} {
		b.Run(fmt.Sprintf("paths-%d", paths), func(b *testing.B) {
			for range b.N {
				benchmarkRev4Duplex(b, paths)
			}
		})
	}
}

func duplexEnv(b *testing.B, name string, fallback, min, max int) int {
	b.Helper()
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < min || n > max {
		b.Fatalf("%s must be %d..%d", name, min, max)
	}
	return n
}

func benchmarkRev4Duplex(b *testing.B, pathCount int) {
	const streams = 8
	window := time.Duration(duplexEnv(b, "MULTIDNS_DUPLEX_SECONDS", 10, 3, 60)) * time.Second
	delayMS := duplexEnv(b, "MULTIDNS_DUPLEX_DELAY_MS", 15, 0, 100)
	dropEvery := duplexEnv(b, "MULTIDNS_DUPLEX_DROP_EVERY", 0, 0, 10000)
	server, err := NewServerWithUsers("t.atmosl.ink", fmt.Sprintf("{\"10000001\":\"%s\"}", rev4TestKey))
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), window+40*time.Second)
	defer cancel()
	go server.Cleanup(ctx)
	p := rev4TestProfile()
	p.Domain = server.Domain
	p.TimeoutMS = 800
	p.Groups = nil
	pathQueries := make([]atomic.Uint64, pathCount)
	for i := range pathCount {
		delay := time.Duration(delayMS) * time.Millisecond
		if delay > 0 {
			delay += time.Duration(i%5) * time.Millisecond
		}
		addr := testDNS(b, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
			n := pathQueries[i].Add(1)
			if dropEvery > 0 && n%uint64(dropEvery) == 0 {
				return
			}
			if delay > 0 {
				time.Sleep(delay)
			}
			server.ServeDNS(w, m)
		}))
		if i%2 == 0 {
			p.Groups = append(p.Groups, Group{})
		}
		g := &p.Groups[len(p.Groups)-1]
		g.Resolvers = append(g.Resolvers, addr)
	}
	c, err := NewClient(p, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	c.SetDiagnostics(false)

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer listener.Close()
	go c.ServeSOCKS(listener)
	d, err := proxy.SOCKS5("tcp", listener.Addr().String(), nil, proxy.Direct)
	if err != nil {
		b.Fatal(err)
	}
	dial := d.(proxy.ContextDialer)
	target, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer target.Close()

	var up, down, corrupt atomic.Uint64
	var peers, local sync.WaitGroup
	var dst []net.Conn
	defer func() {
		for _, conn := range dst {
			conn.Close()
		}
		peers.Wait()
	}()
	start := make(chan struct{})
	var startOnce sync.Once
	startAll := func() { startOnce.Do(func() { close(start) }) }
	send := func(conn net.Conn, fill byte) {
		buf := bytes.Repeat([]byte{fill}, 32*1024)
		<-start
		for {
			if _, err := conn.Write(buf); err != nil {
				return
			}
		}
	}
	receive := func(conn net.Conn, fill byte, count *atomic.Uint64) {
		buf := make([]byte, 32*1024)
		want := bytes.Repeat([]byte{fill}, len(buf))
		for {
			n, err := conn.Read(buf)
			if !bytes.Equal(buf[:n], want[:n]) {
				corrupt.Add(1)
				return
			}
			count.Add(uint64(n))
			if err != nil {
				return
			}
		}
	}
	var source []net.Conn
	defer func() {
		startAll()
		for _, conn := range source {
			conn.Close()
		}
		local.Wait()
	}()
	for i := range streams {
		left, err := dial.DialContext(ctx, "tcp", target.Addr().String())
		if err != nil {
			b.Fatal(err)
		}
		source = append(source, left)
		right, err := target.Accept()
		if err != nil {
			b.Fatal(err)
		}
		dst = append(dst, right)
		peers.Go(func() { send(right, byte(i+streams+1)) })
		peers.Go(func() { receive(right, byte(i+1), &up) })
		local.Go(func() { send(left, byte(i+1)) })
		local.Go(func() { receive(left, byte(i+streams+1), &down) })
	}

	echo, err := dial.DialContext(ctx, "tcp", echoTCP(b))
	if err != nil {
		b.Fatal(err)
	}
	defer echo.Close()
	startAll()
	time.Sleep(3 * time.Second)
	u0, d0, before := up.Load(), down.Load(), c.Stats()
	at := time.Now()
	finish := at.Add(window)
	var samples []float64
	var missed int
	var minUpload, minDownload = 1e9, 1e9
	blockAt, bu, bd := at, u0, d0
	for time.Now().Before(finish) {
		t0 := time.Now()
		_ = echo.SetDeadline(t0.Add(750 * time.Millisecond))
		data := []byte{0x5a}
		var reply [1]byte
		_, werr := echo.Write(data)
		_, rerr := io.ReadFull(echo, reply[:])
		if werr != nil || rerr != nil || reply[0] != data[0] {
			missed++
			break
		}
		samples = append(samples, float64(time.Since(t0))/float64(time.Millisecond))
		if blockElapsed := time.Since(blockAt).Seconds(); blockElapsed >= 1 {
			us, ds := up.Load(), down.Load()
			minUpload = min(minUpload, float64(us-bu)*8e-6/blockElapsed)
			minDownload = min(minDownload, float64(ds-bd)*8e-6/blockElapsed)
			blockAt, bu, bd = time.Now(), us, ds
		}
		time.Sleep(10 * time.Millisecond)
	}
	if left := time.Until(finish); left > 0 {
		time.Sleep(left)
	}
	elapsed := time.Since(at).Seconds()
	upload := float64(up.Load()-u0) * 8e-6 / elapsed
	download := float64(down.Load()-d0) * 8e-6 / elapsed
	used := 0
	for i := range pathQueries {
		if pathQueries[i].Load() > 0 {
			used++
		}
	}
	sort.Float64s(samples)
	b.ReportMetric(upload, "upload-Mbps")
	b.ReportMetric(download, "download-Mbps")
	b.ReportMetric(float64(c.Stats().Queries-before.Queries)/elapsed, "queries/s")
	b.ReportMetric(float64(used), "paths-used")
	after := c.Stats()
	b.ReportMetric(float64(after.Waits-before.Waits)/elapsed, "waits/s")
	b.ReportMetric(float64(after.Retries-before.Retries)/elapsed, "retries/s")
	b.ReportMetric(float64(after.Timeouts-before.Timeouts)/elapsed, "timeouts/s")
	var tx, rx uint64
	for _, h := range c.healthSnapshot() {
		tx += h.TXQueries
		rx += h.RXQueries
	}
	b.ReportMetric(float64(tx)/time.Since(c.started).Seconds(), "tx-queries/s")
	b.ReportMetric(float64(rx)/time.Since(c.started).Seconds(), "rx-queries/s")

	b.ReportMetric(float64(missed), "echo-failures")
	if minUpload < 1e9 {
		b.ReportMetric(minUpload, "min-1s-upload-Mbps")
		b.ReportMetric(minDownload, "min-1s-download-Mbps")
	}
	if n := len(samples); n > 0 {
		b.ReportMetric(samples[(n-1)/2], "app-p50-ms")
		b.ReportMetric(samples[(n-1)*95/100], "app-p95-ms")
		b.ReportMetric(samples[(n-1)*99/100], "app-p99-ms")
		b.ReportMetric(samples[n-1], "app-max-ms")
	}
	if corrupt.Load() != 0 || up.Load() == u0 || down.Load() == d0 || len(samples) == 0 {
		b.Fatalf("no traffic or invalid bytes: up=%d down=%d corrupt=%d samples=%d", up.Load()-u0, down.Load()-d0, corrupt.Load(), len(samples))
	}
}

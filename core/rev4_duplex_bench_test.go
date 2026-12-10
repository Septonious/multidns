package core

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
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
	qualify := duplexEnv(b, "MULTIDNS_DUPLEX_QUALIFY", 0, 0, 1) != 0
	outage := duplexEnv(b, "MULTIDNS_DUPLEX_OUTAGE", 0, 0, 1) != 0
	pathWorkers := duplexEnv(b, "MULTIDNS_DUPLEX_PATH_WORKERS", 0, 0, 32)
	groupSize := duplexEnv(b, "MULTIDNS_DUPLEX_GROUP_SIZE", 2, 1, 4)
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
	p.ResolverSettings = make(map[string]ResolverSettings)
	pathQueries := make([]atomic.Uint64, pathCount)
	var offline atomic.Bool
	var pathDrops atomic.Uint64
	for i := range pathCount {
		delay := time.Duration(delayMS) * time.Millisecond
		if delay > 0 {
			delay += time.Duration(i%5) * time.Millisecond
		}
		addr := testDNS(b, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
			n := pathQueries[i].Add(1)
			if i == 0 && offline.Load() {
				pathDrops.Add(1)
				return
			}
			if dropEvery > 0 && n%uint64(dropEvery) == 0 {
				return
			}
			if delay > 0 {
				time.Sleep(delay)
			}
			server.ServeDNS(w, m)
		}))
		if pathWorkers > 0 {
			p.ResolverSettings[addr] = ResolverSettings{TXWorkers: pathWorkers, RXWorkers: pathWorkers}
		}
		if i%groupSize == 0 {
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
	// Independent deterministic byte streams detect duplication, misordering
	// and cross-stream delivery. Check reads independently of their boundaries.
	pattern := func(seed uint64) []byte {
		buf := make([]byte, 65521)
		_, _ = rand.NewChaCha8([32]byte{byte(seed)}).Read(buf)
		return buf
	}
	send := func(conn net.Conn, buf []byte) {
		<-start
		for {
			if _, err := conn.Write(buf); err != nil {
				return
			}
		}
	}
	receive := func(conn net.Conn, want []byte, count *atomic.Uint64) {
		buf := make([]byte, 32*1024)
		offset := 0
		for {
			n, err := conn.Read(buf)
			first := min(n, len(want)-offset)
			if !bytes.Equal(buf[:first], want[offset:offset+first]) ||
				!bytes.Equal(buf[first:n], want[:n-first]) {
				corrupt.Add(1)
				return
			}
			offset = (offset + n) % len(want)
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
		upBytes, downBytes := pattern(uint64(i+1)), pattern(uint64(i+streams+1))
		peers.Go(func() { send(right, downBytes) })
		peers.Go(func() { receive(right, upBytes, &up) })
		local.Go(func() { send(left, upBytes) })
		local.Go(func() { receive(left, downBytes, &down) })
	}

	echo, err := dial.DialContext(ctx, "tcp", echoTCP(b))
	if err != nil {
		b.Fatal(err)
	}
	defer echo.Close()
	startAll()
	time.Sleep(3 * time.Second)
	beforePaths := make([]uint64, pathCount)
	for i := range pathQueries {
		beforePaths[i] = pathQueries[i].Load()
	}
	u0, d0, before := up.Load(), down.Load(), c.Stats()
	at := time.Now()
	finish := at.Add(window)
	var samples []float64
	var missed int
	echoDone := make(chan struct{})
	go func() {
		defer close(echoDone)
		for time.Now().Before(finish) {
			t0 := time.Now()
			_ = echo.SetDeadline(t0.Add(750 * time.Millisecond))
			data := []byte{0x5a}
			var reply [1]byte
			_, werr := echo.Write(data)
			_, rerr := io.ReadFull(echo, reply[:])
			if werr != nil || rerr != nil || reply[0] != data[0] {
				missed++
				b.Logf("echo failed at %v: write=%v read=%v", time.Since(at), werr, rerr)
				return
			}
			samples = append(samples, float64(time.Since(t0))/float64(time.Millisecond))
			time.Sleep(10 * time.Millisecond)
		}
	}()
	minUpload, minDownload := 1e9, 1e9
	var outageDrops, recoveryStarted uint64
	blockAt, bu, bd := at, u0, d0
	for i := time.Second; i <= window; i += time.Second {
		time.Sleep(time.Until(at.Add(i)))
		now := time.Now()
		us, ds := up.Load(), down.Load()
		blockElapsed := now.Sub(blockAt).Seconds()
		minUpload = min(minUpload, float64(us-bu)*8e-6/blockElapsed)
		minDownload = min(minDownload, float64(ds-bd)*8e-6/blockElapsed)
		blockAt, bu, bd = now, us, ds
		if outage && i == (window/3).Truncate(time.Second) {
			outageDrops = pathDrops.Load()
			offline.Store(true)
		}
		if outage && i == (window*2/3).Truncate(time.Second) {
			outageDrops = pathDrops.Load() - outageDrops
			recoveryStarted = pathQueries[0].Load()
			offline.Store(false)
		}
	}
	elapsed := blockAt.Sub(at).Seconds()
	upload := float64(bu-u0) * 8e-6 / elapsed
	download := float64(bd-d0) * 8e-6 / elapsed
	after := c.Stats()
	used := 0
	var maxQueries, totalQueries uint64
	for i := range pathQueries {
		n := pathQueries[i].Load() - beforePaths[i]
		if n > 0 {
			used++
		}
		maxQueries = max(maxQueries, n)
		totalQueries += n
	}
	recoveryQueries := pathQueries[0].Load() - recoveryStarted
	<-echoDone
	if outage {
		b.ReportMetric(float64(outageDrops), "outage-drops")
		b.ReportMetric(float64(recoveryQueries), "recovered-path-queries")
		var recovered bool
		for _, h := range c.healthSnapshot() {
			if h.Endpoint == p.Groups[0].Resolvers[0] {
				recovered = h.Healthy && h.Recoveries > 0
				break
			}
		}
		if !recovered || outageDrops == 0 || recoveryQueries == 0 {
			b.Errorf("path outage did not recover: recovered=%v dropped=%d recovery queries=%d", recovered, outageDrops, recoveryQueries)
		}
	}
	sort.Float64s(samples)
	b.ReportMetric(upload, "upload-Mbps")
	b.ReportMetric(download, "download-Mbps")
	b.ReportMetric(float64(after.Queries-before.Queries)/elapsed, "queries/s")
	b.ReportMetric(float64(used), "paths-used")
	if totalQueries > 0 {
		b.ReportMetric(100*float64(maxQueries)/float64(totalQueries), "busiest-path-pct")
	}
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
	b.ReportMetric(minUpload, "min-1s-upload-Mbps")
	b.ReportMetric(minDownload, "min-1s-download-Mbps")
	if n := len(samples); n > 0 {
		b.ReportMetric(samples[(n-1)/2], "app-p50-ms")
		b.ReportMetric(samples[(n-1)*95/100], "app-p95-ms")
		b.ReportMetric(samples[(n-1)*99/100], "app-p99-ms")
		b.ReportMetric(samples[n-1], "app-max-ms")
		if qualify && (minUpload < 10 || minDownload < 10 || samples[(n-1)*99/100] >= 100) {
			b.Errorf("duplex qualification failed: worst 1s down/up %.2f/%.2f Mbps, p99 echo %.1f ms",
				minDownload, minUpload, samples[(n-1)*99/100])
		}
	}
	if corrupt.Load() != 0 || bu == u0 || bd == d0 || len(samples) == 0 || missed > 0 {
		b.Fatalf("invalid measurement: up=%d down=%d corrupt=%d samples=%d echo failures=%d", bu-u0, bd-d0, corrupt.Load(), len(samples), missed)
	}
}

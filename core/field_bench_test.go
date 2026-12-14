package core

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/proxy"
)

// Exercise the Android SOCKS path without touching any external resolver.
// These inputs are synthetic. The optional burst fixture uses 42 paths
// by repeating the first four delay/loss profiles with distinct random draws.
func BenchmarkRev4Field(b *testing.B) {
	feedback := os.Getenv("MULTIDNS_FIELD_FEEDBACK") == "1"
	count := len(cellularPaths)
	if os.Getenv("MULTIDNS_FIELD_BURST") == "1" {
		count = 42
	}
	if feedback {
		count = 30
	}
	for _, size := range []int{1, 2} {
		if feedback && size == 1 {
			continue
		}
		b.Run(fmt.Sprintf("%dx%d", count/size, size), func(b *testing.B) {
			for range b.N {
				benchmarkField(b, size, count)
			}
		})
	}
}

type fieldReply struct {
	dns.ResponseWriter
	delay time.Duration
}

func (r fieldReply) WriteMsg(m *dns.Msg) error {
	time.Sleep(r.delay)
	return r.ResponseWriter.WriteMsg(m)
}

// Match the native bridge on the local sender, before the SOCKS handshake.
type fieldBridgeDialer struct{}

func (fieldBridgeDialer) Dial(network, address string) (net.Conn, error) {
	return (fieldBridgeDialer{}).DialContext(context.Background(), network, address)
}

func (fieldBridgeDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if err := conn.(*net.TCPConn).SetWriteBuffer(32 << 10); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func benchmarkField(b *testing.B, group, pathCount int) {
	p := rev4TestProfile()
	p.Domain = "t.field.test"
	p.Groups = nil
	server, err := NewServerWithUsers(p.Domain, fmt.Sprintf(`{"10000001":"%s"}`, rev4TestKey))
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	go server.Cleanup(ctx)
	handover := os.Getenv("MULTIDNS_FIELD_HANDOVER") == "1"
	burst := os.Getenv("MULTIDNS_FIELD_BURST") == "1"
	recurring := os.Getenv("MULTIDNS_FIELD_RECURRING") == "1"
	stress := recurring || handover || os.Getenv("MULTIDNS_FIELD_CELLULAR") == "1" || burst
	var shared atomic.Int64
	var congested atomic.Uint64
	clock := time.Now()
	var started atomic.Int64
	for i := range pathCount {
		var count atomic.Uint64
		addr := testDNS(b, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
			n := count.Add(1)
			// An optional shared access link with finite buffering. It is
			// common to all synthetic paths and observes outstanding
			// large requests, independent of the client's admission logic.
			if handover && len(m.Question[0].Name) > 170 {
				outstanding := shared.Add(1)
				defer shared.Add(-1)
				if outstanding > 540 {
					congested.Add(1)
					if n%12 == 0 {
						return
					}
					time.Sleep(25 * time.Millisecond)
				}
			}
			var elapsed int64
			if (burst || recurring) && len(m.Question[0].Name) > 170 {
				at := time.Since(clock).Milliseconds() + 1
				started.CompareAndSwap(0, at)
				elapsed = at - started.Load()
			}
			if burst && len(m.Question[0].Name) > 170 {
				// Apply two short common stalls to every synthetic path.
				if elapsed < 140 || (elapsed >= 4700 && elapsed < 4980) {
					if (n+uint64(i))%8 == 0 {
						return
					}
					time.Sleep(40 * time.Millisecond)
				}
			}
			if stress {
				cfg := cellularPaths[i%len(cellularPaths)]
				if recurring {
					// Most paths stay near 60 ms while sharing short delay
					// and loss events. Start the clock on the first full
					// write, so an earlier download cannot shift the pattern.
					cfg = [5]int{40 + i%10*4, 6, 40}
					if i%10 == 9 {
						cfg = [5]int{110, 14, 80}
					}
					if elapsed%2000 >= 1800 {
						cfg[0] += 40
						cfg[2] += 600
					}
				}
				fieldCellularReply(server, i, n, w, m, cfg)
				return
			}
			// Include faster paths with intermittent drops, and two that return errors.
			ms := 34 + i*7%49
			if i < 8 {
				ms = 28 + i
			}
			ms += int((n*17 + uint64(i)) % 9)
			if n%97 == 0 {
				ms += 38
			}
			if n%401 == 0 || i < 8 && n%9 == 0 {
				return
			}
			time.Sleep(time.Duration(ms/2) * time.Millisecond)
			reply := fieldReply{w, time.Duration(ms-ms/2) * time.Millisecond}
			if (i == 8 || i == 9) && n%17 == 0 {
				_ = reply.WriteMsg(new(dns.Msg).SetRcode(m, dns.RcodeServerFailure))
				return
			}
			server.ServeDNS(reply, m)
		}))
		if i%group == 0 {
			p.Groups = append(p.Groups, Group{})
		}
		g := &p.Groups[len(p.Groups)-1]
		g.Resolvers = append(g.Resolvers, addr)
	}
	feedback := os.Getenv("MULTIDNS_FIELD_FEEDBACK") == "1"
	if feedback {
		if err := p.validateInput(); err != nil {
			b.Fatal(err)
		}
	}
	c, err := NewClient(p, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	if handover {
		// Start on a different network with uneven previously earned
		// capacities. No public traffic or resolver addresses are used.
		c.SetBearer("wifi")
		c.adaptiveMu.Lock()
		for i, addr := range p.ResolverPool() {
			c.pathLocked(addr).limit = [...]int{56, 20, 6, 4}[i%4]
		}
		c.adaptiveMu.Unlock()
		c.SetBearer("cellular")
		c.ResetSockets()
		b.Logf("post-switch write capacity %d", c.dataCapacity(opWrite))
	} else if os.Getenv("MULTIDNS_FIELD_WIFI") == "1" {
		c.SetBearer("wifi")
	} else {
		c.SetBearer("cellular")
	}
	if feedback {
		c.SetDiagnostics(true)
		if err := c.Probe(ctx); err != nil {
			b.Fatal(err)
		}
	} else {
		c.TestLatency(ctx, nil)
	}
	socks, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer socks.Close()
	go c.ServeSOCKS(socks)
	proxyDial, err := proxy.SOCKS5("tcp", socks.Addr().String(), nil, fieldBridgeDialer{})
	if err != nil {
		b.Fatal(err)
	}
	dial := func(target string) net.Conn {
		conn, err := proxyDial.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
		if err != nil {
			b.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(75 * time.Second))
		return conn
	}
	echo := dial(echoTCP(b))
	defer echo.Close()
	b.Logf("upload bytes/query %d", c.uploadSize)
	if os.Getenv("MULTIDNS_FIELD_HANDOFF") == "1" {
		limits := foregroundHandoff(c, time.Now().Add(-10*time.Second))
		b.Logf("TX limit after foreground bursts: %v", limits)
		if limits != [2]int{682, 682} {
			b.Fatalf("foreground traffic changed upload limit: %v", limits)
		}
	}
	for _, phase := range []string{"down", "up"} {
		streams := 4
		if phase == "down" {
			streams = 8
		}
		n := 8 << 20
		if os.Getenv("MULTIDNS_FIELD_LONG") == "2" {
			n *= 4
		} else if os.Getenv("MULTIDNS_FIELD_LONG") == "1" {
			n *= 2
		}
		start := make(chan struct{})
		// Some upload clients receive many small progress messages. Read
		// and verify each one on the same connection as its upload.
		withFeedback := feedback && phase == "up"
		jobs := 2 * streams
		if withFeedback {
			jobs += streams
		}
		done := make(chan error, jobs)
		var received atomic.Int64
		var writers, tailBytes, tailStart atomic.Int64
		var at time.Time
		var bins [90]atomic.Int64
		var conns []net.Conn
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			b.Fatal(err)
		}
		defer listener.Close()
		listener.(*net.TCPListener).SetDeadline(time.Now().Add(15 * time.Second))
		for i := range streams {
			from := dial(listener.Addr().String())
			to, err := listener.Accept()
			if err != nil {
				b.Fatal(err)
			}
			to.SetDeadline(time.Now().Add(60 * time.Second))
			conns = append(conns, from, to)
			if phase == "down" {
				from, to = to, from
			}
			const reportEvery = 64 << 10
			if withFeedback {
				go func() {
					<-start
					var report [96]byte
					for j := 1; j <= n/streams/reportEvery; j++ {
						if _, err := io.ReadFull(from, report[:]); err != nil {
							done <- err
							return
						}
						if report[0] != byte(j) {
							done <- fmt.Errorf("unordered progress message %d", j)
							return
						}
					}
					done <- nil
				}()
			}
			payload := make([]byte, n/streams)
			for j := range payload {
				payload[j] = byte(i + 13*j + j/251 + j/65537)
			}
			go func() {
				<-start
				_, err := io.Copy(from, bytes.NewReader(payload))
				if phase == "up" && writers.Add(1) == int64(streams) {
					tailStart.Store(time.Since(at).Nanoseconds())
					tailBytes.Store(int64(n) - received.Load())
				}
				done <- err
			}()
			go func() {
				<-start
				var buf [4096]byte
				for j := 0; j < len(payload); j += len(buf) {
					if _, err := io.ReadFull(to, buf[:]); err != nil {
						done <- err
						return
					}
					if !bytes.Equal(buf[:], payload[j:j+len(buf)]) {
						done <- fmt.Errorf("%s byte mismatch at %d", phase, j)
						return
					}
					if withFeedback && (j+len(buf))%reportEvery == 0 {
						report := [96]byte{byte((j + len(buf)) / reportEvery)}
						if err := writeFull(to, report[:]); err != nil {
							done <- err
							return
						}
					}
					received.Add(int64(len(buf)))
					if sec := int(time.Since(at) / time.Second); sec < len(bins) {
						bins[sec].Add(int64(len(buf)))
					}
				}
				done <- nil
			}()
		}
		stop := make(chan struct{})
		echoDone := make(chan error, 1)
		var times []float64
		var maxPending int64
		go func() {
			<-start
			for {
				select {
				case <-stop:
					echoDone <- nil
					return
				default:
				}
				msg := []byte("echo")
				at := time.Now()
				if _, err := echo.Write(msg); err != nil {
					echoDone <- err
					return
				}
				buf := make([]byte, len(msg))
				if _, err := io.ReadFull(echo, buf); err != nil {
					echoDone <- err
					return
				}
				if !bytes.Equal(msg, buf) {
					echoDone <- fmt.Errorf("echo mismatch")
					return
				}
				maxPending = max(maxPending, c.proxyUploadPending.Load())
				times = append(times, float64(time.Since(at).Microseconds())/1000)
				time.Sleep(40 * time.Millisecond)
			}
		}()
		before := c.Stats()
		congested.Store(0)
		at = time.Now()
		close(start)
		for range jobs {
			if err := <-done; err != nil {
				close(stop)
				b.Fatal(phase, err)
			}
		}
		elapsed := time.Since(at)
		if phase == "up" {
			b.ReportMetric(float64(c.reorderWaits.Load()), "up-reorder-stalls")
			b.ReportMetric(float64(c.reorderWaitUS.Load())/1e3, "up-reorder-ms")
			b.ReportMetric(float64(tailBytes.Load())/1024, "up-tail-KiB")
			b.ReportMetric(float64(elapsed.Nanoseconds()-tailStart.Load())/1e6, "up-tail-ms")
		}
		close(stop)
		after := c.Stats()
		if err := <-echoDone; err != nil {
			b.Fatal(err)
		}
		if phase == "up" {
			b.ReportMetric(float64(maxPending)/1024, "up-peak-KiB")
		}
		for _, conn := range conns {
			conn.Close()
		}
		mbps := float64(received.Load()) * 8e-6 / elapsed.Seconds()
		if received.Load() != int64(n) || len(times) < 2 {
			b.Fatalf("%s bytes %d rate %.2f samples %d", phase, received.Load(), mbps, len(times))
		}
		var rates []float64
		// Count from the first byte offered, including startup and stalls.
		// The overall score above also includes the partial final second.
		for sec := 0; sec < min(len(bins), int(elapsed/time.Second)); sec++ {
			rates = append(rates, float64(bins[sec].Load())*8e-6)
		}
		if len(rates) > 0 {
			b.Logf("%s full seconds from start (Mbps) %.2f", phase, rates)
			if phase == "up" {
				for _, horizon := range []int{1, 3, 6} {
					if len(rates) >= horizon {
						var sum float64
						for _, v := range rates[:horizon] {
							sum += v
						}
						b.ReportMetric(sum/float64(horizon), fmt.Sprintf("up-first-%ds-Mbps", horizon))
					}
				}
				if handover {
					b.Logf("large requests above shared threshold %d", congested.Load())
				}
			}
		}
		jitter := 0.0
		for i := 1; i < len(times); i++ {
			jitter += math.Abs(times[i] - times[i-1])
		}
		jitter /= float64(len(times) - 1)
		slices.Sort(times)
		if withFeedback {
			b.ReportMetric(float64(after.Waits-before.Waits), "up-waits")
			b.ReportMetric(float64(c.transportSample().RecoveryEvents), "up-recovery-events")
		}
		b.ReportMetric(mbps, phase+"-Mbps")
		b.ReportMetric(times[(len(times)-1)*95/100], phase+"-p95-ms")
		b.ReportMetric(jitter, phase+"-jitter-ms")
		b.Logf("%s %.2f Mbps, %d echoes, median %.1f ms p95 %.1f ms mean adjacent deviation %.1f ms, %d queries %d retries %d timeouts %d hedges %d waits", phase, mbps, len(times), times[len(times)/2], times[(len(times)-1)*95/100], jitter, after.Queries-before.Queries, after.Retries-before.Retries, after.Timeouts-before.Timeouts, after.DataHedges-before.DataHedges, after.Waits-before.Waits)
	}
}

// Synthetic cellular stress fixture. Anonymous path parameters derived from
// 4.2.3 upload intervals. The first two columns are smoothed RTT and variation
// in milliseconds. The last three are write loss, DNS error and empty response
// probabilities in basis points. Independent draws approximate the observations.
// The optional handover fixture adds shared contention separately.
var cellularPaths = [38][5]int{
	{84, 5, 113, 0, 0},
	{99, 20, 957, 60, 0},
	{58, 4, 48, 1, 0},
	{65, 5, 42, 0, 0},
	{65, 5, 33, 0, 0},
	{68, 8, 47, 0, 0},
	{103, 23, 58, 89, 0},
	{70, 6, 59, 0, 0},
	{39, 8, 1163, 73, 0},
	{82, 15, 931, 37, 0},
	{40, 7, 1032, 48, 0},
	{39, 7, 1207, 65, 0},
	{86, 16, 1011, 80, 0},
	{42, 9, 1235, 68, 0},
	{57, 8, 41, 10, 0},
	{44, 7, 24, 13, 0},
	{65, 5, 169, 10, 0},
	{104, 18, 120, 16, 0},
	{66, 5, 32, 13, 0},
	{156, 42, 1860, 0, 0},
	{46, 10, 165, 30, 321},
	{43, 10, 159, 56, 264},
	{81, 15, 361, 417, 0},
	{149, 21, 0, 0, 0},
	{53, 10, 524, 10, 0},
	{68, 9, 460, 0, 0},
	{49, 8, 19, 15, 0},
	{63, 14, 326, 0, 0},
	{77, 17, 353, 9, 0},
	{73, 17, 30, 26, 0},
	{45, 8, 12, 325, 0},
	{139, 21, 104, 0, 0},
	{57, 5, 52, 4, 0},
	{78, 20, 23, 7, 0},
	{50, 7, 930, 21, 0},
	{84, 19, 34, 38, 0},
	{98, 8, 121, 14, 0},
	{47, 8, 2, 282, 0},
}

func fieldCellularReply(server *Server, i int, n uint64, w dns.ResponseWriter, m *dns.Msg, cfg [5]int) {
	k := n*0x9E3779B97F4A7C15 + uint64(i+1)*0xBF58476D1CE4E5B9
	k = (k ^ (k >> 30)) * 0xBF58476D1CE4E5B9
	k = (k ^ (k >> 27)) * 0x94D049BB133111EB
	k ^= k >> 31
	ms := max(12, cfg[0]+int(k%uint64(4*cfg[1]+1))-2*cfg[1])
	// Use DNS question length to separate full writes from short reads and control.
	odds := int((k >> 25) % 10000)
	write := len(m.Question[0].Name) > 170
	if (write && odds < cfg[2]) || (!write && odds < 19) {
		return
	}
	time.Sleep(time.Duration(ms/2) * time.Millisecond)
	reply := fieldReply{w, time.Duration(ms-ms/2) * time.Millisecond}
	if write && odds < cfg[2]+cfg[3]+cfg[4] {
		if odds < cfg[2]+cfg[3] {
			_ = reply.WriteMsg(new(dns.Msg).SetRcode(m, dns.RcodeServerFailure))
		} else {
			_ = reply.WriteMsg(new(dns.Msg).SetReply(m))
		}
		return
	}
	server.ServeDNS(reply, m)
}

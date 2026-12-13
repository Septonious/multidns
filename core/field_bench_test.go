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
// Every test uses the same 38 delay/loss profiles. These are synthetic inputs,
// not an attribution of failures to providers seen in a field capture.
func BenchmarkRev4Field(b *testing.B) {
	for _, size := range []int{1, 2} {
		b.Run(fmt.Sprintf("%dx%d", 38/size, size), func(b *testing.B) {
			for range b.N {
				benchmarkField(b, size)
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

func benchmarkField(b *testing.B, group int) {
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
	for i := range 38 {
		var count atomic.Uint64
		addr := testDNS(b, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
			n := count.Add(1)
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
	c, err := NewClient(p, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	c.SetBearer("cellular")
	c.TestLatency(ctx, nil)
	socks, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer socks.Close()
	go c.ServeSOCKS(socks)
	proxyDial, err := proxy.SOCKS5("tcp", socks.Addr().String(), nil, proxy.Direct)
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
	for _, phase := range []string{"down", "up"} {
		streams := 4
		if phase == "down" {
			streams = 8
		}
		n := 8 << 20
		if os.Getenv("MULTIDNS_FIELD_LONG") == "1" {
			n *= 2
		}
		start := make(chan struct{})
		done := make(chan error, 2*streams)
		var received atomic.Int64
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
			payload := make([]byte, n/streams)
			for j := range payload {
				payload[j] = byte(i + 13*j + j/251 + j/65537)
			}
			go func() {
				<-start
				_, err := io.Copy(from, bytes.NewReader(payload))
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
				times = append(times, float64(time.Since(at).Microseconds())/1000)
				time.Sleep(40 * time.Millisecond)
			}
		}()
		before := c.Stats()
		at = time.Now()
		close(start)
		for range streams * 2 {
			if err := <-done; err != nil {
				close(stop)
				b.Fatal(phase, err)
			}
		}
		elapsed := time.Since(at)
		close(stop)
		after := c.Stats()
		if err := <-echoDone; err != nil {
			b.Fatal(err)
		}
		for _, conn := range conns {
			conn.Close()
		}
		mbps := float64(received.Load()) * 8e-6 / elapsed.Seconds()
		if received.Load() != int64(n) || mbps > 15.15 || len(times) < 2 {
			b.Fatalf("%s bytes %d rate %.2f samples %d", phase, received.Load(), mbps, len(times))
		}
		var rates []float64
		// Omit the first second of ramp-up and the partial final second.
		// Keep every other second, even a complete stall.
		for sec := 1; sec < min(len(bins), int(elapsed/time.Second)); sec++ {
			rates = append(rates, float64(bins[sec].Load())*8e-6)
		}
		if len(rates) > 0 {
			b.Logf("%s full seconds after startup (Mbps) %.2f", phase, rates)
		}
		jitter := 0.0
		for i := 1; i < len(times); i++ {
			jitter += math.Abs(times[i] - times[i-1])
		}
		jitter /= float64(len(times) - 1)
		slices.Sort(times)
		b.ReportMetric(mbps, phase+"-Mbps")
		b.ReportMetric(times[(len(times)-1)*95/100], phase+"-p95-ms")
		b.ReportMetric(jitter, phase+"-jitter-ms")
		b.Logf("%s %.2f Mbps, %d echoes, median %.1f ms p95 %.1f ms mean adjacent deviation %.1f ms, %d queries %d retries %d timeouts %d hedges %d waits", phase, mbps, len(times), times[len(times)/2], times[(len(times)-1)*95/100], jitter, after.Queries-before.Queries, after.Retries-before.Retries, after.Timeouts-before.Timeouts, after.DataHedges-before.DataHedges, after.Waits-before.Waits)
	}
}

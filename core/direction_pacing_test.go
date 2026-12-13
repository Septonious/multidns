package core

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestRev4DirectionPacerBoundsBurstAndKeepsForegroundRoom(t *testing.T) {
	var p directionPacer
	now := time.Unix(1000, 0)
	total := 0
	for i := 0; i < 1_000; i++ {
		at := now.Add(time.Duration(i) * time.Millisecond)
		for p.wait(at, chunkSize, true) == 0 {
			p.bytes -= chunkSize
			total += chunkSize
		}
		if p.wait(at, chunkSize, false) != 0 {
			t.Fatal("bulk exhausted foreground reserve")
		}
	}
	if total < directionBytesPerSecond*99/100 || total > directionBytesPerSecond+directionBurst {
		t.Fatalf("unexpected one-second byte budget: %d", total)
	}
	p.refill(now.Add(time.Hour))
	if p.bytes != directionBurst {
		t.Fatal("idle pacing credit exceeded the burst limit")
	}
}

func TestRev4ReadsDoNotGrowUploadWindow(t *testing.T) {
	c, err := NewClient(rev4TestProfile("127.0.0.1:53"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	addr := c.groups[0].Resolvers[0]
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	path := c.pathLocked(addr)
	initial := path.limit
	for range 2000 {
		c.updateCapacityLocked(addr, chunkSize, opRead, nil, 20*time.Millisecond)
	}
	if path.limit != initial || path.rx.limit <= initial {
		t.Fatalf("after download: TX %d (started at %d), RX %d", path.limit, initial, path.rx.limit)
	}
	// The larger read window still has to leave a separate TX ceiling intact.
	path.flight = initial
	if c.pathAvailableLocked(addr, opWrite, false) || !c.pathAvailableLocked(addr, opRead, false) {
		t.Fatal("download window bypassed the upload limit or blocked reads")
	}
	path.flight = 0
	for range initial * 2 {
		c.updateCapacityLocked(addr, c.uploadSize, opWrite, nil, 20*time.Millisecond)
	}
	if path.limit <= initial {
		t.Fatal("upload ACKs failed to grow upload capacity")
	}
}

// Use one client and 30 local DNS listeners for the entire download-to-upload
// handoff. Each phase has eight streams, and received payload is checked before
// counting it. Shared receive and upload limits apply across all streams.
func BenchmarkRev4DirectionalHandoff(b *testing.B) {
	for range b.N {
		benchmarkRev4DirectionalHandoff(b, DefaultLimitMbps, DefaultLimitMbps, 1<<20)
	}
}

// Exercise asymmetric limits across all eight active streams. A short
// transfer keeps this slowest-rate case practical for the packaging gate.
func BenchmarkRev4AsymmetricLimits(b *testing.B) {
	for range b.N {
		benchmarkRev4DirectionalHandoff(b, 2, 1, 1<<16)
	}
}

func benchmarkRev4DirectionalHandoff(b *testing.B, downMbps, upMbps, streamBytes int) {
	const streams = 8
	server := rev4TestServer(b)
	p := rev4TestProfile()
	p.Groups = nil
	for i := range 30 {
		delay := time.Duration(12+i%4) * time.Millisecond
		addr := testDNS(b, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
			time.Sleep(delay)
			server.ServeDNS(w, m)
		}))
		p.Groups = append(p.Groups, Group{Resolvers: []string{addr}})
	}
	c, err := NewClient(p, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	c.SetDiagnostics(false)
	if err := c.SetThroughputLimits(downMbps, upMbps); err != nil {
		b.Fatal(err)
	}
	if os.Getenv("MULTIDNS_HANDOFF_LONG") == "1" {
		streamBytes *= 2
	}

	for _, phase := range []struct {
		name string
		down bool
	}{
		{"download", true}, {"upload", false},
	} {
		limit := upMbps
		if phase.down {
			limit = downMbps
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			cancel()
			b.Fatal(err)
		}
		defer listener.Close()
		defer cancel()
		type pair struct{ tunnel, peer net.Conn }
		pairs := make([]pair, 0, streams)
		for range streams {
			tunnel, err := c.DialContext(ctx, "tcp", listener.Addr().String())
			if err != nil {
				b.Fatal(err)
			}
			defer tunnel.Close()
			peer, err := listener.Accept()
			if err != nil {
				b.Fatal(err)
			}
			defer peer.Close()
			_ = tunnel.SetDeadline(time.Now().Add(40 * time.Second))
			_ = peer.SetDeadline(time.Now().Add(40 * time.Second))
			pairs = append(pairs, pair{tunnel, peer})
		}
		before := c.Stats()
		b.Logf("%s starts with %d TX and %d RX pool credits", phase.name, c.dataCapacity(opWrite), c.dataCapacity(opRead))
		var delivered atomic.Uint64
		start := make(chan struct{})
		results := make(chan error, streams*2)
		for i, pair := range pairs {
			payload := bytes.Repeat([]byte{byte(i + 1), 0x92, 0xa2, 0x35}, streamBytes/4)
			from, to := pair.tunnel, pair.peer
			if phase.down {
				from, to = to, from
			}
			go func() {
				<-start
				_, err := io.Copy(from, bytes.NewReader(payload))
				results <- err
			}()
			go func() {
				<-start
				block := make([]byte, 4096)
				for offset := 0; offset < len(payload); offset += len(block) {
					if _, err := io.ReadFull(to, block); err != nil {
						results <- err
						return
					}
					if !bytes.Equal(block, payload[offset:offset+len(block)]) {
						results <- fmt.Errorf("corrupt %s stream at byte %d", phase.name, offset)
						return
					}
					delivered.Add(uint64(len(block)))
				}
				results <- nil
			}()
		}
		at := time.Now()
		close(start)
		for range streams * 2 {
			if err := <-results; err != nil {
				b.Fatal(phase.name, err)
			}
		}
		elapsed := time.Since(at).Seconds()
		for _, pair := range pairs {
			pair.tunnel.Close()
			pair.peer.Close()
		}
		after := c.Stats()
		rate := float64(delivered.Load()) * 8e-6 / elapsed
		b.ReportMetric(rate, phase.name+"-Mbps")
		b.ReportMetric(float64(after.Timeouts-before.Timeouts), phase.name+"-timeouts")
		b.ReportMetric(float64(after.Retries-before.Retries), phase.name+"-retries")
		b.Logf("%s %.2f Mbps, %d queries, %d waits, %d errors, final TX credits %d", phase.name, rate,
			after.Queries-before.Queries, after.Waits-before.Waits,
			after.InvalidReplies-before.InvalidReplies+after.DNSErrors-before.DNSErrors, c.dataCapacity(opWrite))
		if (rate > float64(limit)*1.01 && os.Getenv("MULTIDNS_HANDOFF_CONTROL") != "1") || delivered.Load() != uint64(streams*streamBytes) {
			b.Errorf("%s exceeded pacing ceiling or lost payload: %.2f Mbps, %d bytes", phase.name, rate, delivered.Load())
		}
	}
}

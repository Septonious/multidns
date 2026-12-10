package core

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// TestPoolBudgetScalesWithResolvers guards the resolver-scaling fix. The global
// data and read admission budgets must grow with pool size rather than saturate
// at the historical flat 512 data / 160 read ceilings that made 20 and 50
// resolvers behave identically. This is the mechanical root cause of the field
// report that extra resolvers did not raise throughput.
func TestPoolBudgetScalesWithResolvers(t *testing.T) {
	budgets := func(n int) (dataCap, readCap int) {
		res := make([]string, 0, n)
		for i := 0; i < n; i++ {
			res = append(res, fmt.Sprintf("127.0.0.1:%d", 6000+i))
		}
		p := Profile{Domain: "t.test", Key: "0123456789abcdef0123456789abcdef", Adaptive: true,
			Groups: []Group{{Name: "g", Resolvers: res}}, TimeoutMS: 150, Window: 8}
		c, e := NewClient(p, nil)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close() // closed well before maintain()'s first 2s probe tick
		return cap(c.dataSlots), cap(c.readSlots)
	}
	d8, r8 := budgets(8)
	d20, r20 := budgets(20)
	d48, r48 := budgets(48)
	t.Logf("data budget 8=%d 20=%d 48=%d; read budget 8=%d 20=%d 48=%d", d8, d20, d48, r8, r20, r48)
	if !(d8 < d20 && d20 <= d48) {
		t.Fatalf("data budget must grow with pool: 8=%d 20=%d 48=%d", d8, d20, d48)
	}
	if !(r8 < r20 && r20 <= r48) {
		t.Fatalf("read budget must grow with pool: 8=%d 20=%d 48=%d", r8, r20, r48)
	}
	// The whole point: a large pool must exceed the legacy flat ceilings so that
	// aggregate in-flight exchanges can actually use the extra resolvers.
	if d48 <= 512 || r48 <= 160 {
		t.Fatalf("large pool still capped at legacy ceiling: data=%d read=%d", d48, r48)
	}
	// Small pools keep a conservative floor rather than ballooning.
	if d8 > 1024 || r8 > 512 {
		t.Fatalf("small pool budget unexpectedly large: data=%d read=%d", d8, r8)
	}
}

// TestPoolBudgetSumsLearnedCeilings guards workstream-4 coupling: the aggregate
// budget sums each resolver's measured per-path ceiling (TXWorkers upstream,
// RXWorkers downstream). Unprobed resolvers reproduce the 64/48 heuristic;
// qualified weak resolvers tighten the budget to measured capacity so the pool
// is not over-admitted. Slots-level, no network.
func TestPoolBudgetSumsLearnedCeilings(t *testing.T) {
	res := make([]string, 0, 48)
	for i := 0; i < 48; i++ {
		res = append(res, fmt.Sprintf("127.0.0.1:%d", 6000+i))
	}
	base := func(settings map[string]ResolverSettings) (dataCap, readCap int) {
		p := Profile{Domain: "t.test", Key: "0123456789abcdef0123456789abcdef", Adaptive: true,
			Groups: []Group{{Name: "g", Resolvers: res}}, TimeoutMS: 150, Window: 8, ResolverSettings: settings}
		c, e := NewClient(p, nil)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		return cap(c.dataSlots), cap(c.readSlots)
	}
	// Unprobed: must equal the plain heuristic (64*n / 48*n within the caps).
	ud, ur := base(nil)
	if ud != min(2048, 64*48) || ur != min(1024, 48*48) {
		t.Fatalf("unprobed budget must match heuristic: data=%d read=%d", ud, ur)
	}
	// Every resolver qualified weak (TX=8, RX=6): budget drops to the measured
	// sum (48*8=384 data, 48*6=288 read), well under the unprobed sizing.
	weak := map[string]ResolverSettings{}
	for _, a := range res {
		weak[a] = ResolverSettings{MTU: 768, UploadMTU: 100, TXWorkers: 8, RXWorkers: 6}
	}
	wd, wr := base(weak)
	if wd != 384 || wr != 288 {
		t.Fatalf("qualified-weak budget must sum measured ceilings: data=%d read=%d", wd, wr)
	}
	if !(wd < ud && wr < ur) {
		t.Fatalf("measured weak pool must tighten below heuristic: weak(%d,%d) heuristic(%d,%d)", wd, wr, ud, ur)
	}
}

// TestTransmitLimitGuard verifies the new pool-wide upload guard: with no
// adjustment it permits the full hard budget, and once it has cut it caps
// admission at the reduced limit without ever exceeding the hard budget.
func TestTransmitLimitGuard(t *testing.T) {
	c := &Client{Profile: Profile{ProtocolVersion: 4, Adaptive: true}, dataSlots: make(chan struct{}, 1000)}
	if got := c.transmitLimitLocked(); got != 1000 {
		t.Fatalf("unadjusted guard must allow full hard budget, got %d", got)
	}
	c.writeGuard.limit = 200
	if got := c.transmitLimitLocked(); got != 200 {
		t.Fatalf("guard limit must bound admission, got %d", got)
	}
	c.writeGuard.limit = 5000
	if got := c.transmitLimitLocked(); got != 1000 {
		t.Fatalf("guard must never exceed the hard budget, got %d", got)
	}
	// A non-Rev4 or non-adaptive client ignores the guard entirely.
	c.Profile.ProtocolVersion = 1
	c.writeGuard.limit = 10
	if got := c.transmitLimitLocked(); got != 1000 {
		t.Fatalf("guard must not apply outside adaptive Rev4, got %d", got)
	}
}

// BenchmarkPoolScaling measures aggregate download goodput and peak concurrent
// in-flight exchanges as the resolver pool grows. It reports metrics instead of
// asserting wall-clock thresholds: loopback speed is environment dependent and
// per-path windows ramp over time, so this is measurement evidence for the
// scaling change, not a pass/fail gate. Run with -run x -bench PoolScaling.
func BenchmarkPoolScaling(b *testing.B) {
	for _, n := range []int{8, 24, 48} {
		b.Run(fmt.Sprintf("resolvers=%d", n), func(b *testing.B) {
			server, e := NewServer("t.test", "0123456789abcdef0123456789abcdef")
			if e != nil {
				b.Fatal(e)
			}
			ctx, cancel := context.WithCancel(context.Background())
			go server.Cleanup(ctx)
			defer cancel()
			var inflight, peak atomic.Int64
			forward := func() string {
				return testDNS(b, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
					cur := inflight.Add(1)
					for {
						p := peak.Load()
						if cur <= p || peak.CompareAndSwap(p, cur) {
							break
						}
					}
					time.Sleep(25 * time.Millisecond)
					server.ServeDNS(w, m)
					inflight.Add(-1)
				}))
			}
			res := make([]string, 0, n)
			for i := 0; i < n; i++ {
				res = append(res, forward())
			}
			p := Profile{Domain: server.Domain, Key: server.Key, Adaptive: true,
				Groups: []Group{{Name: "pool", Resolvers: res}}, TimeoutMS: 1000, Window: 8}
			if e := p.Validate(); e != nil {
				b.Fatal(e)
			}
			client, e := NewClient(p, nil)
			if e != nil {
				b.Fatal(e)
			}
			defer client.Close()
			payload := bytes.Repeat([]byte("multidns-scaling"), 64*1024/16) // 64 KiB
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Write(payload)
			}))
			defer target.Close()
			transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return client.DialContext(ctx, network, address)
			}, MaxConnsPerHost: 64, MaxIdleConnsPerHost: 64}
			defer transport.CloseIdleConnections()
			hc := &http.Client{Transport: transport, Timeout: 30 * time.Second}
			var down atomic.Int64
			b.ResetTimer()
			deadline := time.Now().Add(6 * time.Second)
			var wg sync.WaitGroup
			for i := 0; i < 32; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for time.Now().Before(deadline) {
						resp, err := hc.Get(target.URL)
						if err != nil {
							return
						}
						nn, _ := io.Copy(io.Discard, resp.Body)
						resp.Body.Close()
						down.Add(nn)
					}
				}()
			}
			wg.Wait()
			b.StopTimer()
			mbps := float64(down.Load()) * 8 / 1e6 / 6
			b.ReportMetric(mbps, "Mbps")
			b.ReportMetric(float64(peak.Load()), "peak-inflight")
			b.ReportMetric(float64(cap(client.dataSlots)), "data-budget")
			b.ReportMetric(float64(cap(client.readSlots)), "read-budget")
		})
	}
}

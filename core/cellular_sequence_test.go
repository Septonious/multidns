package core

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// Local-only stress scenario for the in-app HTTP measurement implementation.
// The optional shared impairments are artificial, independent of any specific network.
func TestRev4CellularSequence(t *testing.T) {
	if os.Getenv("MULTIDNS_CELLULAR_SEQUENCE") != "1" {
		t.Skip("opt-in full-size HTTPS transfers on loopback")
	}
	var tx, rx, base atomic.Int64
	target := cloudflareSpeed
	payload := make([]byte, target.chunk)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			n, err := io.Copy(io.Discard, r.Body)
			if err != nil || n != int64(len(payload)) {
				w.WriteHeader(400)
				return
			}
			tx.Add(n)
			w.WriteHeader(200)
		} else {
			n, _ := w.Write(payload)
			rx.Add(int64(n))
		}
	}))
	defer server.Close()
	defer server.CloseClientConnections()
	routes := rev4TestProfile()
	routes.Domain = "t.test"
	routes.Groups = nil
	backend := rev4TestServer(t)
	correlated := os.Getenv("MULTIDNS_SHARED_DELAY") == "1"
	for i := range 38 {
		var count atomic.Uint64
		addr := testDNS(t, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
			n := count.Add(1)
			if at := base.Load(); at > 0 && correlated {
				ms := (time.Now().UnixMilli() - at) % 5000
				// All paths experience one 850 ms delay spike per 5s with a brief
				// loss of about one in twelve large requests during that interval.
				if ms >= 2300 && ms < 3150 {
					if len(m.Question[0].Name) > 170 && (n+uint64(i))%12 == 0 {
						return
					}
					time.Sleep(65 * time.Millisecond)
				}
			}
			fieldCellularReply(backend, i, n, w, m)
		}))
		routes.Groups = append(routes.Groups, Group{Resolvers: []string{addr}})
	}
	c, err := NewClient(routes, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetBearer("cellular")
	if err := c.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	target.address = server.Listener.Addr().String()
	target.tlsConfig = &tls.Config{RootCAs: server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	c.SetDiagnostics(true)
	for _, direction := range []string{"upload", "download", "upload"} {
		tx.Store(0)
		rx.Store(0)
		base.Store(time.Now().UnixMilli())
		start := c.Stats()
		r := c.measureSpeed(context.Background(), direction, target, func(SpeedTestResult) {})
		base.Store(0)
		after := c.Stats()
		if r.State != "done" || r.Bytes != 16_000_000 || r.ProbeCount < 2 || len(r.CompletionMS) != target.requests ||
			direction == "upload" && tx.Load() != int64(r.Bytes) || direction == "download" && rx.Load() != int64(r.Bytes) {
			t.Fatal(r, tx.Load(), rx.Load())
		}
		c.adaptiveMu.Lock()
		limit, cuts := c.transmitLimitLocked(), c.writeGuard.cuts
		c.adaptiveMu.Unlock()
		t.Logf("%s completion times (ms) %v", direction, r.CompletionMS)
		t.Logf("%s shared=%t %s %.2f Mbps, tx %d rx %d, p95 %.1f ms jitter %.1f ms samples %d missed %d timeouts %d retries %d TX limit %d cumulative cuts %d", TransportVersion, correlated, direction, r.Mbps, tx.Load(), rx.Load(), r.LoadedP95MS, r.JitterMS, r.ProbeCount, r.Missed, after.Timeouts-start.Timeouts, after.Retries-start.Retries, limit, cuts)
	}
}

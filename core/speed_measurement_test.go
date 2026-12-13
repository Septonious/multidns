package core

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func speedFixture(t testing.TB, handler http.HandlerFunc) (*Client, speedTarget) {
	t.Helper()
	c := fieldClient(t, testDNS(t, rev4TestServer(t)))
	endpoint := httptest.NewTLSServer(handler)
	t.Cleanup(endpoint.Close)
	roots := endpoint.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	return c, speedTarget{address: endpoint.Listener.Addr().String(), tlsConfig: &tls.Config{RootCAs: roots}, chunk: 16384, requests: 4, workers: 2}
}

func TestRev4SpeedBothDirections(t *testing.T) {
	var received, sent atomic.Int64
	c, target := speedFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/__up":
			n, err := io.Copy(io.Discard, r.Body)
			if err != nil || n != 16384 {
				w.WriteHeader(400)
				return
			}
			received.Add(n)
			w.WriteHeader(204)
		case r.Method == "GET" && r.URL.RequestURI() == "/__down?bytes=16384":
			n, _ := w.Write(make([]byte, 16384))
			sent.Add(int64(n))
		default:
			w.WriteHeader(400)
		}
	})
	for _, d := range []string{"upload", "download"} {
		c.SetDiagnostics(d == "upload")
		before := c.Stats()
		last := 0
		ctx, stop := context.WithTimeout(context.Background(), 12*time.Second)
		result := c.measureSpeed(ctx, d, target, func(progress SpeedTestResult) {
			if progress.Direction != d || progress.Bytes < last {
				t.Error("wrong progress", progress)
			}
			last = progress.Bytes
		})
		stop()
		if result.State != "done" || result.Bytes != 65536 || last != 65536 || result.Mbps <= 0 || result.BaselineMS == 0 || result.Mbps != float64(result.Bytes)*8/1e6/result.Elapsed {
			t.Fatalf("%s: %+v", d, result)
		}
		times := result.CompletionMS
		if d == "upload" {
			if len(times) != target.requests || !slices.IsSorted(times) || times[len(times)-1] != int64(result.Elapsed*1000) {
				t.Fatal("incorrect completion times", times)
			}
		} else if times != nil {
			t.Fatal("recorded timings with diagnostics disabled")
		}
		after := c.Stats()
		if d == "download" && (sent.Load() != 65536 || after.Downloaded-before.Downloaded < 65536) || d == "upload" && (received.Load() != 65536 || after.Uploaded-before.Uploaded < 65536) {
			t.Fatalf("test did not cross tunnel: %s %d %d", d, sent.Load(), received.Load())
		}
	}
}

func TestRev4SpeedFailureAndCancel(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	c, target := speedFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			io.Copy(io.Discard, r.Body)
			w.WriteHeader(429)
			return
		}
		if r.URL.Query().Get("bytes") == "16384" {
			w.Write([]byte("short"))
			return
		}
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
	})
	defer close(release)
	target.workers, target.requests = 1, 1
	ignore := func(SpeedTestResult) {}
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	for _, d := range []string{"download", "upload"} {
		if result := c.measureSpeed(ctx, d, target, ignore); result.State != "failed" || result.Mbps != 0 || result.Bytes != 0 {
			t.Fatal(result)
		}
	}
	target.chunk = 1024
	done := make(chan SpeedTestResult, 1)
	go func() { done <- c.measureSpeed(ctx, "download", target, ignore) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("no request")
	}
	stop()
	select {
	case result := <-done:
		if result.State != "stopped" || result.Mbps != 0 {
			t.Fatal(result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel stuck")
	}
}

func TestSpeedRejectsDirectAndBlocked(t *testing.T) {
	for _, action := range []string{"direct", "block"} {
		p := rev4TestProfile("127.0.0.1:53")
		p.DefaultAction = action
		c, err := NewClient(p, nil)
		if err != nil {
			t.Fatal(err)
		}
		r := c.RunSpeedTest(context.Background(), "upload", func(SpeedTestResult) { t.Error("unexpected traffic") })
		c.Close()
		if r.State != "failed" || c.Stats().Queries != 0 {
			t.Fatal(r)
		}
	}
}

func TestSpeedProbeMetrics(t *testing.T) {
	if p, j := probeMetrics([]float64{25, 15, 35, 20}); p != 35 || j != 15 {
		t.Fatal(p, j)
	}
}

// Exercise the entire field-test size against a loopback HTTPS peer on demand.
// Ordinary CI uses the short fixtures above.
func BenchmarkRev4SpeedTest(b *testing.B) {
	for _, d := range []string{"upload", "download"} {
		b.Run(d, func(b *testing.B) {
			var bytes atomic.Int64
			target := cloudflareSpeed
			payload := make([]byte, target.chunk)
			c, local := speedFixture(b, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					n, err := io.Copy(io.Discard, r.Body)
					if err != nil || n != int64(len(payload)) {
						w.WriteHeader(400)
						return
					}
					bytes.Add(n)
					w.WriteHeader(200)
				} else {
					n, _ := w.Write(payload)
					bytes.Add(int64(n))
				}
			})
			target.address, target.tlsConfig = local.address, local.tlsConfig
			for range b.N {
				bytes.Store(0)
				r := c.measureSpeed(context.Background(), d, target, func(SpeedTestResult) {})
				if r.State != "done" || int64(r.Total) != bytes.Load() || r.Bytes != 16_000_000 || r.ProbeCount < 2 {
					b.Fatal(r, bytes.Load())
				}
				b.Logf("%s %.2f Mbps, %d confirmed bytes, %d loaded probes", d, r.Mbps, r.Bytes, r.ProbeCount)
			}
		})
	}
}

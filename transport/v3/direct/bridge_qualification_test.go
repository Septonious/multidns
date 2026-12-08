package direct

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const fixtureSize = 2 * 1024 * 1024

// The fixture is a local application, not a network emulator. Independent
// commands let the tests distinguish upload receipts from download delivery.
func startService(t *testing.T, data []byte) (string, func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer workers.Wait()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer c.Close()
				stop := context.AfterFunc(ctx, func() { c.Close() })
				defer stop()
				_ = c.SetDeadline(time.Now().Add(20 * time.Second))
				var op [1]byte
				if _, err := io.ReadFull(c, op[:]); err != nil {
					return
				}
				switch op[0] {
				case 'U':
					hash := sha256.New()
					buf := make([]byte, 8192)
					remaining := len(data)
					for remaining > 0 {
						n, err := io.ReadFull(c, buf[:min(len(buf), remaining)])
						if err != nil {
							return
						}
						hash.Write(buf[:n])
						remaining -= n
						time.Sleep(2 * time.Millisecond)
					}
					var extra [1]byte
					if n, err := c.Read(extra[:]); n != 0 || err != io.EOF {
						return
					}
					_, _ = c.Write(hash.Sum(nil))
				case 'D':
					for offset := 0; offset < len(data); offset += 8192 {
						if _, err := c.Write(data[offset:min(offset+8192, len(data))]); err != nil {
							return
						}
						time.Sleep(2 * time.Millisecond)
					}
				case 'P':
					for {
						if _, err := io.ReadFull(c, op[:]); err != nil {
							return
						}
						time.Sleep(30 * time.Millisecond)
						if _, err := c.Write(op[:]); err != nil {
							return
						}
					}
				case 'S':
					// A stalled service holds the connection until shutdown.
					<-ctx.Done()
				}
			}()
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			l.Close()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("fixture service failed to stop")
			}
		})
	}
	t.Cleanup(stop)
	return l.Addr().String(), stop
}

func bridgeFixture(t *testing.T, data []byte) (string, *tls.Config, *Server, func()) {
	t.Helper()
	target, _ := startService(t, data)
	var server atomic.Pointer[Server]
	ep, cfg, s, stop := fixture(t, 16, func(ctx context.Context, c *tls.Conn) error {
		return server.Load().BridgeFixed(ctx, c, target)
	})
	server.Store(s)
	return ep, cfg, s, stop
}

func dialFixture(t *testing.T, ep string, cfg *tls.Config, op byte) *tls.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, ep, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte{op}); err != nil {
		t.Fatal(err)
	}
	return c
}

func waitInactive(t *testing.T, s *Server) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for s.Snapshot().Active != 0 {
		if time.Now().After(deadline) {
			t.Fatal("connections not reclaimed", s.Snapshot())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func runPhase(t *testing.T, ep string, cfg *tls.Config, data []byte, upload bool) {
	t.Helper()
	op := byte('D')
	if upload {
		op = 'U'
	}
	conns := make([]*tls.Conn, 4)
	for i := range conns {
		conns[i] = dialFixture(t, ep, cfg, op)
	}
	ping := dialFixture(t, ep, cfg, 'P')
	defer ping.Close()
	expected := sha256.Sum256(data)
	errs := make(chan error, len(conns))
	start := time.Now()
	for _, conn := range conns {
		go func(c *tls.Conn) {
			defer c.Close()
			if upload {
				if _, err := io.Copy(c, bytes.NewReader(data)); err != nil {
					errs <- err
					return
				}
				if err := c.CloseWrite(); err != nil {
					errs <- err
					return
				}
				receipt, err := io.ReadAll(io.LimitReader(c, sha256.Size+1))
				if err == nil && !bytes.Equal(receipt, expected[:]) {
					err = errors.New("destination digest mismatch")
				}
				errs <- err
				return
			}
			if err := c.CloseWrite(); err != nil {
				errs <- err
				return
			}
			received, err := io.ReadAll(io.LimitReader(c, int64(len(data)+1)))
			if err == nil && !bytes.Equal(received, data) {
				err = errors.New("download byte mismatch")
			}
			errs <- err
		}(conn)
	}

	// Echo samples are collected only while the workload is still active.
	var samples []time.Duration
	completed := 0
	var lastCompletion time.Time
	for completed < len(conns) {
		select {
		case err := <-errs:
			if err != nil {
				t.Fatal(err)
			}
			completed++
			lastCompletion = time.Now()
		default:
			at := time.Now()
			if _, err := ping.Write([]byte{0x42}); err != nil {
				t.Fatal(err)
			}
			var reply [1]byte
			if _, err := io.ReadFull(ping, reply[:]); err != nil || reply[0] != 0x42 {
				t.Fatal("interactive echo", reply, err)
			}
			samples = append(samples, time.Since(at))
		}
	}
	seconds := lastCompletion.Sub(start).Seconds()
	mbps := float64(len(data)*len(conns)) * 8 / seconds / 1e6
	if len(samples) < 5 {
		t.Fatal("insufficient loaded echo samples", len(samples))
	}
	var total time.Duration
	for _, rtt := range samples {
		total += rtt
	}
	mean := total / time.Duration(len(samples))
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p95 := samples[(95*len(samples)+99)/100-1]
	p99 := samples[(99*len(samples)+99)/100-1]
	t.Logf("fixed bridge %c: %.3f Mbps, mean=%s p95=%s p99=%s max=%s samples=%d",
		op, mbps, mean, p95, p99, samples[len(samples)-1], len(samples))
	if mbps < 1.5 || mean >= 100*time.Millisecond || p95 >= 150*time.Millisecond {
		t.Fatal("controlled phase qualification failed")
	}
	if err := ping.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, ping); err != nil {
		t.Fatal(err)
	}
}

func TestFixedBridgeTransitions(t *testing.T) {
	data := bytes.Repeat([]byte{0x29, 0x74, 0xce, 0x11}, fixtureSize/4)
	ep, cfg, s, stop := bridgeFixture(t, data)
	runPhase(t, ep, cfg, data, false)
	waitInactive(t, s)
	runPhase(t, ep, cfg, data, true)
	waitInactive(t, s)
	time.Sleep(50 * time.Millisecond)
	runPhase(t, ep, cfg, data, false)
	waitInactive(t, s)
	got := s.Snapshot()
	if got.ToService < uint64(4*len(data)) || got.FromService < uint64(8*len(data)) {
		t.Fatal("socket counters missing", got)
	}
	if got.Failed != 0 || got.Cancelled != 0 || got.IdleExpired != 0 {
		t.Fatal("unexpected bridge termination", got)
	}
	if got.Accepted != got.Rejected+got.Completed+got.Failed+got.Cancelled+got.IdleExpired {
		t.Fatal("connection accounting mismatch", got)
	}
	stop()
}

func TestFixedBridgeShutdownWithStalledService(t *testing.T) {
	data := []byte{1}
	ep, cfg, s, stop := bridgeFixture(t, data)
	stalled := dialFixture(t, ep, cfg, 'S')
	ping := dialFixture(t, ep, cfg, 'P')
	if _, err := ping.Write([]byte{9}); err != nil {
		t.Fatal(err)
	}
	var buf [1]byte
	if _, err := io.ReadFull(ping, buf[:]); err != nil || buf[0] != 9 {
		t.Fatal("stalled connection blocked independent echo", err)
	}
	stop()
	got := s.Snapshot()
	if got.Active != 0 || got.Cancelled != 2 || got.Failed != 0 {
		t.Fatal(fmt.Sprintf("shutdown accounting: %+v", got))
	}
	_ = stalled.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := stalled.Read(buf[:]); err == nil {
		t.Fatal("stalled connection remained open")
	}
}

func TestAuthenticationConfigurationCannotDowngrade(t *testing.T) {
	server, client := certificates(t)
	server.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return &tls.Config{ClientAuth: tls.NoClientCert}, nil
	}
	if _, err := NewServer(server, 2, echo); err == nil {
		t.Fatal("callback could replace verified client policy")
	}
	client.MaxVersion = tls.VersionTLS12
	if _, err := Dial(context.Background(), "127.0.0.1:1", client, nil); err == nil {
		t.Fatal("TLS downgrade accepted")
	}
}

func TestStalledBridgeExpiresWithoutStoppingActiveStream(t *testing.T) {
	target, _ := startService(t, []byte{1})
	var server atomic.Pointer[Server]
	ep, cfg, s, _ := fixture(t, 4, func(ctx context.Context, c *tls.Conn) error {
		return server.Load().BridgeFixedWithIdleTimeout(ctx, c, target, 350*time.Millisecond)
	})
	server.Store(s)
	stalled := dialFixture(t, ep, cfg, 'S')
	ping := dialFixture(t, ep, cfg, 'P')
	defer ping.Close()
	for i := 0; i < 12; i++ {
		if _, err := ping.Write([]byte{7}); err != nil { t.Fatal(err) }
		var b [1]byte
		if _, err := io.ReadFull(ping, b[:]); err != nil || b[0] != 7 { t.Fatal("active stream interrupted", err) }
		time.Sleep(20*time.Millisecond)
	}
	_ = stalled.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := stalled.Read(make([]byte,1)); err == nil { t.Fatal("idle stream still open") }
	deadline := time.Now().Add(time.Second)
	for s.Snapshot().IdleExpired == 0 && time.Now().Before(deadline) { time.Sleep(5*time.Millisecond) }
	got := s.Snapshot()
	if got.IdleExpired != 1 || got.Active != 1 || got.Failed != 0 { t.Fatal("incorrect expiry accounting", got) }
	if err := ping.CloseWrite(); err != nil { t.Fatal(err) }
	if _, err := io.Copy(io.Discard,ping); err != nil { t.Fatal(err) }
	waitInactive(t,s)
}

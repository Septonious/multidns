// Package direct provides authenticated streams to an explicitly configured
// application endpoint. It is not a DNS carrier and does not discover relays.
package direct

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const ALPN = "multidns-direct/3"
const Version = "3.0.0-dev"

const DefaultIdleTimeout = 60 * time.Second

var ErrIdleTimeout = errors.New("direct stream idle timeout")

type Snapshot struct {
	Accepted uint64
	Rejected uint64
	Authenticated uint64
	Completed uint64
	Failed uint64
	Cancelled uint64
	IdleExpired uint64
	Active int64
	ToService uint64
	FromService uint64
}

type Server struct {
	config *tls.Config
	slots chan struct{}
	handler func(context.Context, *tls.Conn) error
	accepted, rejected, authenticated, completed, failed, cancelled atomic.Uint64
	idleExpired atomic.Uint64
	active atomic.Int64
	toService, fromService atomic.Uint64
}

func NewServer(config *tls.Config, limit int, handler func(context.Context, *tls.Conn) error) (*Server, error) {
	if config == nil || config.ClientAuth != tls.RequireAndVerifyClientCert || config.ClientCAs == nil || len(config.Certificates) == 0 {
		return nil, errors.New("mutual TLS server certificate and client CA required")
	}
	if config.GetConfigForClient != nil || (config.MaxVersion != 0 && config.MaxVersion < tls.VersionTLS13) {
		return nil, errors.New("server TLS configuration must preserve verified client authentication and TLS 1.3")
	}
	if limit < 1 || limit > 256 || handler == nil {
		return nil, errors.New("invalid connection limit or service")
	}
	cfg := config.Clone()
	cfg.MinVersion = tls.VersionTLS13
	cfg.NextProtos = []string{ALPN}
	// Disable resumption to ensure every connection is independently verified.
	cfg.SessionTicketsDisabled = true
	return &Server{config: cfg, slots: make(chan struct{}, limit), handler: handler}, nil
}

func (s *Server) Snapshot() Snapshot {
	return Snapshot{
		Accepted: s.accepted.Load(), Rejected: s.rejected.Load(),
		Authenticated: s.authenticated.Load(), Completed: s.completed.Load(),
		Failed: s.failed.Load(), Cancelled: s.cancelled.Load(), IdleExpired: s.idleExpired.Load(), Active: s.active.Load(),
		ToService: s.toService.Load(), FromService: s.fromService.Load(),
	}
}

// Serve owns the listener. Cancellation closes all accepted connections and
// joins their handlers. Handlers must obey context and socket cancellation.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer func() {
		cancel()
		stop()
		_ = listener.Close()
		workers.Wait()
	}()
	for {
		raw, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil { return nil }
			return err
		}
		s.accepted.Add(1)
		select {
		case s.slots <- struct{}{}:
		default:
			s.rejected.Add(1)
			_ = raw.Close()
			continue
		}
		s.active.Add(1)
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-s.slots; s.active.Add(-1) }()
			defer raw.Close()
			stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
			defer stop()
			conn := tls.Server(raw, s.config)
			handshake, done := context.WithTimeout(ctx, 5*time.Second)
			err := conn.HandshakeContext(handshake)
			done()
			if err != nil || conn.ConnectionState().NegotiatedProtocol != ALPN {
				s.rejected.Add(1)
				return
			}
			s.authenticated.Add(1)
			err = s.handler(ctx, conn)
			switch {
			case err == nil:
				s.completed.Add(1)
			case ctx.Err() != nil:
				s.cancelled.Add(1)
			case errors.Is(err, ErrIdleTimeout):
				s.idleExpired.Add(1)
			default:
				s.failed.Add(1)
			}
		}()
	}
}

// Dial uses standard TLS authentication; there is no second encrypted frame
// format. The supplied context governs establishment, not the stream lifetime.
func Dial(ctx context.Context, endpoint string, config *tls.Config, dialer *net.Dialer) (*tls.Conn, error) {
	if config == nil || config.InsecureSkipVerify || config.ServerName == "" ||
		config.RootCAs == nil || len(config.Certificates) == 0 {
		return nil, errors.New("verified server name, CA and client certificate required")
	}
	if config.MaxVersion != 0 && config.MaxVersion < tls.VersionTLS13 {
		return nil, errors.New("TLS 1.3 required")
	}
	cfg := config.Clone()
	cfg.MinVersion = tls.VersionTLS13
	cfg.NextProtos = []string{ALPN}
	if dialer == nil { dialer = &net.Dialer{Timeout: 5*time.Second} }
	raw, err := dialer.DialContext(ctx, "tcp", endpoint)
	if err != nil { return nil, err }
	conn := tls.Client(raw, cfg)
	handshake, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := conn.HandshakeContext(handshake); err != nil {
		_ = raw.Close()
		return nil, err
	}
	if conn.ConnectionState().NegotiatedProtocol != ALPN {
		_ = raw.Close()
		return nil, fmt.Errorf("direct carrier protocol mismatch")
	}
	return conn, nil
}

type countedWriter struct {
	writer io.Writer
	counter *atomic.Uint64
	progress func()
}
func (w countedWriter) Write(p []byte) (int,error) {
	n, err := w.writer.Write(p)
	if n > 0 {
		w.counter.Add(uint64(n))
		w.progress()
	}
	return n,err
}

// BridgeFixed connects a verified stream to one configured loopback service.
// The client never supplies a destination. Counters are socket-write receipts,
// not proof that the destination application processed the bytes.
func (s *Server) BridgeFixed(ctx context.Context, conn *tls.Conn, target string) error {
	return s.BridgeFixedWithIdleTimeout(ctx, conn, target, DefaultIdleTimeout)
}

// BridgeFixedWithIdleTimeout bounds the time without successful socket writes.
// This also bounds stalls during a half-close; it is not an application receipt.
func (s *Server) BridgeFixedWithIdleTimeout(ctx context.Context, conn *tls.Conn, target string, idle time.Duration) error {
	if idle <= 0 { return errors.New("positive idle timeout required") }
	host, _, err := net.SplitHostPort(target)
	if err != nil { return err }
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return errors.New("fixed service must be a literal loopback address")
	}
	dialer := net.Dialer{Timeout: 5*time.Second}
	raw, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil { return err }
	defer raw.Close()
	return bridge(ctx, conn, raw, &s.toService, &s.fromService, idle)
}

func bridge(parent context.Context, a, b net.Conn, to, from *atomic.Uint64, idle time.Duration) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	stop := context.AfterFunc(ctx, func() { _ = a.Close(); _ = b.Close() })
	defer stop()
	start := time.Now()
	var last atomic.Int64
	progress := func() {
		now := time.Since(start).Nanoseconds()
		for old := last.Load(); now > old; old = last.Load() {
			if last.CompareAndSwap(old, now) { break }
		}
	}
	watchDone := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(watchDone)
		timer := time.NewTimer(idle)
		defer timer.Stop()
		for {
			select {
			case <-finished: return
			case <-ctx.Done(): return
			case <-timer.C:
				remaining := idle - (time.Since(start) - time.Duration(last.Load()))
				if remaining <= 0 { cancel(ErrIdleTimeout); return }
				timer.Reset(remaining)
			}
		}
	}()
	defer func() { close(finished); <-watchDone }()
	done := make(chan error, 2)
	copyHalf := func(dst, src net.Conn, counter *atomic.Uint64) {
		_, err := io.Copy(countedWriter{dst, counter, progress}, src)
		if err == nil {
			if half, ok := dst.(interface{ CloseWrite() error }); ok {
				err = half.CloseWrite()
			} else { err = errors.New("connection lacks half-close") }
		}
		done <- err
	}
	go copyHalf(b, a, to)
	go copyHalf(a, b, from)
	first := <-done
	if first != nil { _ = a.Close(); _ = b.Close() }
	second := <-done
	if cause := context.Cause(ctx); cause != nil { return cause }
	if first != nil { return first }
	return second
}

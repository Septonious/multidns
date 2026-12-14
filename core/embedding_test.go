package core

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestRev4EmbeddingLifecycle(t *testing.T) {
	addr := testDNS(t, rev4TestServer(t))
	p := rev4TestProfile(addr)
	p.Pool = []string{addr}
	p.Rules = []Rule{{Domain: "test.invalid", Action: "block"}}
	p.Apps = []string{"fixture"}
	p.ResolverSettings = map[string]ResolverSettings{addr: {TXWorkers: 3}}
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := NewRev4Client(parent, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p.Pool[0], p.Groups[0].Resolvers[0], p.Rules[0].Action, p.Apps[0] = "changed", "changed", "direct", "changed"
	delete(p.ResolverSettings, addr)
	if c.Profile.Pool[0] != addr || c.Profile.Groups[0].Resolvers[0] != addr || c.Profile.Rules[0].Action != "block" || c.Profile.Apps[0] != "fixture" || c.Profile.ResolverSettings[addr].TXWorkers != 3 {
		t.Fatal("client retained caller-owned profile")
	}
	if !c.Profile.Automatic || c.Profile.GroupSize != 2 || c.DiagnosticsEnabled() {
		t.Fatal("unexpected embedding defaults")
	}
	c.socketsMu.Lock()
	sockets := make([]*resolverSocket, 0, len(c.sockets))
	for _, socket := range c.sockets {
		sockets = append(sockets, socket)
	}
	c.socketsMu.Unlock()
	if len(sockets) == 0 {
		t.Fatal("missing discovery socket")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	stopped := make(chan error, 1)
	go func() { stopped <- c.ServeSOCKS(listener) }()
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = conn.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	var response [2]byte
	if _, err = io.ReadFull(conn, response[:]); err != nil || response != [2]byte{5, 0} {
		t.Fatal("SOCKS greeting", response, err)
	}
	cancel()
	select {
	case err := <-stopped:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("listener survived cancellation")
	}
	for _, socket := range sockets {
		select {
		case <-socket.done:
		case <-time.After(time.Second):
			t.Fatal("resolver socket survived cancellation")
		}
	}
	if _, err = conn.Read(response[:]); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("proxy survived cancellation: %v", err)
	}
	c.Close()
	if _, err = c.DialContext(context.Background(), "tcp", "localhost:80"); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}

func TestRev4EmbeddingStreamLimit(t *testing.T) {
	c := fieldClient(t, "127.0.0.1")
	ctx := context.Background()
	for _, addr := range []string{"host:0", "host:65536", "host:bad", ":80", strings.Repeat("x", 140) + ":80"} {
		var ae *net.AddrError
		if _, err := c.DialContext(ctx, "tcp", addr); !errors.As(err, &ae) {
			t.Fatal(addr, err)
		}
	}
	if c.next.Load() != 0 {
		t.Fatal("invalid address consumed a stream")
	}
	c.next.Store(65534)
	type result struct {
		id  uint32
		err error
	}
	results := make(chan result, 32)
	for range cap(results) {
		go func() { id, err := c.nextStreamID(); results <- result{id, err} }()
	}
	var successes int
	for range cap(results) {
		r := <-results
		if r.err == nil && r.id == 65535 {
			successes++
			continue
		}
		if !errors.Is(r.err, ErrSessionExpired) || r.id != 0 {
			t.Fatalf("invalid result %+v", r)
		}
	}
	if successes != 1 {
		t.Fatalf("last ID used %d times", successes)
	}
	if _, err := c.DialContext(ctx, "tcp", "localhost:80"); !errors.Is(err, ErrSessionExpired) {
		t.Fatal(err)
	}
	if _, _, err := c.makeRPC(ctx, &frame{Stream: 65536}); !errors.Is(err, ErrSessionExpired) {
		t.Fatal(err)
	}
}

func TestRev4EmbeddingDeadlineRecovery(t *testing.T) {
	c := fieldClient(t, testDNS(t, rev4TestServer(t)))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dst := echoTCP(t)
	conn, err := c.DialContext(ctx, "tcp", dst)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cancel()
	if conn.RemoteAddr().String() != dst || conn.RemoteAddr().Network() != "tcp" {
		t.Fatal(conn.RemoteAddr())
	}
	s := conn.(*Conn)
	pending := make(chan error, 1)
	go func() { _, err := conn.Read(make([]byte, 1)); pending <- err }()
	until := time.Now().Add(time.Second)
	for {
		s.readDeadline.mu.Lock()
		waiting := s.readDeadline.cancel != nil
		s.readDeadline.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(until) {
			t.Fatal("read never blocked")
		}
		time.Sleep(time.Millisecond)
	}
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-pending:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending read ignored deadline")
	}
	if err := conn.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := conn.Write([]byte("dropped")); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(n, err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	var buf [2]byte
	if _, err := io.ReadFull(conn, buf[:]); err != nil || string(buf[:]) != "ok" {
		t.Fatalf("echo after expiry: %q, %v", buf, err)
	}
	if err := s.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write([]byte("after")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}

func TestRev4EmbeddingDatagramTimeout(t *testing.T) {
	for _, split := range []int{2, 5} {
		rx, tx := net.Pipe()
		d := &datagramConn{Conn: rx}
		data := []byte{0, 0, 0, 3, 'a', 'b', 'c'}
		go func() {
			defer tx.Close()
			tx.Write(data[:split])
			rx.SetReadDeadline(time.Now())
			tx.Write(data[split:])
		}()
		var buf [3]byte
		if _, err := d.Read(buf[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
		d.SetReadDeadline(time.Now().Add(time.Second))
		if n, err := d.Read(buf[:]); n != 3 || err != nil || string(buf[:]) != "abc" {
			t.Fatalf("split %d: %q, %v", split, buf, err)
		}
		d.Close()
	}
}

func TestRev4EmbeddingRequiresRev4(t *testing.T) {
	p := rev4TestProfile("127.0.0.1")
	p.ProtocolVersion = 1
	if _, err := NewRev4Client(context.Background(), p, nil); err == nil {
		t.Fatal("legacy profile accepted")
	}
	if _, err := BuildImportLink(p); !errors.Is(err, ErrImportLink) {
		t.Fatal("legacy link accepted")
	}
	p.ProtocolVersion = 4
	link, err := BuildImportLink(p)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, ImportLinkScheme))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{string(raw) + " {}", strings.ReplaceAll(string(raw), "127.0.0.1", "invalid-resolver")} {
		if _, err := ParseImportLink(ImportLinkScheme + base64.RawURLEncoding.EncodeToString([]byte(bad))); err != ErrImportLink {
			t.Fatal("malformed link was accepted or error contained details")
		}
	}
}

func TestRev4EmbeddingWriteInterrupted(t *testing.T) {
	server := rev4TestServer(t)
	var pause atomic.Bool
	dropped := make(chan struct{}, 1)
	addr := testDNS(t, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
		if pause.Load() {
			select {
			case dropped <- struct{}{}:
			default:
			}
			return
		}
		server.ServeDNS(w, m)
	}))
	c := fieldClient(t, addr)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := c.DialContext(ctx, "tcp", echoTCP(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	pause.Store(true)
	pending := make(chan error, 1)
	go func() { _, err := conn.Write([]byte("pending")); pending <- err }()
	// Wait for the write to enter admission, independently of other traffic.
	until := time.After(2 * time.Second)
	for {
		select {
		case <-until:
			t.Fatal("write did not reach resolver")
		case <-dropped:
			if c.transportSample().TXQueries != 0 {
				goto sent
			}
		}
	}
sent:
	if err := conn.SetWriteDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-pending:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending write ignored deadline")
	}
	pause.Store(false)
	if err := conn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if n, err := conn.Write([]byte("gap")); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write continued after uncertain delivery: %d %v", n, err)
	}
}

func TestRev4EmbeddingRecorderShutdown(t *testing.T) {
	c := fieldClient(t, "127.0.0.1")
	r := NewDiagnosticsRecorder(2)
	done := make(chan struct{})
	go func() { defer close(done); r.Run(context.Background(), c) }()
	until := time.Now().Add(2 * time.Second)
	for len(r.ExportSamples(c)) == 0 {
		if time.Now().After(until) {
			t.Fatal("no transport sample")
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sampler outlived client")
	}
}

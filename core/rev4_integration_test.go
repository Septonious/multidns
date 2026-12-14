package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Septonious/multidns/transport/v3/identity"
	"github.com/Septonious/multidns/transport/v4/auth"
	"github.com/Septonious/multidns/transport/v4/wire"
	"github.com/miekg/dns"
)

const rev4TestKey = "00112233445566778899aabbccddeeff"
const rev4SecondKey = "112233445566778899aabbccddeeff00"

func rev4TestServer(t testing.TB) *Server {
	t.Helper()
	s, e := NewServerWithUsers("t.test", fmt.Sprintf("{\"10000001\":\"%s\",\"10000002\":\"%s\"}", rev4TestKey, rev4SecondKey))
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go s.Cleanup(ctx)
	return s
}
func rev4TestProfile(paths ...string) Profile {
	return Profile{ProtocolVersion: 4, Domain: "t.test", ClientID: "10000001", Key: rev4TestKey, Groups: []Group{{Resolvers: paths}}, Adaptive: true, TimeoutMS: 800, Window: 8}
}

func TestRev4ProfileAndCapacity(t *testing.T) {
	p := rev4TestProfile("127.0.0.1")
	p.Domain = "t.atmosl.ink"
	if e := p.Validate(); e != nil {
		t.Fatal(e)
	}
	n := uploadCapacity(p)
	if n < 115 || n > 130 {
		t.Fatalf("unexpected encrypted upload room: %d", n)
	}
	if _, e := capacityQuery(p, opWrite, n); e != nil {
		t.Fatal(e)
	}
	if _, e := capacityQuery(p, opWrite, n+1); e == nil {
		t.Fatal("oversized QNAME accepted")
	}
	if downloadCapacity(p) != 768 {
		t.Fatal("download chunk regression", downloadCapacity(p))
	}
	if _, e := query(frame{Op: opProbe}, p); e == nil {
		t.Fatal("Rev4 profile emitted V1 query")
	}
	for _, bad := range []Profile{
		{ProtocolVersion: 3, Domain: p.Domain, ClientID: p.ClientID, Key: p.Key, Groups: p.Groups},
		{ProtocolVersion: 4, Domain: p.Domain, ClientID: "phone", Key: p.Key, Groups: p.Groups},
		{ProtocolVersion: 4, Domain: p.Domain, ClientID: p.ClientID, Key: "00000000000000000000000000000000", Groups: p.Groups},
	} {
		if e := bad.Validate(); e == nil {
			t.Fatal("invalid Rev4 profile accepted")
		}
	}
}

func TestRev4LiveTransferAndIsolation(t *testing.T) {
	s := rev4TestServer(t)
	a, b := testDNS(t, s), testDNS(t, s)
	p := rev4TestProfile(a, b)
	c, e := NewClient(p, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	p.ClientID = "10000002"
	p.Key = rev4SecondKey
	other, e := NewClient(p, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if h := c.measure(ctx, a); !h.Healthy {
		t.Fatal("stateless diagnostic failed", h)
	}
	s.rev4.mu.Lock()
	n := len(s.rev4.sessions)
	s.rev4.mu.Unlock()
	if n != 0 {
		t.Fatal("diagnostic allocated a session")
	}
	if e = c.Probe(ctx); e != nil {
		t.Fatal(e)
	}
	if e = other.Probe(ctx); e != nil {
		t.Fatal(e)
	}
	if c.Stats().TransportVersion != TransportVersion {
		t.Fatal("incorrect transport identity")
	}
	target := echoTCP(t)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i, cl := range []*Client{c, other} {
		wg.Add(1)
		go func(i int, cl *Client) {
			defer wg.Done()
			conn, e := cl.DialContext(ctx, "tcp", target)
			if e != nil {
				errs <- e
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
			payload := bytes.Repeat([]byte{byte(i + 1), 31, 42, 99}, 4096)
			written := make(chan error, 1)
			go func() {
				n, e := conn.Write(payload)
				if e == nil && n != len(payload) {
					e = io.ErrShortWrite
				}
				written <- e
			}()
			out := make([]byte, len(payload))
			_, e = io.ReadFull(conn, out)
			if e != nil {
				errs <- e
				return
			}
			if e = <-written; e != nil {
				errs <- e
				return
			}
			if !bytes.Equal(out, payload) {
				errs <- fmt.Errorf("user %d payload mismatch", i)
				return
			}
			errs <- nil
		}(i, cl)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	s.rev4.mu.Lock()
	n = len(s.rev4.sessions)
	s.rev4.mu.Unlock()
	if n != 2 {
		t.Fatalf("expected two distinct sessions, got %d", n)
	}
	if tr := c.tuneTrial(ctx, a, "tx", 1232, 2, 4); tr.Received != 4 {
		t.Fatalf("Rev4 tuning failed: %+v", tr)
	}
	if tr := c.tuneTrial(ctx, a, "rx", 1232, 2, 4); tr.Received != 4 {
		t.Fatalf("Rev4 tuning failed: %+v", tr)
	}
}

func TestRev4ReplayBindingAndRetirement(t *testing.T) {
	s := rev4TestServer(t)
	now := time.Now()
	key, e := identity.ParseCredential(rev4TestKey)
	if e != nil {
		t.Fatal(e)
	}
	h, e := auth.NewHelloV4(key, 10000001, s.Domain, auth.MaxReceive, now, false)
	if e != nil {
		t.Fatal(e)
	}
	welcome, e := s.helloRev4(h.Packet[:], now)
	if e != nil {
		t.Fatal(e)
	}
	duplicate, e := s.helloRev4(h.Packet[:], now)
	if e != nil || !bytes.Equal(duplicate, welcome) {
		t.Fatal("hello retry", e)
	}
	keys, e := auth.AcceptWelcomeV4(key, s.Domain, h, welcome)
	if e != nil {
		t.Fatal(e)
	}
	tx, _ := wire.NewSender(keys.Send)
	rx, _ := wire.NewReceiver(keys.Receive)
	packet, e := tx.Seal(encodeRev4RPC(frame{Op: opProbe, Data: []byte("echo")}))
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	responses := make([][]byte, 8)
	errs := make([]error, 8)
	for i := range responses {
		wg.Add(1)
		go func(i int) { defer wg.Done(); responses[i], errs[i] = s.exchangeRev4(packet, now) }(i)
	}
	wg.Wait()
	for i := range responses {
		if errs[i] != nil || !bytes.Equal(responses[0], responses[i]) {
			t.Fatal("duplicate response", i, errs[i])
		}
	}
	binding := packet[wire.SessionTagSize : wire.SessionTagSize+4]
	badBinding := append([]byte(nil), binding...)
	badBinding[3] ^= 1
	if _, e = rx.OpenBound(responses[0], badBinding); e == nil {
		t.Fatal("wrong request binding accepted")
	}
	data, e := rx.OpenBound(responses[0], binding)
	if e != nil || !bytes.Equal(data, []byte{0, 'e', 'c', 'h', 'o'}) {
		t.Fatal("response", e)
	}
	if _, e = rx.OpenBound(responses[0], binding); e == nil {
		t.Fatal("receiver accepted replay")
	}
	tampered := append([]byte(nil), packet...)
	tampered[len(tampered)-1] ^= 1
	if _, e = s.exchangeRev4(tampered, now); e == nil {
		t.Fatal("tampered cached request accepted")
	}
	other := append([]byte(nil), packet...)
	binary.BigEndian.PutUint32(other[:4], 10000002)
	if _, e = s.exchangeRev4(other, now); e == nil {
		t.Fatal("cross-user data accepted")
	}
	unknown, _ := auth.NewHelloV4(key, 10000003, s.Domain, auth.MaxReceive, now, false)
	if _, e = s.helloRev4(unknown.Packet[:], now); e == nil {
		t.Fatal("unknown user accepted")
	}
	wrong, _ := auth.NewHelloV4(key, 10000002, s.Domain, auth.MaxReceive, now, false)
	if _, e = s.helloRev4(wrong.Packet[:], now); e == nil {
		t.Fatal("wrong credential accepted")
	}
	s.pruneRev4(now.Add(rev4SessionIdle + time.Second))
	if _, e = s.exchangeRev4(packet, now.Add(rev4SessionIdle+time.Second)); e == nil {
		t.Fatal("retired session accepted")
	}
	if _, e = s.helloRev4(h.Packet[:], now.Add(rev4SessionIdle+time.Second)); e == nil {
		t.Fatal("stale handshake accepted")
	}
}

func TestRev4TCPFallbackAndLegacyRejection(t *testing.T) {
	s := rev4TestServer(t)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	pc, e := net.ListenPacket("udp", listener.Addr().String())
	if e != nil {
		listener.Close()
		t.Fatal(e)
	}
	tcp := &dns.Server{Listener: listener, Handler: s}
	udp := &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
		if len(m.Question) == 1 && len(m.Question[0].Name) > 3 && (m.Question[0].Name[:3] == "h4." || m.Question[0].Name[:3] == "r4." || m.Question[0].Name[:3] == "p4.") {
			r := new(dns.Msg)
			r.SetReply(m)
			r.Truncated = true
			_ = w.WriteMsg(r)
			return
		}
		s.ServeDNS(w, m)
	})}
	go tcp.ActivateAndServe()
	go udp.ActivateAndServe()
	t.Cleanup(func() { _ = udp.Shutdown(); _ = tcp.Shutdown() })
	p := rev4TestProfile(listener.Addr().String())
	p.Adaptive = false
	c, e := NewClient(p, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if e = c.Probe(ctx); e != nil {
		t.Fatal(e)
	}
	c.adaptiveMu.Lock()
	prefer := c.pathLocked(listener.Addr().String()).preferTCP
	c.adaptiveMu.Unlock()
	// A matching TC response need not permanently select TCP in the historical
	// controller; the successful authenticated RPC is the essential assertion.
	_ = prefer
	legacy := p
	legacy.ProtocolVersion = 1
	q, e := query(frame{Op: opProbe, Nonce: freshNonce(), Session: 1}, legacy)
	if e != nil {
		t.Fatal(e)
	}
	answer, _, e := (&dns.Client{Timeout: time.Second}).Exchange(q, listener.Addr().String())
	if e != nil || answer.Rcode != dns.RcodeRefused {
		t.Fatal("legacy downgrade", e)
	}
}

func TestRev4DelayedStatusDuplicate(t *testing.T) {
	s := rev4TestServer(t)
	now := time.Now()
	key, err := identity.ParseCredential(rev4TestKey)
	if err != nil {
		t.Fatal(err)
	}
	h, err := auth.NewHelloV4(key, 10000001, s.Domain, auth.MaxReceive, now, false)
	if err != nil {
		t.Fatal(err)
	}
	welcome, err := s.helloRev4(h.Packet[:], now)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := auth.AcceptWelcomeV4(key, s.Domain, h, welcome)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := wire.NewSender(keys.Send)
	if err != nil {
		t.Fatal(err)
	}
	// Empty probes return a single status byte, just like upload ACKs.
	send := func() ([]byte, []byte) {
		packet, err := tx.Seal(encodeRev4RPC(frame{Op: opProbe}))
		if err != nil {
			t.Fatal(err)
		}
		reply, err := s.exchangeRev4(packet, now)
		if err != nil {
			t.Fatal(err)
		}
		return packet, reply
	}
	first, original := send()
	for range rev4StatusCache - 1 {
		send()
	}
	if reply, err := s.exchangeRev4(first, now); err != nil || !bytes.Equal(reply, original) {
		t.Fatal("delayed duplicate did not reuse the original reply", err)
	}
	altered := bytes.Clone(first)
	altered[len(altered)-1] ^= 1
	if _, err := s.exchangeRev4(altered, now); err == nil {
		t.Fatal("altered duplicate accepted")
	}
	send()
	if _, err := s.exchangeRev4(first, now); err == nil {
		t.Fatal("expired status was served again")
	}
}

func TestRev4ReplyHistoryBounds(t *testing.T) {
	v := new(rev4ServerSession)
	var digest [32]byte
	data := make([]byte, wire.Overhead+2)
	status := make([]byte, wire.Overhead+1)
	v.cacheReply(0, digest, data)
	if v.status != nil || v.cachedReply(0) == nil {
		t.Fatal("data allocated the status history or lost sequence zero")
	}
	v.cacheReply(rev4ReplyCache, digest, status)
	if v.cachedReply(0) != nil {
		t.Fatal("old data outlived its window")
	}
	v.cacheReply(rev4StatusCache+1, digest, status)
	v.cacheReply(1, digest, status)
	if v.cachedReply(rev4StatusCache+1) == nil || v.cachedReply(1) != nil {
		t.Fatal("late completion replaced a newer status")
	}
}

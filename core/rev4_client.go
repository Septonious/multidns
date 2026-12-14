package core

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Septonious/multidns/transport/v3/identity"
	"github.com/Septonious/multidns/transport/v4/auth"
	"github.com/Septonious/multidns/transport/v4/wire"
	"github.com/miekg/dns"
)

// ErrSessionExpired tells the host to replace the client for new dials.
var ErrSessionExpired = errors.New("Rev4 session expired; reconnect the client")

type rev4ClientHello struct {
	hello   auth.HelloV4
	key     identity.Credential
	created time.Time
}
type rev4ClientSession struct {
	id        identity.Header
	send      *wire.Sender
	receive   *wire.Receiver
	created   time.Time
	lastReply atomic.Int64
}
type rev4Request struct {
	session  *rev4ClientSession
	binding  [4]byte
	question string
	mu       sync.Mutex
	verified bool
	digest   [32]byte
	data     []byte
}

func (c *Client) transportVersion() string {
	if c.Profile.ProtocolVersion == 4 {
		return TransportVersion
	}
	return "0.3.5"
}

// One handshake per client, reused across all paths. Other callers wait
// cancellably, never while holding the authentication state mutex.
func (c *Client) ensureRev4(ctx context.Context) (*rev4ClientSession, error) {
	for {
		c.rev4Mu.Lock()
		if s := c.rev4; s != nil {
			c.rev4Mu.Unlock()
			if time.Since(s.created) >= rev4SessionLifetime {
				return nil, ErrSessionExpired
			}
			return s, nil
		}
		if done := c.rev4Starting; done != nil {
			c.rev4Mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-c.ctx.Done():
				return nil, net.ErrClosed
			}
		}
		if time.Now().Before(c.rev4RetryAt) {
			c.rev4Mu.Unlock()
			return nil, auth.ErrHandshake
		}
		h := c.rev4Hello
		if h == nil || time.Since(h.created) >= 80*time.Second {
			uid, e := identity.ParseUserID(c.Profile.ClientID)
			if e != nil {
				c.rev4Mu.Unlock()
				return nil, e
			}
			key, e := identity.ParseCredential(c.Profile.Key)
			if e != nil {
				c.rev4Mu.Unlock()
				return nil, e
			}
			now := time.Now()
			hello, e := auth.NewHelloV4(key, uid, c.Profile.Domain, auth.MaxReceive, now, false)
			if e != nil {
				c.rev4Mu.Unlock()
				return nil, e
			}
			h = &rev4ClientHello{hello: hello, key: key, created: now}
			c.rev4Hello = h
		}
		done := make(chan struct{})
		c.rev4Starting = done
		c.rev4Mu.Unlock()
		s, e := c.handshakeRev4(ctx, h)
		c.rev4Mu.Lock()
		if e == nil {
			c.rev4 = s
			c.rev4Hello = nil
		} else {
			c.rev4RetryAt = time.Now().Add(250 * time.Millisecond)
		}
		c.rev4Starting = nil
		close(done)
		c.rev4Mu.Unlock()
		return s, e
	}
}

func (c *Client) handshakeRev4(ctx context.Context, h *rev4ClientHello) (*rev4ClientSession, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	q, e := rev4DNSQuery(c.Profile.Domain, rev4HelloLabel, h.hello.Packet[:])
	if e != nil {
		return nil, e
	}
	// Send one hello first. On a slow path allow one overlapping attempt
	// using the same authenticated identity. The server caches its welcome.
	// Re-read the live groups on fallback because discovery is still running.
	type result struct {
		addr  string
		reply pathReply
	}
	replies := make(chan result, 2)
	tried := make(map[string]bool)
	pool := c.Profile.ResolverPool()
	next := func() string {
		for _, g := range c.groupsSnapshot() {
			for _, addr := range g.Resolvers {
				if !tried[addr] {
					return addr
				}
			}
		}
		for _, addr := range pool {
			if !tried[addr] {
				return addr
			}
		}
		return ""
	}
	_, delay := c.controlTargets(nil)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	fallback := timer.C
	parallel, pending := 1, 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for pending < parallel {
			addr := next()
			if addr == "" {
				break
			}
			tried[addr] = true
			pending++
			go func() {
				attemptCtx, finish := context.WithTimeout(ctx, time.Duration(2*min(c.Profile.TimeoutMS, 700))*time.Millisecond)
				defer finish()
				replies <- result{addr, c.exchangePathDNS(attemptCtx, q, addr, opProbe)}
			}()
		}
		if pending == 0 {
			return nil, fmt.Errorf("no resolver completed the authenticated Rev4 handshake")
		}
		var r result
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-fallback:
			parallel, fallback = 2, nil
			continue
		case r = <-replies:
			pending--
		}
		a := r.reply
		if a.err != nil || a.generation != c.networkChanges.Load() {
			continue
		}
		raw, e := rev4DNSReply(a.message, q.Question[0].Name)
		if e != nil {
			continue
		}
		keys, e := auth.AcceptWelcomeV4(h.key, c.Profile.Domain, h.hello, raw)
		if e != nil {
			continue
		}
		send, e := wire.NewSender(keys.Send)
		if e != nil {
			return nil, e
		}
		receive, e := wire.NewReceiver(keys.Receive)
		if e != nil {
			return nil, e
		}
		c.recordTransportSuccess(r.addr, a)
		s := &rev4ClientSession{id: h.hello.Identity, send: send, receive: receive, created: h.created}
		s.lastReply.Store(time.Now().UnixNano())
		return s, nil
	}
}

func (c *Client) makeRPC(ctx context.Context, f *frame) (*dns.Msg, *rev4Request, error) {
	if c.Profile.ProtocolVersion != 4 {
		q, e := query(*f, c.Profile)
		return q, nil, e
	}
	if f.Stream > 1<<16-1 {
		return nil, nil, ErrSessionExpired
	}
	s, e := c.ensureRev4(ctx)
	if e != nil {
		return nil, nil, e
	}
	packet, e := s.send.Seal(encodeRev4RPC(*f))
	if e != nil {
		if errors.Is(e, wire.ErrExhausted) {
			return nil, nil, ErrSessionExpired
		}
		return nil, nil, e
	}
	q, e := rev4DNSQuery(c.Profile.Domain, rev4DataLabel, packet)
	if e != nil {
		return nil, nil, e
	}
	request := &rev4Request{session: s, question: q.Question[0].Name}
	copy(request.binding[:], packet[wire.SessionTagSize:wire.SessionTagSize+4])
	f.Session = uint64(s.id.Session)
	f.Nonce = uint64(binary.BigEndian.Uint32(request.binding[:]))
	return q, request, nil
}

func (c *Client) parseRPC(m *dns.Msg, f frame, r *rev4Request) (frame, error) {
	if r == nil {
		if c.Profile.ProtocolVersion == 4 {
			return frame{}, errRev4Packet
		}
		return parseResponse(m, c.Profile.Key)
	}
	raw, e := rev4DNSReply(m, r.question)
	if e != nil {
		return frame{}, e
	}
	digest := sha256.Sum256(raw)
	r.mu.Lock()
	defer r.mu.Unlock()
	// A hedge or TCP retry may legitimately receive the identical authenticated
	// response. Verify once, then accept only byte-identical duplicates for
	// this particular logical request; never reopen a replay in another RPC.
	if r.verified {
		if digest != r.digest {
			return frame{}, errRev4Packet
		}
	} else {
		data, e := r.session.receive.OpenBound(raw, r.binding[:])
		if e != nil {
			return frame{}, e
		}
		if len(data) == 0 || data[0] > statusError {
			return frame{}, errRev4Packet
		}
		r.digest = digest
		r.data = data
		r.verified = true
		r.session.lastReply.Store(time.Now().UnixNano())
	}
	f.Data = append([]byte(nil), r.data...)
	return f, nil
}

// Disconnected scanning/latency checks are authenticated but stateless;
// probing many paths must not allocate a session for each resolver.
func (c *Client) measureRev4(ctx context.Context, addr string) ResolverHealth {
	h := ResolverHealth{Endpoint: addr, Checked: time.Now()}
	uid, e := identity.ParseUserID(c.Profile.ClientID)
	if e != nil {
		h.Failures = 3
		return h
	}
	key, e := identity.ParseCredential(c.Profile.Key)
	if e != nil {
		h.Failures = 3
		return h
	}
	var total time.Duration
	success := 0
	for range 2 {
		hello, e := auth.NewHelloV4(key, uid, c.Profile.Domain, auth.MinReceive, time.Now(), true)
		if e != nil {
			break
		}
		q, e := rev4DNSQuery(c.Profile.Domain, rev4ProbeLabel, hello.Packet[:])
		if e != nil {
			break
		}
		probeCtx, cancel := context.WithTimeout(ctx, time.Duration(2*min(c.Profile.TimeoutMS, 700))*time.Millisecond)
		a := c.exchangePathDNS(probeCtx, q, addr, opProbe)
		cancel()
		if a.err == nil {
			raw, e := rev4DNSReply(a.message, q.Question[0].Name)
			if e == nil && auth.VerifyDiagnosticV4(key, c.Profile.Domain, hello, raw) {
				c.recordTransportSuccess(addr, a)
				total += a.elapsed
				success++
				h.Transport = a.network
				continue
			}
		}
		if a.udpUnavailable || ctx.Err() != nil {
			break
		}
	}
	h.Healthy = success > 0
	if h.Healthy {
		h.RTTMS = float64(total.Microseconds()) / 1000 / float64(success)
	} else {
		h.Failures = 3
	}
	return h
}

// An idle VPN may have no live streams. Stateless resolver probes do not
// refresh its server-side authenticated session. Keep the existing session
// alive with a bounded ordinary authenticated probe; never allocate a session
// merely because the scanner or a disconnected health check is running.
func (c *Client) maintainRev4Session() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case now := <-ticker.C:
			_ = c.keepRev4Session(now)
		}
	}
}

func (c *Client) keepRev4Session(now time.Time) error {
	c.rev4Mu.Lock()
	s := c.rev4
	c.rev4Mu.Unlock()
	if s == nil || now.Sub(time.Unix(0, s.lastReply.Load())) < time.Minute {
		return nil
	}
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	return c.Probe(ctx)
}

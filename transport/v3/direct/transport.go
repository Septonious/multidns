// Package direct relays authenticated UDP datagrams to a fixed application service.
package direct

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	Version            = "3.0.0-dev"
	DefaultPayloadSize = 1200
	MaxPayloadSize     = 65507 - HeaderSize
	DefaultIdleTimeout = 60 * time.Second

	socketReadBuffer  = 64 << 10
	socketWriteBuffer = 32 << 10
	writeTimeout      = 5 * time.Millisecond
	// An accepted packet can be signed up to maxClockSkew in the future.
	// Keep its replay state through the entire acceptance window.
	minIdleTimeout = 2*maxClockSkew + time.Second
)

type Config struct {
	// Target is the literal loopback UDP endpoint selected by the operator.
	Target      netip.AddrPort
	Allowed     []netip.Prefix
	Users       map[UserID]Key
	MaxPeers    int
	MaxPayload  int
	IdleTimeout time.Duration
}

type Snapshot struct {
	Active, Expired, Rejected, Oversize, SendErrors, ReceiveErrors uint64
	Invalid, Replay, ToService, FromService                        uint64
}

type Server struct {
	config                                                         Config
	active, expired, rejected, oversize, sendErrors, receiveErrors atomic.Uint64
	invalid, replay, toService, fromService                        atomic.Uint64
	serving                                                        atomic.Bool
}

func NewServer(config Config) (*Server, error) {
	if !config.Target.IsValid() || !config.Target.Addr().IsLoopback() ||
		config.Target.Addr().Zone() != "" || config.Target.Port() == 0 {
		return nil, errors.New("fixed service must be a literal loopback IP and UDP port")
	}
	if len(config.Allowed) == 0 {
		return nil, errors.New("at least one allowed source prefix is required")
	}
	for _, prefix := range config.Allowed {
		if !prefix.IsValid() || prefix.Addr().Is4In6() {
			return nil, errors.New("use valid IPv4 or IPv6 source prefixes")
		}
	}
	if len(config.Users) == 0 || len(config.Users) > 10 {
		return nil, errors.New("configure 1..10 users")
	}
	keys := make(map[Key]bool, len(config.Users))
	for id, key := range config.Users {
		if !id.valid() || key == (Key{}) || keys[key] {
			return nil, errors.New("users require nonzero IDs and distinct keys")
		}
		keys[key] = true
	}
	if config.MaxPeers < 1 || config.MaxPeers > 256 {
		return nil, errors.New("max peers must be 1..256")
	}
	if config.MaxPayload < 1 || config.MaxPayload > MaxPayloadSize {
		return nil, fmt.Errorf("payload limit must be 1..%d bytes", MaxPayloadSize)
	}
	if config.IdleTimeout < minIdleTimeout {
		return nil, fmt.Errorf("idle timeout must be at least %s", minIdleTimeout)
	}
	config.Allowed = slices.Clone(config.Allowed)
	config.Users = maps.Clone(config.Users)
	return &Server{config: config}, nil
}

func (s *Server) Snapshot() Snapshot {
	return Snapshot{
		Active: s.active.Load(), Expired: s.expired.Load(), Rejected: s.rejected.Load(),
		Oversize: s.oversize.Load(), SendErrors: s.sendErrors.Load(), ReceiveErrors: s.receiveErrors.Load(),
		Invalid: s.invalid.Load(), Replay: s.replay.Load(),
		ToService: s.toService.Load(), FromService: s.fromService.Load(),
	}
}

type association struct {
	backend  *net.UDPConn
	source   netip.AddrPort
	lastSeen time.Time // guarded by relay.mu
	incoming replayWindow
}

type relay struct {
	server   *Server
	listener *net.UDPConn
	mu       sync.Mutex
	sendMu   sync.Mutex // protects the shared listener's write deadline
	peers    map[sessionID]*association
	workers  sync.WaitGroup
}

func tuneSocket(conn *net.UDPConn) error {
	if err := conn.SetReadBuffer(socketReadBuffer); err != nil {
		return err
	}
	return conn.SetWriteBuffer(socketWriteBuffer)
}

// Serve owns listener and closes it on return. A session is pinned to the
// source that opened it. A client creates a fresh session after a network move.
func (s *Server) Serve(parent context.Context, listener *net.UDPConn) error {
	if listener == nil { return errors.New("UDP listener is required") }
	if !s.serving.CompareAndSwap(false, true) {
		return errors.New("direct server is already running")
	}
	defer s.serving.Store(false)
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	r := &relay{server: s, listener: listener, peers: make(map[sessionID]*association)}
	defer func() {
		cancel()
		stop()
		_ = listener.Close()
		r.workers.Wait()
	}()
	if err := tuneSocket(listener); err != nil {
		return err
	}

	verifiers := make(map[UserID]*authenticator, len(s.config.Users))
	for id, key := range s.config.Users {
		a := newAuthenticator(key)
		verifiers[id] = &a
	}

	r.workers.Add(1)
	go r.expire(ctx)

	buf := make([]byte, HeaderSize+s.config.MaxPayload+1)
	for {
		n, source, err := listener.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if n == len(buf) {
			s.oversize.Add(1)
			continue
		}
		source = netip.AddrPortFrom(source.Addr().Unmap(), source.Port())
		if n < HeaderSize || !slices.ContainsFunc(s.config.Allowed, func(prefix netip.Prefix) bool {
			return prefix.Contains(source.Addr())
		}) {
			s.rejected.Add(1)
			continue
		}
		id := packetSession(buf)
		verifier := verifiers[id.user]
		if verifier == nil || id.id == 0 {
			s.invalid.Add(1)
			continue
		}
		now := time.Now()
		seq, err := verifier.verify(buf[:n], clientToServer, now)
		if err != nil {
			s.invalid.Add(1)
			continue
		}
		peer := r.peer(ctx, source, id, seq, now)
		if peer == nil {
			continue
		}
		_ = peer.backend.SetWriteDeadline(time.Now().Add(writeTimeout))
		n, err = peer.backend.Write(buf[HeaderSize:n])
		if err != nil {
			s.sendErrors.Add(1)
			continue
		}
		s.toService.Add(uint64(n))
	}
}

func (r *relay) peer(ctx context.Context, source netip.AddrPort, id sessionID, seq uint32, now time.Time) *association {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	s := r.server
	if peer := r.peers[id]; peer != nil {
		if peer.source != source {
			s.rejected.Add(1)
			return nil
		}
		if !peer.incoming.accept(seq) {
			s.replay.Add(1)
			return nil
		}
		peer.lastSeen = now
		return peer
	}
	if len(r.peers) >= s.config.MaxPeers {
		s.rejected.Add(1)
		return nil
	}
	socket, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(s.config.Target))
	if err != nil {
		s.sendErrors.Add(1)
		return nil
	}
	if err := tuneSocket(socket); err != nil {
		_ = socket.Close()
		s.sendErrors.Add(1)
		return nil
	}
	peer := &association{backend: socket, source: source, lastSeen: now}
	peer.incoming.accept(seq)
	r.peers[id] = peer
	s.active.Add(1)
	r.workers.Add(1)
	go r.receive(id, peer)
	return peer
}

func (r *relay) receive(id sessionID, peer *association) {
	defer r.workers.Done()
	s := r.server
	auth := newAuthenticator(s.config.Users[id.user])
	buf := make([]byte, HeaderSize+s.config.MaxPayload+1)
	var seq uint32
	for {
		n, err := peer.backend.Read(buf[HeaderSize:])
		if err != nil {
			// A transient ICMP error need not end the association.
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.receiveErrors.Add(1)
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if n > s.config.MaxPayload {
			s.oversize.Add(1)
			continue
		}
		if nextSequence(&seq) != nil {
			s.sendErrors.Add(1)
			return
		}
		packet := buf[:HeaderSize+n]
		auth.sign(packet, serverToClient, id, seq, time.Now())
		r.sendMu.Lock()
		_ = r.listener.SetWriteDeadline(time.Now().Add(writeTimeout))
		_, err = r.listener.WriteToUDPAddrPort(packet, peer.source)
		r.sendMu.Unlock()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.sendErrors.Add(1)
			continue
		}
		s.fromService.Add(uint64(n))
		r.mu.Lock()
		if r.peers[id] == peer { peer.lastSeen = time.Now() }
		r.mu.Unlock()
	}
}

func (r *relay) expire(ctx context.Context) {
	defer r.workers.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			r.mu.Lock()
			for id, peer := range r.peers {
				r.remove(id, peer)
			}
			r.mu.Unlock()
			return
		case now := <-ticker.C:
			r.mu.Lock()
			for id, peer := range r.peers {
				if now.Sub(peer.lastSeen) >= r.server.config.IdleTimeout {
					r.remove(id, peer)
					r.server.expired.Add(1)
				}
			}
			r.mu.Unlock()
		}
	}
}

func (r *relay) remove(id sessionID, peer *association) {
	delete(r.peers, id)
	_ = peer.backend.Close()
	r.server.active.Add(^uint64(0))
}

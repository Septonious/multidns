package core

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Septonious/multidns/transport/v3/identity"
	"github.com/Septonious/multidns/transport/v4/auth"
	"github.com/Septonious/multidns/transport/v4/wire"
	"github.com/miekg/dns"
)

const rev4SessionLifetime = 24 * time.Hour
const rev4SessionIdle = 5 * time.Minute
const rev4MaxSessions = 128
const rev4MaxUserSessions = 16
const rev4ReplyCache = 1024

// A delayed copy can trail an entire flight of up to 2048 requests. Keep
// two flights of single-status replies without retaining more data blocks.
const rev4StatusCache = 4096

type rev4ServerState struct {
	mu           sync.Mutex
	users        *auth.Registry
	sessions     map[identity.Header]*rev4ServerSession
	routes       map[uint32]*rev4ServerSession // wire session tag -> session (data-frame routing)
	nextEngineID uint64
	closed       bool
}
type rev4ServerSession struct {
	mu            sync.Mutex
	engineID      uint64
	helloDigest   [32]byte
	welcome       []byte
	send          *wire.Sender
	receive       *wire.Receiver
	created, last time.Time
	closed        bool
	pending       map[uint32]*rev4Pending
	cache         [rev4ReplyCache]rev4Cached
	status        *[rev4StatusCache]rev4Cached
	newestReply   uint32
}
type rev4Cached struct {
	valid  bool
	seq    uint32
	digest [32]byte
	reply  []byte
}
type rev4Pending struct {
	digest [32]byte
	op     byte
	done   chan struct{}
	reply  []byte
	err    error
}

// NewServerWithUsers exclusively serves Rev4. The V1 constructor remains
// available for explicit historical controls and legacy regression fixtures.
func NewServerWithUsers(domain, usersJSON string) (*Server, error) {
	users, e := auth.ParseRegistry(usersJSON)
	if e != nil {
		return nil, e
	}
	p := Profile{ProtocolVersion: 4, Domain: domain, ClientID: "10000001", Key: "01000000000000000000000000000000", Groups: []Group{{Resolvers: []string{"127.0.0.1"}}}}
	if e = p.Validate(); e != nil {
		return nil, e
	}
	readSize := downloadCapacity(p)
	if uploadCapacity(p) < 32 || readSize < 32 {
		return nil, fmt.Errorf("insufficient Rev4 DNS payload capacity")
	}
	return &Server{Domain: p.Domain, streams: map[streamKey]*serverStream{}, slots: make(chan struct{}, 256), readSlots: make(chan struct{}, 192), readSize: readSize,
		rev4: &rev4ServerState{users: users, sessions: map[identity.Header]*rev4ServerSession{}, routes: map[uint32]*rev4ServerSession{}}}, nil
}

// Use the historical server credits, not an additional scheduler or rate
// controller. Read handlers retain their existing reserved capacity.
func (s *Server) rev4Lease(op byte) func() {
	read := op == opRead
	if read {
		select {
		case s.readSlots <- struct{}{}:
		default:
			return nil
		}
	}
	select {
	case s.slots <- struct{}{}:
		return func() {
			<-s.slots
			if read {
				<-s.readSlots
			}
		}
	default:
		if read {
			<-s.readSlots
		}
		return nil
	}
}

func (s *Server) helloRev4(raw []byte, now time.Time) ([]byte, error) {
	key, e := s.rev4.users.KeyForHello(raw)
	if e != nil {
		return nil, e
	}
	h, e := auth.ParseHelloV4(key, s.Domain, raw, now, false)
	if e != nil {
		return nil, e
	}
	digest := sha256.Sum256(raw)
	state := s.rev4
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.closed {
		return nil, net.ErrClosed
	}
	if old := state.sessions[h.Identity]; old != nil {
		old.mu.Lock()
		defer old.mu.Unlock()
		if old.closed || old.helloDigest != digest || now.Sub(old.created) >= rev4SessionLifetime || now.Sub(old.last) >= rev4SessionIdle {
			return nil, auth.ErrHandshake
		}
		return old.welcome, nil
	}
	if len(state.sessions) >= rev4MaxSessions {
		return nil, auth.ErrHandshake
	}
	count := 0
	for id := range state.sessions {
		if id.User == h.Identity.User {
			count++
		}
	}
	if count >= rev4MaxUserSessions {
		return nil, auth.ErrHandshake
	}
	// Data frames route by a 4-byte session tag (the low word of the SID) rather
	// than the full identity, so the tag must be unique among live sessions. The
	// server allocates nothing here — the client picks the SID — so on the rare
	// tag collision refuse the handshake; the client's next hello carries a fresh
	// random SID. The existing stream engine still receives a server-owned,
	// never-reused session namespace via engineID.
	tag := wire.SessionTag(h.Identity)
	if other := state.routes[tag]; other != nil {
		return nil, auth.ErrHandshake
	}
	if state.nextEngineID == ^uint64(0) {
		return nil, auth.ErrHandshake
	}
	state.nextEngineID++
	welcome, keys, e := auth.NewWelcomeV4(key, s.Domain, h, 1)
	if e != nil {
		return nil, e
	}
	send, e := wire.NewSender(keys.Send)
	if e != nil {
		return nil, e
	}
	receive, e := wire.NewReceiver(keys.Receive)
	if e != nil {
		return nil, e
	}
	session := &rev4ServerSession{engineID: state.nextEngineID, helloDigest: digest, welcome: welcome, send: send, receive: receive, created: now, last: now, pending: map[uint32]*rev4Pending{}}
	state.sessions[h.Identity] = session
	state.routes[tag] = session
	return welcome, nil
}

func (s *Server) exchangeRev4(raw []byte, now time.Time) ([]byte, error) {
	if len(raw) < wire.Overhead+rev4RPCBase || len(raw) > wire.MaxPlaintext+wire.Overhead {
		return nil, errRev4Packet
	}
	tag := binary.BigEndian.Uint32(raw[:wire.SessionTagSize])
	state := s.rev4
	state.mu.Lock()
	v := state.routes[tag]
	state.mu.Unlock()
	if v == nil {
		return nil, errRev4Packet
	}
	binding := raw[wire.SessionTagSize : wire.SessionTagSize+4]
	seq := binary.BigEndian.Uint32(binding)
	digest := sha256.Sum256(raw)
	v.mu.Lock()
	if v.closed || now.Sub(v.created) >= rev4SessionLifetime || now.Sub(v.last) >= rev4SessionIdle {
		v.mu.Unlock()
		return nil, errRev4Packet
	}
	if cached := v.cachedReply(seq); cached != nil {
		if cached.digest != digest {
			v.mu.Unlock()
			return nil, errRev4Packet
		}
		reply := cached.reply
		v.mu.Unlock()
		return reply, nil
	}
	if pending := v.pending[seq]; pending != nil {
		if pending.digest != digest {
			v.mu.Unlock()
			return nil, errRev4Packet
		}
		release := s.rev4Lease(pending.op)
		v.mu.Unlock()
		if release == nil {
			return nil, errRev4Packet
		}
		defer release()
		<-pending.done
		return pending.reply, pending.err
	}
	plain, e := v.receive.Open(raw)
	if e != nil {
		v.mu.Unlock()
		return nil, e
	}
	f, e := decodeRev4RPC(plain, v.engineID, seq)
	if e != nil {
		v.mu.Unlock()
		return nil, e
	}
	if now.After(v.last) {
		v.last = now
	}
	release := s.rev4Lease(f.Op)
	if release == nil {
		reply, e := v.send.SealBound([]byte{statusWait}, binding)
		if e == nil {
			v.cacheReply(seq, digest, reply)
		}
		v.mu.Unlock()
		return reply, e
	}
	pending := &rev4Pending{digest: digest, op: f.Op, done: make(chan struct{})}
	v.pending[seq] = pending
	v.mu.Unlock()
	defer release()
	data := s.handle(f)
	reply, e := v.send.SealBound(data, binding)
	v.mu.Lock()
	if e == nil {
		v.cacheReply(seq, digest, reply)
	}
	pending.reply, pending.err = reply, e
	delete(v.pending, seq)
	close(pending.done)
	v.mu.Unlock()
	return reply, e
}

// Caller holds v.mu. Sequence numbers never wrap within a session.
// Keep both histories bounded even when the response sizes alternate.
func (v *rev4ServerSession) cachedReply(seq uint32) *rev4Cached {
	if seq > v.newestReply || v.newestReply-seq >= rev4StatusCache {
		return nil
	}
	if c := &v.cache[seq%rev4ReplyCache]; c.valid && c.seq == seq && v.newestReply-seq < rev4ReplyCache {
		return c
	}
	if v.status != nil {
		if c := &v.status[seq%rev4StatusCache]; c.valid && c.seq == seq {
			return c
		}
	}
	return nil
}

func (v *rev4ServerSession) cacheReply(seq uint32, digest [32]byte, reply []byte) {
	v.newestReply = max(v.newestReply, seq)
	c := &v.cache[seq%rev4ReplyCache]
	if len(reply) == wire.Overhead+1 {
		if v.status == nil {
			v.status = new([rev4StatusCache]rev4Cached)
		}
		c = &v.status[seq%rev4StatusCache]
	}
	// A long-running request can finish after a more recent collision.
	if !c.valid || c.seq < seq {
		*c = rev4Cached{valid: true, seq: seq, digest: digest, reply: reply}
	}
}

func (s *Server) serveRev4(w dns.ResponseWriter, m *dns.Msg) {
	refuse := func() { r := new(dns.Msg); r.SetRcode(m, dns.RcodeRefused); _ = w.WriteMsg(r) }
	kind, raw, e := rev4DNSExtract(m, s.Domain)
	if e != nil {
		refuse()
		return
	}
	var reply []byte
	now := time.Now()
	switch kind {
	case rev4HelloLabel, rev4ProbeLabel:
		release := s.rev4Lease(opProbe)
		if release == nil {
			refuse()
			return
		}
		defer release()
		if kind == rev4HelloLabel {
			reply, e = s.helloRev4(raw, now)
		} else {
			var key identity.Credential
			key, e = s.rev4.users.KeyForHello(raw)
			if e == nil {
				reply, e = auth.DiagnosticReplyV4(key, s.Domain, raw, now)
			}
		}
	case rev4DataLabel:
		reply, e = s.exchangeRev4(raw, now)
	default:
		e = errRev4Packet
	}
	if e != nil {
		refuse()
		return
	}
	response := responsePacket(m, reply)
	if _, udp := w.RemoteAddr().(*net.UDPAddr); udp {
		limit := uint16(512)
		if opt := m.IsEdns0(); opt != nil {
			limit = max(512, min(opt.UDPSize(), 1232))
		}
		response.Truncate(int(limit))
	}
	_ = w.WriteMsg(response)
}

func (s *Server) pruneRev4(now time.Time) {
	state := s.rev4
	var retired []uint64
	state.mu.Lock()
	for id, v := range state.sessions {
		v.mu.Lock()
		if len(v.pending) == 0 && (v.closed || now.Sub(v.created) >= rev4SessionLifetime || now.Sub(v.last) >= rev4SessionIdle) {
			v.closed = true
			delete(state.sessions, id)
			delete(state.routes, wire.SessionTag(id))
			retired = append(retired, v.engineID)
		}
		v.mu.Unlock()
	}
	state.mu.Unlock()
	if len(retired) == 0 {
		return
	}
	dead := map[uint64]bool{}
	for _, id := range retired {
		dead[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, st := range s.streams {
		if !dead[k.session] {
			continue
		}
		st.mu.Lock()
		st.closed = true
		if st.conn != nil {
			st.conn.Close()
		}
		st.signal()
		st.mu.Unlock()
		delete(s.streams, k)
	}
}

func (s *Server) closeRev4() {
	state := s.rev4
	state.mu.Lock()
	defer state.mu.Unlock()
	state.closed = true
	for _, v := range state.sessions {
		v.mu.Lock()
		v.closed = true
		v.mu.Unlock()
	}
	clear(state.sessions)
	clear(state.routes)
}

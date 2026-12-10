// Package wire implements the Rev4.2 authenticated packet envelope.
//
// Rev4.1 dropped the AES-128-GCM confidentiality layer that RC10/RC11 inherited
// from the donor envelope: tunnelled application traffic is already end-to-end
// encrypted (TLS/QUIC), so a second cipher over the DNS payload only burned
// per-frame CPU and eight bytes of tag the upload QNAME budget could not spare.
// What the tunnel still needs is authenticity (no injection), anti-replay, and
// request binding so a response cannot be lifted onto another query. Those are
// preserved here with a truncated HMAC-SHA256 tag. A cheap per-packet XOR mask
// keeps the wire bytes high-entropy so the payload does not present recognisable
// protocol structure to a passive classifier — this is obfuscation, not
// encryption, and provides no confidentiality on its own.
//
// Rev4.2 shrinks the per-frame header from sixteen bytes to eight. The donor
// envelope prefixed every data frame with the full 12-byte compact identity
// (UID + 64-bit session) purely so a receiver could match it; that match is
// redundant with the per-session HMAC, which already fails closed on a frame
// sealed under another session's key. The routing identity on the wire is
// therefore reduced to a 4-byte session tag (the low word of the session id),
// which the server indexes to find the right receiver before authenticating.
// The 32-bit packet number (anti-replay sequence and response binding) is kept.
// Overhead drops from 24 to 16 bytes per frame. This is, like the GCM removal,
// an intentional, incompatible wire change: a Rev4.2 peer cannot interoperate
// with a Rev4.1 (or GCM RC11) peer, which is why the transport version is bumped
// in lock-step so a client and server negotiate the same revision before
// exchanging data. Key derivation is unchanged — it never depended on the wire
// header layout — so the handshake packets (hello/welcome/probe) are untouched.
package wire

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"sync"

	"github.com/Septonious/multidns/transport/v3/identity"
)

const (
	SessionTagSize = 4                    // low word of the session id, server routing key
	HeaderSize     = SessionTagSize + 4   // session tag(4) + packet number(4)
	TagSize        = 8                    // truncated HMAC-SHA256
	Overhead       = HeaderSize + TagSize // 16
	MaxPlaintext   = 4096
	replaySize     = 8192
)

var (
	ErrPacket    = errors.New("invalid packet")
	ErrReplay    = errors.New("duplicate or expired packet")
	ErrExhausted = errors.New("packet numbers exhausted; establish new keys")
)

// SessionTag is the 4-byte on-wire routing key for a session. The server keeps a
// tag -> session index so it can select the right receiver before running the
// HMAC; the HMAC, not this tag, is what authenticates the frame. Sender and the
// server's route index must agree on this derivation, so it lives here alone.
func SessionTag(h identity.Header) uint32 { return uint32(h.Session) }

// Each direction and session requires independently derived key material. Slot
// remains part of handshake key derivation; it is not an envelope field. The
// first 16 bytes of Key hold the per-direction secret the handshake derives
// (previously the AES-128 key, now the HMAC and mask key); the derivation is
// unchanged so a client and server that share a session stay in step.
type Context struct {
	Slot        uint16
	Identity    identity.Header
	Key         [32]byte
	NoncePrefix [8]byte
}

func (c Context) valid() bool {
	return c.Slot != 0 && c.Identity.Valid() && c.Key != [32]byte{}
}

// mask is its own inverse: Seal applies it to the plaintext, Open re-applies it
// to recover the plaintext. It is keyed by the per-direction secret, the nonce
// prefix (distinct per direction/session) and the packet number, so no two
// frames reuse a mask and the pattern never repeats across the stream.
func mask(key [16]byte, prefix [8]byte, seq uint32, data []byte) {
	if len(data) == 0 {
		return
	}
	var seed [sha256.Size]byte
	h := sha256.New()
	h.Write([]byte("multidns/v4/dns/xor/v1\x00"))
	h.Write(key[:])
	h.Write(prefix[:])
	var s [4]byte
	binary.BigEndian.PutUint32(s[:], seq)
	h.Write(s[:])
	h.Sum(seed[:0])
	for i := range data {
		data[i] ^= seed[i%len(seed)]
	}
}

// tag authenticates header + obfuscated payload + the optional request binding.
// Binding is covered but never serialized: the sender and receiver each supply
// the packet number of the query a response answers.
func tag(key [16]byte, sealed, binding []byte) [sha256.Size]byte {
	h := hmac.New(sha256.New, key[:])
	h.Write(sealed)
	h.Write(binding)
	var out [sha256.Size]byte
	h.Sum(out[:0])
	return out
}

type Sender struct {
	mu     sync.Mutex
	tag    uint32
	prefix [8]byte
	key    [16]byte
	next   uint64
}

func NewSender(c Context) (*Sender, error) {
	if !c.valid() {
		return nil, ErrPacket
	}
	s := &Sender{tag: SessionTag(c.Identity), prefix: c.NoncePrefix}
	copy(s.key[:], c.Key[:16])
	return s, nil
}

func (s *Sender) Seal(payload []byte) ([]byte, error) {
	return s.SealBound(payload, nil)
}

// SealBound authenticates the request packet number for a response without
// serializing an additional field. An exact retransmission reuses the already
// sealed ciphertext; a fresh packet always receives a new packet number.
func (s *Sender) SealBound(payload, binding []byte) ([]byte, error) {
	if len(payload) > MaxPlaintext || len(binding) != 0 && len(binding) != 4 {
		return nil, ErrPacket
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.next > math.MaxUint32 {
		return nil, ErrExhausted
	}
	seq := uint32(s.next)
	s.next++
	b := make([]byte, HeaderSize+len(payload)+TagSize)
	binary.BigEndian.PutUint32(b[:SessionTagSize], s.tag)
	binary.BigEndian.PutUint32(b[SessionTagSize:HeaderSize], seq)
	body := b[HeaderSize : HeaderSize+len(payload)]
	copy(body, payload)
	mask(s.key, s.prefix, seq, body)
	// Encrypt-then-MAC: the tag covers the header and the obfuscated bytes as
	// they appear on the wire, so tampering is caught before de-obfuscation.
	t := tag(s.key, b[:HeaderSize+len(payload)], binding)
	copy(b[HeaderSize+len(payload):], t[:TagSize])
	return b, nil
}

type Receiver struct {
	mu          sync.Mutex
	prefix      [8]byte
	key         [16]byte
	highest     uint32
	initialized bool
	seen        [replaySize]uint64
}

func NewReceiver(c Context) (*Receiver, error) {
	if !c.valid() {
		return nil, ErrPacket
	}
	r := &Receiver{prefix: c.NoncePrefix}
	copy(r.key[:], c.Key[:16])
	return r, nil
}

func (r *Receiver) Open(packet []byte) ([]byte, error) {
	return r.OpenBound(packet, nil)
}

// OpenBound authenticates the complete envelope before altering replay state.
// Packet receipt is distinct from acceptance/delivery of stream bytes. The
// session tag that prefixes the frame is a routing hint only; it is covered by
// the HMAC but never trusted on its own — a frame sealed under another session's
// key fails the tag check regardless of the tag it carries.
func (r *Receiver) OpenBound(packet, binding []byte) ([]byte, error) {
	if len(packet) < Overhead || len(packet) > Overhead+MaxPlaintext || len(binding) != 0 && len(binding) != 4 {
		return nil, ErrPacket
	}
	seq := binary.BigEndian.Uint32(packet[SessionTagSize:HeaderSize])
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.initialized && seq <= r.highest && r.highest-seq >= replaySize {
		return nil, ErrReplay
	}
	slot := seq % replaySize
	marker := uint64(seq) + 1
	if r.seen[slot] == marker {
		return nil, ErrReplay
	}
	sealed := packet[:len(packet)-TagSize]
	t := tag(r.key, sealed, binding)
	if !hmac.Equal(t[:TagSize], packet[len(packet)-TagSize:]) {
		return nil, ErrPacket
	}
	if !r.initialized || seq > r.highest {
		r.highest = seq
		r.initialized = true
	}
	r.seen[slot] = marker
	plain := append([]byte(nil), sealed[HeaderSize:]...)
	mask(r.key, r.prefix, seq, plain)
	return plain, nil
}

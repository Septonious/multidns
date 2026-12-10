// Package wire implements the Rev4.1 authenticated packet envelope.
//
// Rev4.1 deliberately drops the AES-128-GCM confidentiality layer that RC10/
// RC11 inherited from the donor envelope. Tunnelled application traffic is
// already end-to-end encrypted (TLS/QUIC); a second cipher over the DNS payload
// only adds per-frame CPU and eight bytes of tag that the upload QNAME budget
// cannot spare. What the tunnel still needs is authenticity (no injection),
// anti-replay, and request binding so a response cannot be lifted onto another
// query. Those are preserved here with a truncated HMAC-SHA256 tag. A cheap
// per-packet XOR mask keeps the wire bytes high-entropy so the payload does not
// present recognisable protocol structure to a passive classifier — this is
// obfuscation, not encryption, and provides no confidentiality on its own.
//
// Overhead drops from 32 to 24 bytes per frame versus the GCM envelope. This is
// an intentional, incompatible wire change: a Rev4.1 peer and a GCM RC11 peer
// cannot interoperate, which is why the transport version is bumped in lock-step
// so a client and server negotiate the same revision before exchanging data.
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
	HeaderSize   = identity.HeaderSize + 4 // UID(4) + Session(8) + packet number(4)
	TagSize      = 8                       // truncated HMAC-SHA256
	Overhead     = HeaderSize + TagSize    // 24
	MaxPlaintext = 4096
	replaySize   = 8192
)

var (
	ErrPacket    = errors.New("invalid packet")
	ErrReplay    = errors.New("duplicate or expired packet")
	ErrExhausted = errors.New("packet numbers exhausted; establish new keys")
)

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
	mu       sync.Mutex
	identity identity.Header
	prefix   [8]byte
	key      [16]byte
	next     uint64
}

func NewSender(c Context) (*Sender, error) {
	if !c.valid() {
		return nil, ErrPacket
	}
	s := &Sender{identity: c.Identity, prefix: c.NoncePrefix}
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
	binary.BigEndian.PutUint32(b[:4], uint32(s.identity.User))
	binary.BigEndian.PutUint64(b[4:12], uint64(s.identity.Session))
	binary.BigEndian.PutUint32(b[12:16], seq)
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
	identity    identity.Header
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
	r := &Receiver{identity: c.Identity, prefix: c.NoncePrefix}
	copy(r.key[:], c.Key[:16])
	return r, nil
}

func (r *Receiver) Open(packet []byte) ([]byte, error) {
	return r.OpenBound(packet, nil)
}

// OpenBound authenticates the complete envelope before altering replay state.
// Packet receipt is distinct from acceptance/delivery of stream bytes.
func (r *Receiver) OpenBound(packet, binding []byte) ([]byte, error) {
	if len(packet) < Overhead || len(packet) > Overhead+MaxPlaintext || len(binding) != 0 && len(binding) != 4 {
		return nil, ErrPacket
	}
	h, err := identity.ParseHeader(packet[:identity.HeaderSize])
	if err != nil || h != r.identity {
		return nil, ErrPacket
	}
	seq := binary.BigEndian.Uint32(packet[12:16])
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

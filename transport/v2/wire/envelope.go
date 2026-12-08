// Package wire contains the experimental v2 authenticated packet envelope.
// Session negotiation supplies independent directional keys.
package wire

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"math"
	"sync"

	"github.com/Septonious/multidns/transport/v3/identity"
)

const (
	HeaderSize   = 6
	TagSize      = 16
	Overhead     = HeaderSize + TagSize
	V3HeaderSize = identity.HeaderSize + 4
	V3Overhead   = V3HeaderSize + TagSize
	MaxPlaintext = 4096
	replaySize   = 1024
)

var (
	ErrPacket    = errors.New("invalid packet")
	ErrReplay    = errors.New("duplicate or expired packet")
	ErrExhausted = errors.New("packet numbers exhausted; establish new keys")
)

// Each direction and session requires independently derived key material.
// NoncePrefix must belong to that key's unique cryptographic context.
type Context struct {
	Slot        uint16
	Identity    identity.Header // zero for v2; nonzero for v3
	Key         [32]byte
	NoncePrefix [8]byte
}

func makeAEAD(c Context) (cipher.AEAD, error) {
	if c.Slot == 0 {
		return nil, ErrPacket
	}
	key := c.Key[:]
	if c.Identity != (identity.Header{}) {
		if !c.Identity.Valid() {
			return nil, ErrPacket
		}
		key = c.Key[:16]
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func nonce(prefix [8]byte, seq uint32) [12]byte {
	var n [12]byte
	copy(n[:8], prefix[:])
	binary.BigEndian.PutUint32(n[8:], seq)
	return n
}

type Sender struct {
	mu       sync.Mutex
	slot     uint16
	identity identity.Header
	prefix   [8]byte
	aead     cipher.AEAD
	next     uint64
}

func NewSender(c Context) (*Sender, error) {
	a, err := makeAEAD(c)
	if err != nil {
		return nil, err
	}
	return &Sender{slot: c.Slot, identity: c.Identity, prefix: c.NoncePrefix, aead: a}, nil
}

// Seal allocates a new packet number. An exact encoded retransmission may be
// retained by the caller; different plaintext must never reuse that number.
func (s *Sender) Seal(payload []byte) ([]byte, error) {
	return s.SealBound(payload, nil)
}

// SealBound authenticates the request identity without serializing an
// additional field into a response. Binding must be identical at the receiver.
func (s *Sender) SealBound(payload, binding []byte) ([]byte, error) {
	if len(payload) > MaxPlaintext {
		return nil, ErrPacket
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.next > math.MaxUint32 {
		return nil, ErrExhausted
	}
	seq := uint32(s.next)
	s.next++
	headerSize := HeaderSize
	if s.identity.Valid() {
		headerSize = V3HeaderSize
	}
	b := make([]byte, headerSize, headerSize+len(payload)+TagSize)
	if s.identity.Valid() {
		binary.BigEndian.PutUint32(b[:4], uint32(s.identity.User))
		binary.BigEndian.PutUint64(b[4:12], uint64(s.identity.Session))
	} else {
		binary.BigEndian.PutUint16(b[:2], s.slot)
	}
	binary.BigEndian.PutUint32(b[headerSize-4:], seq)
	n := nonce(s.prefix, seq)
	aad := append(append([]byte(nil), b[:headerSize]...), binding...)
	return s.aead.Seal(b, n[:], payload, aad), nil
}

type Receiver struct {
	mu          sync.Mutex
	slot        uint16
	identity    identity.Header
	prefix      [8]byte
	aead        cipher.AEAD
	highest     uint32
	initialized bool
	seen        [replaySize]uint64
}

func NewReceiver(c Context) (*Receiver, error) {
	a, err := makeAEAD(c)
	if err != nil {
		return nil, err
	}
	return &Receiver{slot: c.Slot, identity: c.Identity, prefix: c.NoncePrefix, aead: a}, nil
}

// Open authenticates the complete envelope before changing replay state.
// This reports packet receipt, not acceptance or destination delivery of frames.
func (r *Receiver) Open(packet []byte) ([]byte, error) {
	return r.OpenBound(packet, nil)
}

func (r *Receiver) OpenBound(packet, binding []byte) ([]byte, error) {
	headerSize := HeaderSize
	if r.identity.Valid() {
		headerSize = V3HeaderSize
	}
	if len(packet) < headerSize+TagSize || len(packet) > headerSize+TagSize+MaxPlaintext {
		return nil, ErrPacket
	}
	if r.identity.Valid() {
		h, err := identity.ParseHeader(packet[:identity.HeaderSize])
		if err != nil || h != r.identity {
			return nil, ErrPacket
		}
	} else if binary.BigEndian.Uint16(packet[:2]) != r.slot {
		return nil, ErrPacket
	}
	seq := binary.BigEndian.Uint32(packet[headerSize-4 : headerSize])
	n := nonce(r.prefix, seq)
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
	aad := append(append([]byte(nil), packet[:headerSize]...), binding...)
	plain, err := r.aead.Open(nil, n[:], packet[headerSize:], aad)
	if err != nil {
		return nil, ErrPacket
	}
	if !r.initialized || seq > r.highest {
		r.highest = seq
		r.initialized = true
	}
	r.seen[slot] = marker
	return plain, nil
}

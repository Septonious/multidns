// Package wire implements the Rev4 authenticated packet envelope.
// A separate session handshake supplies independent directional keys.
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
	HeaderSize   = identity.HeaderSize + 4
	TagSize      = 16
	Overhead     = HeaderSize + TagSize
	MaxPlaintext = 4096
	replaySize   = 8192
)

var (
	ErrPacket    = errors.New("invalid packet")
	ErrReplay    = errors.New("duplicate or expired packet")
	ErrExhausted = errors.New("packet numbers exhausted; establish new keys")
)

// Each direction and session requires independently derived key material.
// Slot remains part of handshake key derivation; it is not an envelope field.
type Context struct {
	Slot        uint16
	Identity    identity.Header
	Key         [32]byte
	NoncePrefix [8]byte
}

func makeAEAD(c Context) (cipher.AEAD, error) {
	if c.Slot == 0 || !c.Identity.Valid() || c.Key == ([32]byte{}) {
		return nil, ErrPacket
	}
	block, err := aes.NewCipher(c.Key[:16])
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
	return &Sender{identity: c.Identity, prefix: c.NoncePrefix, aead: a}, nil
}

func (s *Sender) Seal(payload []byte) ([]byte, error) {
	return s.SealBound(payload, nil)
}

// SealBound authenticates the request packet number for a response without
// serializing an additional field. An exact retransmission reuses the already
// sealed ciphertext; a fresh packet always receives a new nonce.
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
	b := make([]byte, HeaderSize, HeaderSize+len(payload)+TagSize)
	binary.BigEndian.PutUint32(b[:4], uint32(s.identity.User))
	binary.BigEndian.PutUint64(b[4:12], uint64(s.identity.Session))
	binary.BigEndian.PutUint32(b[12:16], seq)
	n := nonce(s.prefix, seq)
	var aad [HeaderSize + 4]byte
	copy(aad[:], b)
	copy(aad[HeaderSize:], binding)
	return s.aead.Seal(b, n[:], payload, aad[:HeaderSize+len(binding)]), nil
}

type Receiver struct {
	mu          sync.Mutex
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
	return &Receiver{identity: c.Identity, prefix: c.NoncePrefix, aead: a}, nil
}

func (r *Receiver) Open(packet []byte) ([]byte, error) {
	return r.OpenBound(packet, nil)
}

// Authenticate the complete envelope before altering replay state. The
// packet receipt is distinct from acceptance/delivery of stream bytes.
func (r *Receiver) OpenBound(packet, binding []byte) ([]byte, error) {
	if len(packet) < Overhead || len(packet) > Overhead+MaxPlaintext || len(binding) != 0 && len(binding) != 4 {
		return nil, ErrPacket
	}
	h, err := identity.ParseHeader(packet[:identity.HeaderSize])
	if err != nil || h != r.identity {
		return nil, ErrPacket
	}
	seq := binary.BigEndian.Uint32(packet[12:16])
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
	var aad [HeaderSize + 4]byte
	copy(aad[:], packet[:HeaderSize])
	copy(aad[HeaderSize:], binding)
	plain, err := r.aead.Open(nil, n[:], packet[HeaderSize:], aad[:HeaderSize+len(binding)])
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

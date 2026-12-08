package direct

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"math"
	"time"
)

const (
	// A packet begins with user ID (2), session ID (8), Unix seconds (4),
	// sequence number (4), and an HMAC-SHA256 tag (8). Integers are big endian.
	HeaderSize   = 26
	tagOffset    = 18
	maxClockSkew = 15 * time.Second

	clientToServer byte = 0
	serverToClient byte = 1
)

var (
	errInvalidPacket = errors.New("invalid or unauthenticated direct datagram")
	errSequenceLimit = errors.New("session sequence exhausted")
)

type Key [32]byte

func ParseKey(text string) (Key, error) {
	var key Key
	if len(text) != hex.EncodedLen(len(key)) {
		return key, errors.New("expected a 64-digit hexadecimal key")
	}
	if _, err := hex.Decode(key[:], []byte(text)); err != nil {
		return Key{}, errors.New("expected a 64-digit hexadecimal key")
	}
	return key, nil
}

type sessionID struct {
	user uint16
	id   uint64
}

func packetSession(packet []byte) sessionID {
	return sessionID{binary.BigEndian.Uint16(packet), binary.BigEndian.Uint64(packet[2:])}
}

type authenticator struct {
	mac     hash.Hash
	scratch [sha256.Size]byte
}

func newAuthenticator(key Key) authenticator {
	return authenticator{mac: hmac.New(sha256.New, key[:])}
}

func (a *authenticator) tag(packet []byte, direction byte) []byte {
	a.mac.Reset()
	a.mac.Write([]byte("multidns-direct/3/udp"))
	a.mac.Write([]byte{direction})
	a.mac.Write(packet[:tagOffset])
	a.mac.Write(packet[HeaderSize:])
	return a.mac.Sum(a.scratch[:0])[:HeaderSize-tagOffset]
}

func (a *authenticator) sign(packet []byte, direction byte, session sessionID, seq uint32, now time.Time) {
	binary.BigEndian.PutUint16(packet, session.user)
	binary.BigEndian.PutUint64(packet[2:], session.id)
	binary.BigEndian.PutUint32(packet[10:], uint32(now.Unix()))
	binary.BigEndian.PutUint32(packet[14:], seq)
	copy(packet[tagOffset:HeaderSize], a.tag(packet, direction))
}

func (a *authenticator) verify(packet []byte, direction byte, now time.Time) (uint32, error) {
	seq := binary.BigEndian.Uint32(packet[14:])
	delta := now.Unix() - int64(binary.BigEndian.Uint32(packet[10:]))
	if seq == 0 || delta > int64(maxClockSkew/time.Second) ||
		delta < -int64(maxClockSkew/time.Second) ||
		!hmac.Equal(packet[tagOffset:HeaderSize], a.tag(packet, direction)) {
		return 0, errInvalidPacket
	}
	return seq, nil
}

type replayWindow struct {
	highest uint32
	bitmap  uint64
}

func (w *replayWindow) accept(seq uint32) bool {
	if seq > w.highest {
		w.bitmap = w.bitmap<<(seq-w.highest) | 1
		w.highest = seq
		return true
	}
	delta := w.highest - seq
	if delta >= 64 || w.bitmap&(uint64(1)<<delta) != 0 {
		return false
	}
	w.bitmap |= uint64(1) << delta
	return true
}

func nextSequence(seq *uint32) error {
	if *seq == math.MaxUint32 {
		return errSequenceLimit
	}
	*seq++
	return nil
}

package direct

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"math"
	"strconv"
	"time"
)

const (
	// User (4), session (8), Unix seconds (4), sequence (4), tag (8).
	HeaderSize = 28
	tagOffset = 20
	maxClockSkew = 15 * time.Second
	clientToServer byte = 0
	serverToClient byte = 1
)

var (
	errInvalidPacket = errors.New("invalid or unauthenticated direct datagram")
	errSequenceLimit = errors.New("session sequence exhausted")
)

type UserID uint32
type Key [16]byte

// ParseUserID preserves ITOM's canonical eight-digit decimal identities.
func ParseUserID(text string) (UserID, error) {
	n, err := strconv.ParseUint(text, 10, 32)
	if err != nil || len(text) != 8 || n < 10000000 || n > 99999999 || strconv.FormatUint(n, 10) != text {
		return 0, errors.New("expected an eight-digit user ID")
	}
	return UserID(n), nil
}

func (id UserID) valid() bool { return id >= 10000000 && id <= 99999999 }

func ParseKey(text string) (Key, error) {
	var key Key
	if len(text) != hex.EncodedLen(len(key)) {
		return key, errors.New("expected a 32-digit hexadecimal credential")
	}
	if _, err := hex.Decode(key[:], []byte(text)); err != nil || key == (Key{}) {
		return Key{}, errors.New("invalid credential")
	}
	return key, nil
}

// HKDF-SHA256, empty salt, one 32-byte expand block. Domain separation
// prevents reuse of the working key by ITOM's Noise authentication.
func workingKey(key Key) [32]byte {
	extract := hmac.New(sha256.New, make([]byte, sha256.Size))
	extract.Write(key[:])
	expand := hmac.New(sha256.New, extract.Sum(nil))
	expand.Write([]byte("multidns-direct/3/udp/auth"))
	expand.Write([]byte{1})
	var out [32]byte
	expand.Sum(out[:0])
	return out
}

type sessionID struct {
	user UserID
	id uint64
}

func packetSession(packet []byte) sessionID {
	return sessionID{UserID(binary.BigEndian.Uint32(packet)), binary.BigEndian.Uint64(packet[4:])}
}

type authenticator struct {
	mac hash.Hash
	scratch [sha256.Size]byte
}

func newAuthenticator(key Key) authenticator {
	k := workingKey(key)
	return authenticator{mac: hmac.New(sha256.New, k[:])}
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
	binary.BigEndian.PutUint32(packet, uint32(session.user))
	binary.BigEndian.PutUint64(packet[4:], session.id)
	binary.BigEndian.PutUint32(packet[12:], uint32(now.Unix()))
	binary.BigEndian.PutUint32(packet[16:], seq)
	copy(packet[tagOffset:HeaderSize], a.tag(packet, direction))
}

func (a *authenticator) verify(packet []byte, direction byte, now time.Time) (uint32, error) {
	if len(packet) < HeaderSize || direction > serverToClient {
		return 0, errInvalidPacket
	}
	id := packetSession(packet)
	seq := binary.BigEndian.Uint32(packet[16:])
	delta := now.Unix() - int64(binary.BigEndian.Uint32(packet[12:]))
	if !id.user.valid() || id.id == 0 || seq == 0 ||
		delta > int64(maxClockSkew/time.Second) || delta < -int64(maxClockSkew/time.Second) ||
		!hmac.Equal(packet[tagOffset:HeaderSize], a.tag(packet, direction)) {
		return 0, errInvalidPacket
	}
	return seq, nil
}

type replayWindow struct {
	highest uint32
	bitmap uint64
}

func (w *replayWindow) accept(seq uint32) bool {
	if seq == 0 { return false }
	if seq > w.highest {
		w.bitmap = w.bitmap<<(seq-w.highest) | 1
		w.highest = seq
		return true
	}
	delta := w.highest - seq
	if delta >= 64 || w.bitmap&(uint64(1)<<delta) != 0 { return false }
	w.bitmap |= uint64(1)<<delta
	return true
}

func nextSequence(seq *uint32) error {
	if *seq == math.MaxUint32 { return errSequenceLimit }
	*seq++
	return nil
}

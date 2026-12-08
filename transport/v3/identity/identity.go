// Package identity defines the proposed carrier-independent Rev3 identity.
// It does not authenticate packets or replace a carrier's cryptographic state.
package identity

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strconv"
)

const (
	UserIDSize     = 4
	SessionIDSize  = 8
	CredentialSize = 16
	HeaderSize     = UserIDSize + SessionIDSize
	MaxUsers       = 10
)

var ErrInvalid = errors.New("invalid compact identity or credential")

type UserID uint32
type SessionID uint64
type Credential [CredentialSize]byte

type Header struct {
	User    UserID
	Session SessionID
}

func (u UserID) Valid() bool { return u >= 10000000 && u <= 99999999 }

func ParseUserID(s string) (UserID, error) {
	if len(s) != 8 {
		return 0, ErrInvalid
	}
	n, err := strconv.ParseUint(s, 10, 32)
	u := UserID(n)
	if err != nil || !u.Valid() || strconv.FormatUint(n, 10) != s {
		return 0, ErrInvalid
	}
	return u, nil
}

func (u UserID) String() string { return strconv.FormatUint(uint64(u), 10) }

func (h Header) Valid() bool { return h.User.Valid() && h.Session != 0 }

// The compact identity prefix is exactly 12 bytes. It is not a complete
// wire packet and must be cryptographically bound by the eventual carrier.
func (h Header) MarshalBinary() ([]byte, error) {
	if !h.Valid() {
		return nil, ErrInvalid
	}
	b := make([]byte, HeaderSize)
	binary.BigEndian.PutUint32(b[:UserIDSize], uint32(h.User))
	binary.BigEndian.PutUint64(b[UserIDSize:], uint64(h.Session))
	return b, nil
}

func ParseHeader(b []byte) (Header, error) {
	if len(b) != HeaderSize {
		return Header{}, ErrInvalid
	}
	h := Header{User: UserID(binary.BigEndian.Uint32(b[:UserIDSize])), Session: SessionID(binary.BigEndian.Uint64(b[UserIDSize:]))}
	if !h.Valid() {
		return Header{}, ErrInvalid
	}
	return h, nil
}

func NewSessionID() (SessionID, error) {
	var b [SessionIDSize]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			return 0, err
		}
		if n := SessionID(binary.BigEndian.Uint64(b[:])); n != 0 {
			return n, nil
		}
	}
}

// ParseCredential accepts only the new 128-bit format. Existing 256-bit ITOM
// PSKs are deliberately rejected rather than silently truncated.
func ParseCredential(s string) (Credential, error) {
	var key Credential
	if len(s) != hex.EncodedLen(CredentialSize) {
		return key, ErrInvalid
	}
	if _, err := hex.Decode(key[:], []byte(s)); err != nil || key == (Credential{}) {
		return Credential{}, ErrInvalid
	}
	return key, nil
}

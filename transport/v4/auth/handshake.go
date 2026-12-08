// Package auth contains the isolated Rev4 handshake and identity registry.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"time"

	"github.com/Septonious/multidns/transport/v3/identity"
	"github.com/Septonious/multidns/transport/v4/wire"
)

const MinReceive = 48
const MaxReceive = 1000

var ErrHandshake = errors.New("invalid or expired Rev4 handshake")

type Keys struct {
	Send    wire.Context
	Receive wire.Context
}

// Common identity prefix, kind, Unix time, fresh client nonce, receive limit, MAC.
const HelloV4Size = identity.HeaderSize + 1 + 8 + 16 + 2 + 32

// Common identity prefix, kind, internal server slot, fresh server nonce, MAC.
const WelcomeV4Size = identity.HeaderSize + 1 + 2 + 16 + 32

type HelloV4 struct {
	Identity identity.Header
	Nonce    [16]byte
	Receive  uint16
	Packet   [HelloV4Size]byte
}

func macV4(key identity.Credential, label, domain string, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, key[:])
	h.Write([]byte("multidns/v4/dns/" + label + "\x00" + domain + "\x00"))
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

func NewHelloV4(key identity.Credential, user identity.UserID, domain string, receive int, now time.Time, diagnostic bool) (HelloV4, error) {
	var h HelloV4
	if !user.Valid() || key == (identity.Credential{}) || domain == "" || receive < MinReceive || receive > MaxReceive {
		return h, ErrHandshake
	}
	id, e := identity.NewSessionID()
	if e != nil {
		return h, e
	}
	h.Identity = identity.Header{User: user, Session: id}
	prefix, e := h.Identity.MarshalBinary()
	if e != nil {
		return h, e
	}
	if _, e = rand.Read(h.Nonce[:]); e != nil {
		return h, e
	}
	h.Receive = uint16(receive)
	b := h.Packet[:]
	copy(b[:12], prefix)
	b[12] = 1
	label := "hello"
	if diagnostic {
		b[12] = 3
		label = "diagnostic"
	}
	binary.BigEndian.PutUint64(b[13:21], uint64(now.Unix()))
	copy(b[21:37], h.Nonce[:])
	binary.BigEndian.PutUint16(b[37:39], h.Receive)
	copy(b[39:], macV4(key, label, domain, b[:39]))
	return h, nil
}

func ParseHelloV4(key identity.Credential, domain string, b []byte, now time.Time, diagnostic bool) (HelloV4, error) {
	var h HelloV4
	kind := byte(1)
	label := "hello"
	if diagnostic {
		kind = 3
		label = "diagnostic"
	}
	if key == (identity.Credential{}) || domain == "" || len(b) != HelloV4Size || b[12] != kind {
		return h, ErrHandshake
	}
	id, e := identity.ParseHeader(b[:12])
	if e != nil {
		return h, ErrHandshake
	}
	if !hmac.Equal(b[39:], macV4(key, label, domain, b[:39])) {
		return h, ErrHandshake
	}
	ts := int64(binary.BigEndian.Uint64(b[13:21]))
	if ts < now.Unix()-90 || ts > now.Unix()+90 {
		return h, ErrHandshake
	}
	h.Receive = binary.BigEndian.Uint16(b[37:39])
	if h.Receive < MinReceive || h.Receive > MaxReceive {
		return h, ErrHandshake
	}
	h.Identity = id
	copy(h.Nonce[:], b[21:37])
	copy(h.Packet[:], b)
	return h, nil
}

func deriveV4(key identity.Credential, domain string, h HelloV4, w []byte, server bool) Keys {
	salt := sha256.Sum256(append(append([]byte("multidns/v4/dns/"+domain+"\x00"), h.Packet[:]...), w[:31]...))
	extract := hmac.New(sha256.New, salt[:])
	extract.Write(key[:])
	prk := extract.Sum(nil)
	makeContext := func(label string) wire.Context {
		expand := func(info string) []byte {
			m := hmac.New(sha256.New, prk)
			m.Write([]byte(info))
			m.Write([]byte{1})
			return m.Sum(nil)
		}
		c := wire.Context{Slot: binary.BigEndian.Uint16(w[13:15]), Identity: h.Identity}
		copy(c.Key[:16], expand("multidns/v4/dns/"+label+"/aes128"))
		copy(c.NoncePrefix[:], expand("multidns/v4/dns/"+label+"/nonce"))
		return c
	}
	up, down := makeContext("client-to-server"), makeContext("server-to-client")
	if server {
		return Keys{Send: down, Receive: up}
	}
	return Keys{Send: up, Receive: down}
}

func NewWelcomeV4(key identity.Credential, domain string, h HelloV4, slot uint16) ([]byte, Keys, error) {
	if slot == 0 || key == (identity.Credential{}) || !h.Identity.Valid() || h.Packet[12] != 1 {
		return nil, Keys{}, ErrHandshake
	}
	b := make([]byte, WelcomeV4Size)
	prefix, e := h.Identity.MarshalBinary()
	if e != nil {
		return nil, Keys{}, e
	}
	copy(b[:12], prefix)
	b[12] = 2
	binary.BigEndian.PutUint16(b[13:15], slot)
	if _, e = rand.Read(b[15:31]); e != nil {
		return nil, Keys{}, e
	}
	copy(b[31:], macV4(key, "welcome", domain, h.Packet[:], b[:31]))
	return b, deriveV4(key, domain, h, b, true), nil
}

func AcceptWelcomeV4(key identity.Credential, domain string, h HelloV4, b []byte) (Keys, error) {
	if len(b) != WelcomeV4Size || b[12] != 2 || binary.BigEndian.Uint16(b[13:15]) == 0 || key == (identity.Credential{}) || h.Packet[12] != 1 {
		return Keys{}, ErrHandshake
	}
	id, e := identity.ParseHeader(b[:12])
	if e != nil || id != h.Identity || !hmac.Equal(b[31:], macV4(key, "welcome", domain, h.Packet[:], b[:31])) {
		return Keys{}, ErrHandshake
	}
	return deriveV4(key, domain, h, b, false), nil
}

func DiagnosticReplyV4(key identity.Credential, domain string, packet []byte, now time.Time) ([]byte, error) {
	h, e := ParseHelloV4(key, domain, packet, now, true)
	if e != nil {
		return nil, e
	}
	return macV4(key, "diagnostic-reply", domain, h.Packet[:]), nil
}
func VerifyDiagnosticV4(key identity.Credential, domain string, h HelloV4, reply []byte) bool {
	return h.Packet[12] == 3 && hmac.Equal(reply, macV4(key, "diagnostic-reply", domain, h.Packet[:]))
}

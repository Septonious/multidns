package session

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"time"

	"github.com/Septonious/multidns/transport/v2/wire"
	"github.com/Septonious/multidns/transport/v3/identity"
)

// Common identity prefix, kind, Unix time, fresh client nonce, receive limit, MAC.
const HelloV3Size = identity.HeaderSize + 1 + 8 + 16 + 2 + 32

// Common identity prefix, kind, internal server slot, fresh server nonce, MAC.
const WelcomeV3Size = identity.HeaderSize + 1 + 2 + 16 + 32

type HelloV3 struct {
	Identity identity.Header
	Nonce    [16]byte
	Receive  uint16
	Packet   [HelloV3Size]byte
}

func macV3(key identity.Credential, label, domain string, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, key[:])
	h.Write([]byte("multidns/v3/dns/" + label + "\x00" + domain + "\x00"))
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

func NewHelloV3(key identity.Credential, user identity.UserID, domain string, receive int, now time.Time, diagnostic bool) (HelloV3, error) {
	var h HelloV3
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
	copy(b[39:], macV3(key, label, domain, b[:39]))
	return h, nil
}

func ParseHelloV3(key identity.Credential, domain string, b []byte, now time.Time, diagnostic bool) (HelloV3, error) {
	var h HelloV3
	kind := byte(1)
	label := "hello"
	if diagnostic {
		kind = 3
		label = "diagnostic"
	}
	if key == (identity.Credential{}) || domain == "" || len(b) != HelloV3Size || b[12] != kind {
		return h, ErrHandshake
	}
	id, e := identity.ParseHeader(b[:12])
	if e != nil {
		return h, ErrHandshake
	}
	if !hmac.Equal(b[39:], macV3(key, label, domain, b[:39])) {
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

func deriveV3(key identity.Credential, domain string, h HelloV3, w []byte, server bool) Keys {
	salt := sha256.Sum256(append(append([]byte("multidns/v3/dns/"+domain+"\x00"), h.Packet[:]...), w[:31]...))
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
		copy(c.Key[:16], expand("multidns/v3/dns/"+label+"/aes128"))
		copy(c.NoncePrefix[:], expand("multidns/v3/dns/"+label+"/nonce"))
		return c
	}
	up, down := makeContext("client-to-server"), makeContext("server-to-client")
	if server {
		return Keys{Send: down, Receive: up}
	}
	return Keys{Send: up, Receive: down}
}

func NewWelcomeV3(key identity.Credential, domain string, h HelloV3, slot uint16) ([]byte, Keys, error) {
	if slot == 0 || key == (identity.Credential{}) || !h.Identity.Valid() || h.Packet[12] != 1 {
		return nil, Keys{}, ErrHandshake
	}
	b := make([]byte, WelcomeV3Size)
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
	copy(b[31:], macV3(key, "welcome", domain, h.Packet[:], b[:31]))
	return b, deriveV3(key, domain, h, b, true), nil
}

func AcceptWelcomeV3(key identity.Credential, domain string, h HelloV3, b []byte) (Keys, error) {
	if len(b) != WelcomeV3Size || b[12] != 2 || binary.BigEndian.Uint16(b[13:15]) == 0 || key == (identity.Credential{}) || h.Packet[12] != 1 {
		return Keys{}, ErrHandshake
	}
	id, e := identity.ParseHeader(b[:12])
	if e != nil || id != h.Identity || !hmac.Equal(b[31:], macV3(key, "welcome", domain, h.Packet[:], b[:31])) {
		return Keys{}, ErrHandshake
	}
	return deriveV3(key, domain, h, b, false), nil
}

func DiagnosticReplyV3(key identity.Credential, domain string, packet []byte, now time.Time) ([]byte, error) {
	h, e := ParseHelloV3(key, domain, packet, now, true)
	if e != nil {
		return nil, e
	}
	return macV3(key, "diagnostic-reply", domain, h.Packet[:]), nil
}
func VerifyDiagnosticV3(key identity.Credential, domain string, h HelloV3, reply []byte) bool {
	return h.Packet[12] == 3 && hmac.Equal(reply, macV3(key, "diagnostic-reply", domain, h.Packet[:]))
}

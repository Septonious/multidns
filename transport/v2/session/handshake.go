// Package session contains v2 session establishment and key lifecycle.
package session

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"time"

	"github.com/Septonious/multidns/transport/v2/wire"
)

const (
	HelloSize   = 1 + 8 + 16 + 2 + 32
	WelcomeSize = 1 + 2 + 16 + 32
	MinReceive  = 48
	MaxReceive  = 1000
)

var ErrHandshake = errors.New("invalid or expired v2 handshake")

type Hello struct {
	Nonce   [16]byte
	Receive uint16
	Packet  [HelloSize]byte
}

type Keys struct {
	Send    wire.Context
	Receive wire.Context
}

func mac(key []byte, label, domain string, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte("multidns/v2/" + label + "\x00" + domain + "\x00"))
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

func NewHello(key, domain string, receive int, now time.Time) (Hello, error) {
	var h Hello
	if len(key) < 16 || domain == "" || receive < MinReceive || receive > MaxReceive {
		return h, ErrHandshake
	}
	if _, err := rand.Read(h.Nonce[:]); err != nil {
		return h, err
	}
	h.Receive = uint16(receive)
	b := h.Packet[:]
	b[0] = 1
	binary.BigEndian.PutUint64(b[1:9], uint64(now.Unix()))
	copy(b[9:25], h.Nonce[:])
	binary.BigEndian.PutUint16(b[25:27], h.Receive)
	copy(b[27:], mac([]byte(key), "hello", domain, b[:27]))
	return h, nil
}

func ParseHello(key, domain string, b []byte, now time.Time) (Hello, error) {
	var h Hello
	if len(key) < 16 || domain == "" || len(b) != HelloSize || b[0] != 1 {
		return h, ErrHandshake
	}
	if !hmac.Equal(b[27:], mac([]byte(key), "hello", domain, b[:27])) {
		return h, ErrHandshake
	}
	ts := int64(binary.BigEndian.Uint64(b[1:9]))
	if ts < now.Unix()-90 || ts > now.Unix()+90 {
		return h, ErrHandshake
	}
	h.Receive = binary.BigEndian.Uint16(b[25:27])
	if h.Receive < MinReceive || h.Receive > MaxReceive {
		return h, ErrHandshake
	}
	copy(h.Nonce[:], b[9:25])
	copy(h.Packet[:], b)
	return h, nil
}

func derive(key, domain string, h Hello, w []byte, server bool) Keys {
	slot := binary.BigEndian.Uint16(w[1:3])
	// Extract the PSK with a salt bound to the entire authenticated transcript.
	salt := sha256.Sum256(append(append([]byte("multidns/v2/"+domain+"\x00"), h.Packet[:]...), w[:19]...))
	extract := hmac.New(sha256.New, salt[:])
	extract.Write([]byte(key))
	prk := extract.Sum(nil)
	makeContext := func(label string) wire.Context {
		// Independent HKDF-Expand blocks for each key and nonce prefix.
		expand := func(info string) []byte {
			h := hmac.New(sha256.New, prk)
			h.Write([]byte(info))
			h.Write([]byte{1})
			return h.Sum(nil)
		}
		c := wire.Context{Slot: slot}
		copy(c.Key[:], expand("multidns/v2/"+label+"/key"))
		copy(c.NoncePrefix[:], expand("multidns/v2/"+label+"/nonce"))
		return c
	}
	up, down := makeContext("client-to-server"), makeContext("server-to-client")
	if server {
		return Keys{Send: down, Receive: up}
	}
	return Keys{Send: up, Receive: down}
}

func NewWelcome(key, domain string, h Hello, slot uint16) ([]byte, Keys, error) {
	if slot == 0 || len(key) < 16 {
		return nil, Keys{}, ErrHandshake
	}
	b := make([]byte, WelcomeSize)
	b[0] = 2
	binary.BigEndian.PutUint16(b[1:3], slot)
	if _, err := rand.Read(b[3:19]); err != nil {
		return nil, Keys{}, err
	}
	copy(b[19:], mac([]byte(key), "welcome", domain, h.Packet[:], b[:19]))
	return b, derive(key, domain, h, b, true), nil
}

func AcceptWelcome(key, domain string, h Hello, b []byte) (Keys, error) {
	if len(b) != WelcomeSize || b[0] != 2 || binary.BigEndian.Uint16(b[1:3]) == 0 ||
		!hmac.Equal(b[19:], mac([]byte(key), "welcome", domain, h.Packet[:], b[:19])) {
		return Keys{}, ErrHandshake
	}
	return derive(key, domain, h, b, false), nil
}

// DiagnosticRequest uses a separate authentication domain from session
// negotiation. A valid diagnostic never authorizes or allocates a session.
func DiagnosticRequest(key, domain string, now time.Time) (Hello, error) {
	return NewHello(key, "diagnostic/"+domain, MinReceive, now)
}
func DiagnosticReply(key, domain string, packet []byte, now time.Time) ([]byte, error) {
	h, e := ParseHello(key, "diagnostic/"+domain, packet, now)
	if e != nil {
		return nil, e
	}
	return mac([]byte(key), "diagnostic-reply", domain, h.Packet[:]), nil
}
func VerifyDiagnostic(key, domain string, h Hello, reply []byte) bool {
	return hmac.Equal(reply, mac([]byte(key), "diagnostic-reply", domain, h.Packet[:]))
}

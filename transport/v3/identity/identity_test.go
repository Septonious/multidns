package identity

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestIdentityVector(t *testing.T) {
	u, err := ParseUserID("12345678")
	if err != nil || u.String() != "12345678" {
		t.Fatal("user", err)
	}
	h := Header{User: u, Session: 0x0102030405060708}
	b, err := h.MarshalBinary()
	if err != nil || hex.EncodeToString(b) != "00bc614e0102030405060708" {
		t.Fatal("header", hex.EncodeToString(b), err)
	}
	got, err := ParseHeader(b)
	if err != nil || got != h {
		t.Fatal("round trip", got, err)
	}
	for _, n := range []int{0, 4, 8, 11, 13, 16, 28} {
		if _, err := ParseHeader(make([]byte, n)); err == nil {
			t.Fatalf("accepted length %d", n)
		}
	}
	bad := append([]byte(nil), b...)
	clear(bad[4:])
	if _, err := ParseHeader(bad); err == nil {
		t.Fatal("zero session")
	}
	clear(bad[:4])
	copy(bad[4:], b[4:])
	if _, err := ParseHeader(bad); err == nil {
		t.Fatal("invalid user")
	}
}

func TestUserAndCredentialValidation(t *testing.T) {
	for _, s := range []string{"00000001", "1234567", "123456789", "+1234567", "1234abcd", "１２３４５６７８"} {
		if _, err := ParseUserID(s); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	for _, s := range []string{"10000000", "99999999"} {
		if _, err := ParseUserID(s); err != nil {
			t.Fatal(err)
		}
	}
	key, err := ParseCredential("00112233445566778899aabbccddeeff")
	if err != nil || !bytes.Equal(key[:], []byte{0, 17, 34, 51, 68, 85, 102, 119, 136, 153, 170, 187, 204, 221, 238, 255}) {
		t.Fatal("credential vector failed")
	}
	for _, s := range []string{"", "00000000000000000000000000000000", "00112233445566778899aabbccddeeff00", "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff", "zz112233445566778899aabbccddeeff"} {
		if _, err := ParseCredential(s); err == nil {
			t.Fatal("accepted invalid credential")
		}
	}
	if id, err := NewSessionID(); err != nil || id == 0 {
		t.Fatal("session generation", err)
	}
}

func FuzzHeader(f *testing.F) {
	f.Add([]byte{0, 188, 97, 78, 1, 2, 3, 4, 5, 6, 7, 8})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		h, err := ParseHeader(b)
		if err != nil {
			return
		}
		packed, err := h.MarshalBinary()
		if err != nil || !bytes.Equal(packed, b) {
			t.Fatal("noncanonical header")
		}
	})
}

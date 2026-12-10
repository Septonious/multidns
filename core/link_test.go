package core

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestImportLinkRoundTrip(t *testing.T) {
	p := Profile{ProtocolVersion: 4, Adaptive: true, Domain: "t.fixture.test", ClientID: "12345678",
		Key: "00112233445566778899aabbccddeeff", DefaultAction: "tunnel",
		Groups: []Group{{Name: "g", Resolvers: []string{"1.1.1.1", "8.8.8.8"}}}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	link, err := BuildImportLink(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link, ImportLinkScheme) {
		t.Fatalf("missing scheme: %q", link)
	}
	got, err := ParseImportLink(link)
	if err != nil {
		t.Fatal(err)
	}
	if got.Domain != p.Domain || got.ClientID != p.ClientID || got.Key != p.Key {
		t.Fatalf("identity not preserved: %+v", got)
	}
	if got.ProtocolVersion != 4 || !got.Adaptive || got.DefaultAction != "tunnel" {
		t.Fatalf("not a ready rev4 adaptive profile: %+v", got)
	}
	res := []string{}
	for _, g := range got.Groups {
		res = append(res, g.Resolvers...)
	}
	if len(res) != 2 {
		t.Fatalf("bootstrap resolvers lost: %v", res)
	}
}

func TestParseImportLinkRejects(t *testing.T) {
	enc := func(s string) string { return ImportLinkScheme + base64.RawURLEncoding.EncodeToString([]byte(s)) }
	cases := map[string]string{
		"empty":          "",
		"wrong scheme":   "http://example.com",
		"bad base64":     ImportLinkScheme + "!!!not-base64!!!",
		"wrong version":  enc(`{"v":2,"d":"t.test","u":"12345678","k":"00112233445566778899aabbccddeeff","r":["1.1.1.1"]}`),
		"no resolvers":   enc(`{"v":1,"d":"t.test","u":"12345678","k":"00112233445566778899aabbccddeeff"}`),
		"short uid":      enc(`{"v":1,"d":"t.test","u":"123","k":"00112233445566778899aabbccddeeff","r":["1.1.1.1"]}`),
		"bad credential": enc(`{"v":1,"d":"t.test","u":"12345678","k":"short","r":["1.1.1.1"]}`),
		"unknown field":  enc(`{"v":1,"d":"t.test","u":"12345678","k":"00112233445566778899aabbccddeeff","r":["1.1.1.1"],"x":1}`),
	}
	for name, link := range cases {
		if _, err := ParseImportLink(link); err == nil {
			t.Fatalf("accepted bad link (%s)", name)
		}
	}
}

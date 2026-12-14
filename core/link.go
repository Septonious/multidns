package core

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// ImportLinkScheme prefixes a compact, shareable MultiDNS connection link.
const ImportLinkScheme = "multidns://"

// importLink carries credentials and the client-owned candidate pool.
// Treat the entire string as a secret.
type importLink struct {
	Version   int      `json:"v"`
	Domain    string   `json:"d"`
	User      string   `json:"u"`
	Key       string   `json:"k"`
	Resolvers []string `json:"r"`
	Name      string   `json:"n,omitempty"`
}

// ErrImportLink is returned for a malformed or unsupported import link. It
// deliberately carries no detail about the link's contents, which hold a secret
// credential.
var ErrImportLink = errors.New("invalid MultiDNS import link")

// ParseImportLink decodes exactly one Rev4 profile with automatic pairing.
func ParseImportLink(link string) (Profile, error) {
	s := strings.TrimSpace(link)
	if !strings.HasPrefix(s, ImportLinkScheme) {
		return Profile{}, ErrImportLink
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(s, ImportLinkScheme))
	if err != nil {
		return Profile{}, ErrImportLink
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var l importLink
	if err := dec.Decode(&l); err != nil || dec.Decode(new(any)) != io.EOF || l.Version != 1 || len(l.Resolvers) == 0 {
		return Profile{}, ErrImportLink
	}
	p := Profile{
		ProtocolVersion: 4,
		Adaptive:        true,
		Window:          8,
		Domain:          l.Domain,
		ClientID:        l.User,
		Key:             l.Key,
		Name:            l.Name,
		DefaultAction:   "tunnel",
		Pool:            l.Resolvers,
	}
	if err := p.validateInput(); err != nil {
		return Profile{}, ErrImportLink
	}
	return p, nil
}

// BuildImportLink encodes the connect-relevant fields of a Rev4 profile into a
// shareable multidns:// link. Resolvers from every group and the candidate pool
// are included once each. Used to mint links for users and in tests.
func BuildImportLink(p Profile) (string, error) {
	p = p.clone()
	if p.ProtocolVersion != 4 || p.validateInput() != nil {
		return "", ErrImportLink
	}
	raw, err := json.Marshal(importLink{Version: 1, Domain: p.Domain, User: p.ClientID, Key: p.Key, Resolvers: p.Pool, Name: p.Name})
	if err != nil {
		return "", err
	}
	return ImportLinkScheme + base64.RawURLEncoding.EncodeToString(raw), nil
}

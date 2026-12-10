package core

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// ImportLinkScheme prefixes a compact, shareable MultiDNS connection link.
const ImportLinkScheme = "multidns://"

// importLink is the wire form of a MultiDNS import link: the tunnel server
// domain, the user's ITOM-compatible identity (an eight-digit UID and a 128-bit
// hex credential, reused from transport/v3/identity, never minted here) and a
// bootstrap resolver list. The authoritative resolver list and the qualification
// caches are server-owned and refreshed after connect; the bootstrap resolvers
// only have to be enough to reach the server the first time. Field names are
// one letter to keep the link short.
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

// ParseImportLink decodes a multidns:// link into a ready, validated Profile for
// a standalone Rev4 connection. The resolvers in the link seed the first
// connection only; the server owns the live list.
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
	if err := dec.Decode(&l); err != nil || l.Version != 1 || len(l.Resolvers) == 0 {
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
		Groups:          []Group{{Name: "Server", Resolvers: append([]string(nil), l.Resolvers...)}},
	}
	if err := p.Validate(); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// BuildImportLink encodes the connect-relevant fields of a Rev4 profile into a
// shareable multidns:// link. Resolvers from every group and the candidate pool
// are included once each. Used to mint links for users and in tests.
func BuildImportLink(p Profile) (string, error) {
	seen := map[string]bool{}
	resolvers := []string{}
	add := func(list []string) {
		for _, r := range list {
			if r = strings.TrimSpace(r); r != "" && !seen[r] {
				seen[r] = true
				resolvers = append(resolvers, r)
			}
		}
	}
	for _, g := range p.Groups {
		add(g.Resolvers)
	}
	add(p.Pool)
	if p.Domain == "" || p.ClientID == "" || p.Key == "" || len(resolvers) == 0 {
		return "", ErrImportLink
	}
	raw, err := json.Marshal(importLink{Version: 1, Domain: p.Domain, User: p.ClientID, Key: p.Key, Resolvers: resolvers, Name: p.Name})
	if err != nil {
		return "", err
	}
	return ImportLinkScheme + base64.RawURLEncoding.EncodeToString(raw), nil
}

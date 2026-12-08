package auth

import (
	"encoding/json"
	"errors"
	"github.com/Septonious/multidns/transport/v3/identity"
	"io"
	"strings"
)

var ErrRegistry = errors.New("invalid Rev4 user registry")

type Registry struct {
	users map[identity.UserID]identity.Credential
}

// ParseRegistry validates a bounded, explicit user registry. Duplicate JSON
// keys are rejected instead of silently overwritten. No secret is logged.
func ParseRegistry(raw string) (*Registry, error) {
	if len(raw) == 0 || len(raw) > 8192 {
		return nil, ErrRegistry
	}
	d := json.NewDecoder(strings.NewReader(raw))
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return nil, ErrRegistry
	}
	users := make(map[identity.UserID]identity.Credential)
	keys := make(map[identity.Credential]bool)
	for d.More() {
		tok, e = d.Token()
		name, ok := tok.(string)
		if e != nil || !ok {
			return nil, ErrRegistry
		}
		var secret string
		if e = d.Decode(&secret); e != nil {
			return nil, ErrRegistry
		}
		id, e := identity.ParseUserID(name)
		if e != nil {
			return nil, ErrRegistry
		}
		key, e := identity.ParseCredential(secret)
		if e != nil {
			return nil, ErrRegistry
		}
		if _, ok = users[id]; ok || keys[key] || len(users) >= identity.MaxUsers {
			return nil, ErrRegistry
		}
		users[id] = key
		keys[key] = true
	}
	tok, e = d.Token()
	if e != nil || tok != json.Delim('}') || len(users) == 0 {
		return nil, ErrRegistry
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, ErrRegistry
	}
	return &Registry{users: users}, nil
}

func (r *Registry) Len() int {
	if r == nil {
		return 0
	}
	return len(r.users)
}

// KeyForHello selects a key only. It must not be used as evidence of
// authentication; the caller must verify the full handshake MAC and lifetime.
func (r *Registry) KeyForHello(packet []byte) (identity.Credential, error) {
	if r == nil || len(packet) != HelloV4Size {
		return identity.Credential{}, ErrHandshake
	}
	h, e := identity.ParseHeader(packet[:identity.HeaderSize])
	if e != nil {
		return identity.Credential{}, ErrHandshake
	}
	k, ok := r.users[h.User]
	if !ok {
		return identity.Credential{}, ErrHandshake
	}
	return k, nil
}

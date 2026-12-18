// Package auth implements the short-lived HMAC join tickets shared by the
// Nakama control plane (issuer) and the Go Zone (verifier). The signing key
// never leaves the server side; the client only transports the token.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ProtocolVersion is the ticket's claim version — its own namespace,
// synced between the control plane (which signs) and the zone (which
// verifies) through the zone heartbeat; independent of the wire Version.
// v2 (M6-2A): the claims gained rl (verified realm) and cr (global
// character reference); v1 tickets are refused explicitly.
const ProtocolVersion uint8 = 2

// Ticket errors.
var (
	ErrMalformed   = errors.New("auth: malformed ticket")
	ErrSignature   = errors.New("auth: bad signature")
	ErrExpired     = errors.New("auth: expired ticket")
	ErrNotYetValid = errors.New("auth: ticket not yet valid")
	ErrZone        = errors.New("auth: wrong zone")
	ErrVersion     = errors.New("auth: wrong protocol version")
	ErrReplay      = errors.New("auth: nonce already used")
	ErrRealm       = errors.New("auth: realm outside the playable range")
)

// Claims are the ticket payload (C2 of IMPLEMENTATION_BLUEPRINT.md).
// Playable realm codes (NetProtocol.Realm): the control plane signs only
// open realms; a ticket outside this range is refused as defense in depth
// (M6-2A — RejectRealm).
const (
	RealmMin uint8 = 1
	RealmMax uint8 = 3
)

type Claims struct {
	UserID        string `json:"uid"`
	CharacterID   string `json:"cid"`
	CharacterName string `json:"name"`
	ZoneID        string `json:"zone"`
	IssuedAt      int64  `json:"iat"` // unix seconds
	ExpiresAt     int64  `json:"exp"`
	Nonce         string `json:"n"`
	Protocol      uint8  `json:"pv"`
	// Realm is the server-verified faction of the character (M6-2A §1.3);
	//0 or out-of-range refuses the ticket with ErrRealm.
	Realm uint8 `json:"rl"`
	// CharRef is the global character reference — the unique session key
	// (M6-2A §2). Optional: test-signed tickets without it fall back to
	// CharacterID in the verifier.
	CharRef string `json:"cr"`
}

// DefaultTTL is the ticket lifetime used by the control plane.
const DefaultTTL = 30 * time.Second

// Sign returns "b64url(claims).b64url(hmac-sha256)".
func Sign(c Claims, key []byte) (string, error) {
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	sig := mac(body, key)
	return body + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func mac(body string, key []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(body))
	return h.Sum(nil)
}

// Verify checks signature, expiry, zone and protocol version. now is the
// verification time; a small clock-skew allowance tolerates iat drift.
func Verify(token string, key []byte, now time.Time, zoneID string) (Claims, error) {
	var zero Claims
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return zero, ErrMalformed
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return zero, ErrMalformed
	}
	if !hmac.Equal(sig, mac(parts[0], key)) {
		return zero, ErrSignature
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return zero, ErrMalformed
	}
	var c Claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return zero, ErrMalformed
	}
	unix := now.Unix()
	if unix > c.ExpiresAt {
		return zero, ErrExpired
	}
	if c.IssuedAt > unix+60 {
		return zero, ErrNotYetValid
	}
	if c.ZoneID != zoneID {
		return zero, ErrZone
	}
	if c.Protocol != ProtocolVersion {
		return zero, ErrVersion
	}
	if c.Realm < RealmMin || c.Realm > RealmMax {
		return zero, ErrRealm
	}
	if c.UserID == "" || c.CharacterID == "" || c.Nonce == "" {
		return zero, ErrMalformed
	}
	return c, nil
}

// NonceCache rejects a nonce that was already consumed until its ticket would
// have expired anyway (single-use tickets).
type NonceCache struct {
	entries map[string]int64 // nonce -> expiry unix
}

// NewNonceCache creates an empty replay cache.
func NewNonceCache() *NonceCache {
	return &NonceCache{entries: make(map[string]int64)}
}

// Use records the nonce and returns ErrReplay when it was already present
// (and not yet expired).
func (n *NonceCache) Use(nonce string, expiresAt int64, now time.Time) error {
	n.gc(now)
	if exp, ok := n.entries[nonce]; ok && exp > now.Unix() {
		return ErrReplay
	}
	n.entries[nonce] = expiresAt
	return nil
}

func (n *NonceCache) gc(now time.Time) {
	for k, exp := range n.entries {
		if exp <= now.Unix() {
			delete(n.entries, k)
		}
	}
}

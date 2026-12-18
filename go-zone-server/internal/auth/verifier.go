package auth

import (
	"time"

	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/zone"
)

// Verifier adapts the Eldmark/Nakama HMAC ticket format to the tickfire
// zone.AdmissionVerifier interface: signature + claims + single-use nonce.
type Verifier struct {
	Key    []byte
	ZoneID string
	Nonces *NonceCache
}

// NewVerifier creates a verifier for one zone.
func NewVerifier(key []byte, zoneID string) *Verifier {
	return &Verifier{Key: key, ZoneID: zoneID, Nonces: NewNonceCache()}
}

// Verify implements zone.AdmissionVerifier.
func (v *Verifier) Verify(ticket string, now time.Time) (zone.Identity, uint8, error) {
	claims, err := Verify(ticket, v.Key, now, v.ZoneID)
	if err != nil {
		return zone.Identity{}, rejectCode(err), err
	}
	if err := v.Nonces.Use(claims.Nonce, claims.ExpiresAt, now); err != nil {
		return zone.Identity{}, protocol.RejectReplay, err
	}
	// The session key is the GLOBAL character reference when the control
	// plane supplied one (M6-2A §2: two accounts sharing a display name
	// must not collide in the framework's per-character session table);
	// test-signed tickets without cr fall back to their character id. The
	// game receives the legacy storage key and the verified realm through
	// the bounded AppData blob it interprets itself.
	key := claims.CharacterID
	if claims.CharRef != "" {
		key = claims.CharRef
	}
	return zone.Identity{
		UserID:        claims.UserID,
		CharacterID:   key,
		CharacterName: claims.CharacterName,
		ZoneID:        claims.ZoneID,
		AppData:       EncodeAppData(claims.CharacterID, claims.Realm),
	}, 0, nil
}

func rejectCode(err error) uint8 {
	switch err {
	case ErrExpired:
		return protocol.RejectExpired
	case ErrReplay:
		return protocol.RejectReplay
	case ErrZone:
		return protocol.RejectWrongZone
	case ErrVersion:
		return protocol.RejectVersion
	case ErrRealm:
		return protocol.RejectRealm
	default:
		return protocol.RejectBadTicket
	}
}

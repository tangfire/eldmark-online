package auth

import "encoding/json"

// AppData is the game-interpreted blob the verifier attaches to the join
// identity (tickfire zone.Identity.AppData, M6-2A §1.6): the legacy,
// storage-scoped character id and the verified realm. The framework only
// carries it (bounded by zone.MaxIdentityAppData); decoding and every rule
// built on it live here and in the game adapter.
type AppData struct {
	LegacyCharacterID string `json:"lcid"`
	Realm             uint8  `json:"rl"`
}

// EncodeAppData serializes the join app-data. The struct is fixed and small
// (names are ≤32 bytes), far under the framework's512 B cap.
func EncodeAppData(legacyCharacterID string, realm uint8) []byte {
	b, err := json.Marshal(AppData{LegacyCharacterID: legacyCharacterID, Realm: realm})
	if err != nil {
		// Marshaling this struct cannot fail; fall back to the empty blob
		// so a caller never panics inside the auth path.
		return nil
	}
	return b
}

// DecodeAppData parses the join app-data; a missing/empty blob is an error
// for the slice (every production ticket carries it since ticket pv2).
func DecodeAppData(b []byte) (AppData, error) {
	var ad AppData
	if len(b) == 0 {
		return ad, ErrMalformed
	}
	if err := json.Unmarshal(b, &ad); err != nil {
		return ad, ErrMalformed
	}
	return ad, nil
}

package auth

import (
	"testing"
	"time"
)

var testKey = []byte("test-ticket-key-0123456789")

func sampleClaims() Claims {
	now := time.Unix(1_700_000_000, 0)
	return Claims{
		UserID: "user-1", CharacterID: "char-1", CharacterName: "Ana",
		ZoneID: "vado_gris", IssuedAt: now.Unix(), ExpiresAt: now.Add(DefaultTTL).Unix(),
		Nonce: "nonce-abc", Protocol: ProtocolVersion,
	}
}

func TestSignVerifyRoundTrip(t *testing.T) {
	c := sampleClaims()
	tok, err := Sign(c, testKey)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Verify(tok, testKey, time.Unix(1_700_000_010, 0), "vado_gris")
	if err != nil {
		t.Fatal(err)
	}
	if got.UserID != c.UserID || got.CharacterID != c.CharacterID || got.Nonce != c.Nonce {
		t.Fatalf("claims mismatch: %+v", got)
	}
}

func TestVerifyRejectsTamperedTicket(t *testing.T) {
	c := sampleClaims()
	tok, _ := Sign(c, testKey)

	// Flip a character of the payload.
	body := []byte(tok)
	body[3] ^= 0x01
	if _, err := Verify(string(body), testKey, time.Unix(1_700_000_010, 0), "vado_gris"); err == nil {
		t.Fatal("tampered payload accepted")
	}

	// Wrong key.
	if _, err := Verify(tok, []byte("other-key-other-key-other"), time.Unix(1_700_000_010, 0), "vado_gris"); err != ErrSignature {
		t.Fatalf("wrong key err = %v", err)
	}

	// Malformed.
	for _, bad := range []string{"", "a", "a.b.c", "..", "novalue"} {
		if _, err := Verify(bad, testKey, time.Unix(1_700_000_010, 0), "vado_gris"); err == nil {
			t.Fatalf("malformed %q accepted", bad)
		}
	}
}

func TestVerifyRejectsExpiredWrongZoneWrongVersion(t *testing.T) {
	c := sampleClaims()
	tok, _ := Sign(c, testKey)
	now := time.Unix(1_700_000_010, 0)

	if _, err := Verify(tok, testKey, now.Add(time.Minute), "vado_gris"); err != ErrExpired {
		t.Fatalf("expired err = %v", err)
	}
	if _, err := Verify(tok, testKey, now, "other_zone"); err != ErrZone {
		t.Fatalf("zone err = %v", err)
	}

	c2 := c
	c2.Protocol = 99
	tok2, _ := Sign(c2, testKey)
	if _, err := Verify(tok2, testKey, now, "vado_gris"); err != ErrVersion {
		t.Fatalf("version err = %v", err)
	}
}

func TestNonceCacheRejectsReplay(t *testing.T) {
	cache := NewNonceCache()
	now := time.Unix(1_700_000_000, 0)
	exp := now.Add(DefaultTTL).Unix()

	if err := cache.Use("n1", exp, now); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if err := cache.Use("n1", exp, now); err != ErrReplay {
		t.Fatalf("replay err = %v", err)
	}
	// After the ticket expired the nonce may be reused (nothing to replay).
	later := time.Unix(exp+1, 0)
	if err := cache.Use("n1", exp, later); err != nil {
		t.Fatalf("expired nonce reuse: %v", err)
	}
}

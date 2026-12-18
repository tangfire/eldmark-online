package main

// M6-2A §1.3 — identity intent rules at the unit level: first creation,
// one-time legacy completion, and the explicit conflicts (never silent
// overwrites) for name and realm, plus the join_zone RPC path that signs
// the STORED identity (not the payload) into the ticket.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

func TestValidateRealmOpenSet(t *testing.T) {
	// Vado opens Vardheim (1) and Solmarch (2); Askarra (3) stays closed.
	if err := ValidateRealm(1); err != nil {
		t.Fatalf("realm1: %v", err)
	}
	if err := ValidateRealm(2); err != nil {
		t.Fatalf("realm2: %v", err)
	}
	for _, bad := range []int{0, 3, -1, 99} {
		if err := ValidateRealm(bad); !errors.Is(err, ErrRealmInvalid) {
			t.Fatalf("realm %d: err = %v, want ErrRealmInvalid", bad, err)
		}
	}
	if !OpenRealms[1] || !OpenRealms[2] || OpenRealms[3] {
		t.Fatalf("OpenRealms = %v", OpenRealms)
	}
}

func TestIdentityIntentFillsOnceAndConflictsExplicitly(t *testing.T) {
	// Fresh record: name and realm fill exactly once.
	st := NewCharacterState("u", "c", "", 0)
	if err := applyIdentityIntent(st, "Ana", 1); err != nil {
		t.Fatalf("first fill: %v", err)
	}
	if st.Name != "Ana" || st.Realm != 1 {
		t.Fatalf("after fill: name=%q realm=%d", st.Name, st.Realm)
	}
	// The same values again: no-op, no error (idempotent rejoin).
	if err := applyIdentityIntent(st, "Ana", 1); err != nil {
		t.Fatalf("same values: %v", err)
	}
	// Different values: EXPLICIT conflicts, the record never changes.
	if err := applyIdentityIntent(st, "Boris", 1); !errors.Is(err, ErrNameConflict) {
		t.Fatalf("renamed: %v", err)
	}
	if err := applyIdentityIntent(st, "Ana", 2); !errors.Is(err, ErrRealmConflict) {
		t.Fatalf("realm change: %v", err)
	}
	if st.Name != "Ana" || st.Realm != 1 {
		t.Fatalf("conflict overwrote identity: %+v", st)
	}
	// Absent payload fields are "no opinion", never a conflict.
	if err := applyIdentityIntent(st, "", 0); err != nil {
		t.Fatalf("empty intent: %v", err)
	}
	// A closed realm is refused even on a blank record.
	blank := NewCharacterState("u", "c2", "", 0)
	if err := applyIdentityIntent(blank, "Cyra", 3); !errors.Is(err, ErrRealmInvalid) {
		t.Fatalf("closed realm: %v", err)
	}
}

func TestLegacyArchiveCompletesExactlyOnce(t *testing.T) {
	// A pre-M6-2A archive: name and equipment exist, realm was never set
	// (Realm=0) — the documented one-time completion path.
	st := NewCharacterState("u", "legacy", "OldHero", 0)
	st.XP = 400
	st.Gold = 7
	if err := applyIdentityIntent(st, "", 1); err != nil {
		t.Fatalf("legacy completion: %v", err)
	}
	if st.Realm != 1 || st.Name != "OldHero" || st.XP != 400 || st.Gold != 7 {
		t.Fatalf("completion damaged the archive: %+v", st)
	}
	// A later different realm is a conflict, not a second completion.
	if err := applyIdentityIntent(st, "", 2); !errors.Is(err, ErrRealmConflict) {
		t.Fatalf("second completion: %v", err)
	}
	// The intent alone does NOT bind the global charref (bindCharRef runs
	// inside the join's mutate), so the record is not yet on join_zone's
	// read-only fast path — the join test below completes it there.
	if identityComplete(st) {
		t.Fatal("intent without charref must not report complete")
	}
	// Without a realm the record is NOT complete either (join must finish
	// it) — both guards keep legacy blanks on the completion path.
	noRealm := NewCharacterState("u", "x", "Hero", 0)
	if identityComplete(noRealm) {
		t.Fatal("realm-less identity reported complete")
	}
}

// joinHarness runs the REAL rpcJoinZone closure against the fake store
// (empty registry → static config fallback) and returns the parsed
// response or the mapped error.
func joinHarness(t *testing.T, store *fakeSocialStore, userID string, payload string) (map[string]any, error) {
	t.Helper()
	cfg := zoneConfig{
		ZoneID: "vado_gris", Host: "127.0.0.1", Port: 24700,
		TicketKey: []byte("identity-test-key"), TTL: 30 * time.Second,
		Protocol: 2, SimVer: 1,
	}
	reg := newZoneRegistry(time.Minute)
	fn := rpcJoinZone(cfg, reg, store)
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, userID)
	out, err := fn(ctx, silentLogger{}, nil, nil, payload)
	if err != nil {
		return nil, err
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("join response: %v (%s)", err, out)
	}
	return resp, nil
}

// ticketClaimsOf decodes the ticket signTicket produces: base64url
// claims body + "." + base64url HMAC (two segments, not a JWT) — the
// identity the ZONE will verify.
func ticketClaimsOf(t *testing.T, ticket string) map[string]any {
	t.Helper()
	parts := strings.Split(ticket, ".")
	if len(parts) != 2 {
		t.Fatalf("ticket shape: %d segments, want 2 (body.sig)", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("ticket body: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatalf("ticket claims json: %v", err)
	}
	return claims
}

func TestJoinZoneSignsStoredIdentityAndRealmIntent(t *testing.T) {
	ctxStore := newFakeSocialStore()

	// First join with a full intent: creates the character, binds the
	// charref and signs the STORED identity into the ticket.
	resp, err := joinHarness(t, ctxStore, "u-join", `{"character_id":"char-j1","character_name":"Joiner","realm":1}`)
	if err != nil {
		t.Fatalf("first join: %v", err)
	}
	claims := ticketClaimsOf(t, resp["ticket"].(string))
	if int(claims["rl"].(float64)) != 1 {
		t.Fatalf("ticket realm = %v, want 1", claims["rl"])
	}
	if cr, _ := claims["cr"].(string); cr == "" {
		t.Fatalf("ticket missing charref: %v", claims)
	}
	if claims["name"] != "Joiner" {
		t.Fatalf("ticket name = %v", claims["name"])
	}

	// Rejoin with a CONFLICTING realm: explicit FAILED_PRECONDITION, and
	// the stored identity must be untouched.
	_, err = joinHarness(t, ctxStore, "u-join", `{"character_id":"char-j1","character_name":"Joiner","realm":2}`)
	re, ok := err.(*runtime.Error)
	if !ok || re.Code != 9 || !strings.Contains(re.Message, "realm") {
		t.Fatalf("conflicting realm: %v", err)
	}
	st, found, lerr := peekCharacter(context.Background(), ctxStore, "u-join", "char-j1")
	if lerr != nil || !found || st.Realm != 1 {
		t.Fatalf("conflict overwrote the record: found=%v st=%+v err=%v", found, st, lerr)
	}

	// A closed realm is INVALID_ARGUMENT before anything is written.
	_, err = joinHarness(t, ctxStore, "u-join", `{"character_id":"char-j2","character_name":"Two","realm":3}`)
	re, ok = err.(*runtime.Error)
	if !ok || re.Code != 3 {
		t.Fatalf("closed realm: %v", err)
	}
	if _, found, _ := peekCharacter(context.Background(), ctxStore, "u-join", "char-j2"); found {
		t.Fatal("closed realm created a character")
	}

	// Legacy record (name set, realm blank): the join intent completes it
	// exactly once and the ticket carries the completed realm.
	legacy := NewCharacterState("u-join", "char-old", "OldHero", 0)
	body, _ := json.Marshal(legacy)
	if err := ctxStore.WriteCharacter(context.Background(), "u-join", "char-old", string(body), ""); err != nil {
		t.Fatal(err)
	}
	resp, err = joinHarness(t, ctxStore, "u-join", `{"character_id":"char-old","character_name":"OldHero","realm":2}`)
	if err != nil {
		t.Fatalf("legacy join: %v", err)
	}
	claims = ticketClaimsOf(t, resp["ticket"].(string))
	if int(claims["rl"].(float64)) != 2 {
		t.Fatalf("legacy ticket realm = %v, want 2", claims["rl"])
	}
	if claims["name"] != "OldHero" {
		t.Fatalf("legacy ticket name = %v", claims["name"])
	}

	// Realm-less join with no intent: FAILED_PRECONDITION ErrRealmUnset,
	// never an opaque internal error.
	_, err = joinHarness(t, ctxStore, "u-join", `{"character_id":"char-j3","character_name":"NoRealm"}`)
	re, ok = err.(*runtime.Error)
	if !ok || re.Code != 9 || !strings.Contains(re.Message, "realm") {
		t.Fatalf("unset realm: %v", err)
	}
}

func TestIdentityErrorsAreExplicitCodes(t *testing.T) {
	// The mapping contract: identity problems never fall through to the
	// opaque INTERNAL default (they did before M6-2A §1.3 was tested).
	for _, tc := range []struct {
		err  error
		code int
	}{
		{ErrRealmConflict, 9},
		{ErrNameConflict, 9},
		{ErrRealmUnset, 9},
		{ErrNameUnset, 9},
		{ErrRealmInvalid, 3},
	} {
		mapped := mapZoneErr(tc.err)
		re, ok := mapped.(*runtime.Error)
		if !ok || re.Code != tc.code {
			t.Fatalf("mapZoneErr(%v) = %v, want code %d", tc.err, mapped, tc.code)
		}
		mapped = mapProgressionErr(tc.err)
		re, ok = mapped.(*runtime.Error)
		if !ok || re.Code != tc.code {
			t.Fatalf("mapProgressionErr(%v) = %v, want code %d", tc.err, mapped, tc.code)
		}
	}
}

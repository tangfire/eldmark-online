package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"
)

// --- fake storage ---------------------------------------------------------

type fakeRecord struct {
	value   string
	version string
	owner   string
}

// fakeStore scripts the Nakama Storage semantics the store relies on:
// owner-scoped reads, compare-and-swap writes, unconditional create ("").
type fakeStore struct {
	mu             sync.Mutex
	chars          map[string]*fakeRecord
	writeConflicts int // inject this many version conflicts, then succeed
	versionSeq     int
	writes         int // attempted writes (includes OCC-conflicted attempts)
	committed      int // writes that actually landed
	reads          int
	// refs is the charref:<ref> index (M6-2A); system-owned like the real
	// storage object.
	refs map[string]string
	// names is the charname:<lower> find index (M6-2A §6).
	names map[string]string
}

// requireJSONObject mirrors Nakama's storage write validation
// (core_storage.go: valid JSON whose first non-space byte is '{'): the
// fakes reject anything else, so a bare-string value fails HERE instead
// of against the real container.
func requireJSONObject(value string) error {
	b := []byte(value)
	if len(b) == 0 || !json.Valid(b) {
		return errors.New("storage write failed: value must be a JSON-encoded object")
	}
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("storage write failed: value must be a JSON-encoded object")
	}
	return nil
}

func newFakeStore() *fakeStore {
	return &fakeStore{chars: map[string]*fakeRecord{}, refs: map[string]string{},
		names: map[string]string{}}
}

// recordKey scopes a record by OWNER plus character (M6-2C-NIGHT-02 H6):
// two accounts may share one legacy CharacterID; the fake must model the
// real Nakama storage identity (collection, key, owner) and never merge
// them under a bare character key.
func recordKey(userID, characterID string) string { return userID + "\x00" + characterID }

func (f *fakeStore) ReadCharacter(_ context.Context, userID, characterID string) (string, string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	rec, ok := f.chars[recordKey(userID, characterID)]
	if !ok || rec.owner != userID {
		return "", "", false, nil // owner filter: foreign data is invisible
	}
	return rec.value, rec.version, true, nil
}

func (f *fakeStore) WriteCharacter(_ context.Context, userID, characterID, value, version string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	if err := requireJSONObject(value); err != nil {
		return err
	}
	if f.writeConflicts > 0 {
		f.writeConflicts--
		return errors.New("storage write failed: version mismatch")
	}
	rec, ok := f.chars[recordKey(userID, characterID)]
	if version != "" {
		if !ok || rec.version != version {
			return errors.New("storage write failed: version mismatch")
		}
	}
	if !ok {
		f.versionSeq++
		f.chars[recordKey(userID, characterID)] = &fakeRecord{value: value, version: strconv.Itoa(f.versionSeq), owner: userID}
		f.committed++
		return nil
	}
	f.versionSeq++
	rec.value = value
	rec.version = strconv.Itoa(f.versionSeq)
	rec.owner = userID
	f.committed++
	return nil
}

// WriteRefIndex upserts the charref index (M6-2A), system-owned.
func (f *fakeStore) WriteRefIndex(_ context.Context, ref, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := requireJSONObject(value); err != nil {
		return err
	}
	f.refs[ref] = value
	return nil
}

// ReadRefIndex resolves charref:<ref>.
func (f *fakeStore) ReadRefIndex(_ context.Context, ref string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.refs[ref]
	return v, ok, nil
}

// WriteNameIndex upserts charname:<lower> → ref (M6-2A §6).
func (f *fakeStore) WriteNameIndex(_ context.Context, lowerName, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The production encoding wraps the ref in a JSON object; store the
	// same bytes so reads round-trip like the real backend.
	value, err := json.Marshal(map[string]string{"ref": ref})
	if err != nil {
		return err
	}
	if err := requireJSONObject(string(value)); err != nil {
		return err
	}
	f.names[lowerName] = string(value)
	return nil
}

// ReadNameIndex resolves a normalized name to a ref.
func (f *fakeStore) ReadNameIndex(_ context.Context, lowerName string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.names[lowerName]
	if !ok {
		return "", false, nil
	}
	var rec struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal([]byte(v), &rec); err != nil {
		return "", false, err
	}
	return rec.Ref, true, nil
}

// --- curve ----------------------------------------------------------------

func TestLevelCurveMatchesAdvancement(t *testing.T) {
	// advancement.md: level1 ->800 XP, level2 ->1820, cap60, total1,327,360.
	if got := XPToNext(1); got != 800 {
		t.Fatalf("xp to level2 = %d, want 800", got)
	}
	if got := XPToNext(2); got != 1820 {
		t.Fatalf("xp to level3 = %d, want 1820", got)
	}
	total := 0
	for l := 1; l < MaxLevel; l++ {
		total += XPToNext(l)
		if XPToNext(l) <= 0 {
			t.Fatalf("non-positive requirement at level %d", l)
		}
	}
	if total != 1_327_360 {
		t.Fatalf("total XP = %d, want 1327360", total)
	}
	if LevelForXP(0) != 1 || LevelForXP(799) != 1 || LevelForXP(800) != 2 {
		t.Fatalf("level boundaries wrong: %d %d %d",
			LevelForXP(0), LevelForXP(799), LevelForXP(800))
	}
	if LevelForXP(int64(total)) != MaxLevel {
		t.Fatalf("cap level = %d, want %d", LevelForXP(int64(total)), MaxLevel)
	}
	if LevelForXP(int64(total)*10) != MaxLevel {
		t.Fatal("overflow beyond cap must stay at the cap")
	}
}

// --- state rules ----------------------------------------------------------

func TestAddGoldGuards(t *testing.T) {
	st := NewCharacterState("u", "c", "N", 1)
	if err := st.AddGold(100); err != nil || st.Gold != 100 {
		t.Fatalf("gain: gold=%d err=%v", st.Gold, err)
	}
	// Negative that would go below zero: refused as a whole.
	if err := st.AddGold(-101); !errors.Is(err, ErrBadAmount) || st.Gold != 100 {
		t.Fatalf("overdraft: gold=%d err=%v", st.Gold, err)
	}
	// Legal spend.
	if err := st.AddGold(-40); err != nil || st.Gold != 60 {
		t.Fatalf("spend: gold=%d err=%v", st.Gold, err)
	}
	// Gain beyond the cap clamps (progression.md §5).
	st.Gold = GoldCap - 10
	if err := st.AddGold(100); err != nil || st.Gold != GoldCap {
		t.Fatalf("cap clamp: gold=%d err=%v", st.Gold, err)
	}
	// Negative XP and absurd grants refused.
	if err := st.AddXP(-1); !errors.Is(err, ErrBadAmount) {
		t.Fatalf("negative xp: %v", err)
	}
	if err := st.AddXP(MaxSettleXP + 1); !errors.Is(err, ErrBadAmount) {
		t.Fatalf("oversized xp: %v", err)
	}
}

func TestEquipValidation(t *testing.T) {
	st := NewCharacterState("u", "c", "N", 1)
	// Happy path: the starter sword leaves the bag for the weapon slot.
	if err := st.Equip(1); err != nil {
		t.Fatalf("equip starter: %v", err)
	}
	if !st.Equipped("rusty_sword") {
		t.Fatal("sword not equipped")
	}
	if err := st.Equip(1); !errors.Is(err, ErrAlreadyEquipped) {
		t.Fatalf("re-equip: %v", err)
	}
	// Unknown uid: not in the bag.
	if err := st.Equip(9999); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("unknown uid: %v", err)
	}
	// uid 4 is the starter potion stack: a consumable has no equipment slot.
	if err := st.Equip(4); !errors.Is(err, ErrIllegalItem) {
		t.Fatalf("uid4 consumable equip: %v", err)
	}
	st.Items = append(st.Items, Item{UID: 9, DefID: "royal_blade", Count: 1, Container: ContainerBag, Slot: -1})
	if err := st.Equip(9); !errors.Is(err, ErrCannotEquip) {
		t.Fatalf("level gate: %v", err)
	}
	// Illegal definition (unknown def id) is refused.
	st.Items = append(st.Items, Item{UID: 10, DefID: "no_such_def", Count: 1, Container: ContainerBag, Slot: -1})
	if err := st.Equip(10); !errors.Is(err, ErrIllegalItem) {
		t.Fatalf("illegal def: %v", err)
	}
}

func TestStaleAndForeignStateRejected(t *testing.T) {
	st := NewCharacterState("u", "c", "N", 1)
	if err := st.CheckLoaded("u"); err != nil {
		t.Fatalf("own state: %v", err)
	}
	if err := st.CheckLoaded("other"); !errors.Is(err, ErrForbiddenUser) {
		t.Fatalf("foreign user: %v", err)
	}
	st.Format = StateFormat + 1
	if err := st.CheckLoaded("u"); !errors.Is(err, ErrStaleState) {
		t.Fatalf("future format: %v", err)
	}
}

// --- idempotency, OCC and concurrency -------------------------------------

func TestSettleIdempotentAndConflictRetry(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	const user, char = "user-1", "char-1"
	// Profile exists (the client reads it before entering the zone).
	if _, err := readCharacter(ctx, store, user, char, true); err != nil {
		t.Fatal(err)
	}
	grant := SettleGrant{GrantID: "kill:z:1:9", CharacterID: char, UserID: user, XP: 40, Gold: 2}

	apply := func() (*CharacterState, error) {
		return mutateCharacter(ctx, store, user, char, false, func(s *CharacterState) error {
			if !appendSettled(s, grant.GrantID) {
				return errSettleDuplicate
			}
			if err := s.AddXP(grant.XP); err != nil {
				return err
			}
			return s.AddGold(grant.Gold)
		})
	}
	// Injected OCC conflict: the write misses once, the loop re-reads and
	// re-applies (conflict retry path).
	store.writeConflicts = 1
	st, err := apply()
	if err != nil {
		t.Fatalf("first settle with conflict: %v", err)
	}
	if st.XP != 40 || st.Gold != 2 || len(st.SettledGrants) != 1 {
		t.Fatalf("after first: xp=%d gold=%d grants=%v", st.XP, st.Gold, st.SettledGrants)
	}
	// Duplicate grant: rejected without a write.
	if _, err := apply(); !errors.Is(err, errSettleDuplicate) {
		t.Fatalf("duplicate settle: %v", err)
	}
	writesAfter := store.writes
	if _, err := apply(); !errors.Is(err, errSettleDuplicate) {
		t.Fatalf("second duplicate: %v", err)
	}
	if store.writes != writesAfter {
		t.Fatal("duplicate settle must not write")
	}
	st, err = readCharacter(ctx, store, user, char, false)
	if err != nil || st.XP != 40 || st.Gold != 2 {
		t.Fatalf("final: xp=%d gold=%d err=%v", st.XP, st.Gold, err)
	}
}

func TestConcurrentSettlesApplyOnce(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	const user, char = "user-1", "char-1"
	if _, err := readCharacter(ctx, store, user, char, true); err != nil {
		t.Fatal(err)
	}
	grant := SettleGrant{GrantID: "kill:z:2:9", CharacterID: char, UserID: user, XP: 400, Gold: 50}

	var wg sync.WaitGroup
	applied := make(chan bool, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := mutateCharacter(ctx, store, user, char, false, func(s *CharacterState) error {
				if !appendSettled(s, grant.GrantID) {
					return errSettleDuplicate
				}
				if err := s.AddXP(grant.XP); err != nil {
					return err
				}
				return s.AddGold(grant.Gold)
			})
			applied <- err == nil
		}()
	}
	wg.Wait()
	close(applied)
	okCount := 0
	for ok := range applied {
		if ok {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("applied=%d, want exactly1 (idempotent grant)", okCount)
	}
	st, err := readCharacter(ctx, store, user, char, false)
	if err != nil {
		t.Fatal(err)
	}
	if st.XP != 400 || st.Gold != 50 || len(st.SettledGrants) != 1 {
		t.Fatalf("after race: xp=%d gold=%d grants=%v", st.XP, st.Gold, st.SettledGrants)
	}
}

func TestConcurrentEquipKeepsConsistency(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	const user, char = "user-1", "char-1"
	if _, err := readCharacter(ctx, store, user, char, true); err != nil {
		t.Fatal(err)
	}
	// Two different items raced with an injected conflict: both end equipped.
	store.writeConflicts = 1
	equip := func(uid int64) error {
		_, err := mutateCharacter(ctx, store, user, char, false, func(s *CharacterState) error {
			return s.Equip(uid)
		})
		return err
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, uid := range []int64{1, 2} {
		wg.Add(1)
		go func(u int64) {
			defer wg.Done()
			errs <- equip(u)
		}(uid)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("equip: %v", err)
		}
	}
	st, err := readCharacter(ctx, store, user, char, false)
	if err != nil {
		t.Fatal(err)
	}
	equipped := 0
	for _, it := range st.Items {
		if it.Container == ContainerEquipment {
			equipped++
		}
	}
	if equipped != 2 {
		t.Fatalf("equipped=%d, want2 (sword + vest)", equipped)
	}
}

// --- signatures and payload guards ----------------------------------------

func TestSettleSignature(t *testing.T) {
	key := []byte("shared-zone-key")
	g := SettleGrant{GrantID: "g1", CharacterID: "c1", UserID: "u1", XP: 10, Gold: 1}
	g.Sig = SignSettle(g, key)
	if !VerifySettle(g, key) {
		t.Fatal("valid signature rejected")
	}
	g.XP = 999999 // tamper after signing
	if VerifySettle(g, key) {
		t.Fatal("tampered grant accepted")
	}
	g.XP = 10
	g.Sig = "AAAA"
	if VerifySettle(g, key) {
		t.Fatal("garbage signature accepted")
	}
	// The signed string is order-fixed: a different key never verifies.
	if VerifySettle(g, []byte("other")) {
		t.Fatal("wrong key accepted")
	}
	body, err := MarshalSettle(g)
	if err != nil || len(body) == 0 || body[0] != '"' {
		t.Fatalf("HTTP body must be a JSON string: %s err=%v", string(body), err)
	}
}

// goldenSettleSignature is the cross-repo contract with go-zone-server
// internal/reward (same vector pinned there): both sides must agree on the
// canonical string and HMAC.
func TestGoldenSettleSignature(t *testing.T) {
	g := SettleGrant{GrantID: "g1", CharacterID: "c1", UserID: "u1", XP: 10, Gold: 1}
	g.Sig = SignSettle(g, []byte("shared-zone-key-0123456789abcdef"))
	const want = "eE8pjKGdqByy6t3Mhxq_Ecrzz2aisLxBWRXVX8l0uW4"
	if g.Sig != want {
		t.Fatalf("golden settle signature changed: got %s want %s", g.Sig, want)
	}
	if !VerifySettle(g, []byte("shared-zone-key-0123456789abcdef")) {
		t.Fatal("golden signature does not verify")
	}
}

func TestPayloadUserGuard(t *testing.T) {
	if err := checkPayloadUser("u1", ""); err != nil {
		t.Fatalf("absent user_id: %v", err)
	}
	if err := checkPayloadUser("u1", "u1"); err != nil {
		t.Fatalf("matching user_id: %v", err)
	}
	if err := checkPayloadUser("u1", "u2"); !errors.Is(err, ErrForbiddenUser) {
		t.Fatalf("stolen user_id: %v", err)
	}
}

func TestClaimRewardIdempotent(t *testing.T) {
	st := NewCharacterState("u", "c", "N", 1)
	gained, err := st.ClaimReward("daily:2026-12-15", DailyXP(1))
	if err != nil || gained != DailyXP(1) {
		t.Fatalf("first claim: gained=%d err=%v", gained, err)
	}
	if st.XP != gained {
		t.Fatalf("xp=%d, want %d", st.XP, gained)
	}
	if _, err := st.ClaimReward("daily:2026-12-15", DailyXP(1)); !errors.Is(err, ErrAlreadyClaimed) {
		t.Fatalf("duplicate claim: %v", err)
	}
	if st.XP != gained {
		t.Fatal("duplicate claim changed XP")
	}
	// Daily XP follows the level (0.06 * r(L)).
	if DailyXP(1) != 360 {
		t.Fatalf("daily xp at level1 = %d, want 360 (0.06*6000)", DailyXP(1))
	}
}

// TestProfileJSONShape pins the wire payload fields the Godot client reads.
func TestProfileJSONShape(t *testing.T) {
	st := NewCharacterState("u", "char-prog", "Prog", 2)
	st.XP = 800
	st.Normalize()
	out, err := json.Marshal(profileOf(st))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"character_id", "name", "realm", "level",
		"xp_total", "xp_to_next", "gold", "bag_slots", "items", "updated_at"} {
		if _, ok := parsed[key]; !ok {
			t.Fatalf("profile missing %q: %s", key, string(out))
		}
	}
	if int(parsed["level"].(float64)) != 2 {
		t.Fatalf("derived level = %v, want2", parsed["level"])
	}
}

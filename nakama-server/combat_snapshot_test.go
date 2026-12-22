package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/heroiclabs/nakama-common/runtime"
)

func snapshotTestKey() []byte { return []byte("snapshot-test-key") }

func signedSnapshotPayload(t *testing.T, key []byte, userID, characterID, charRef string) string {
	t.Helper()
	req := CombatSnapshotRequest{UserID: userID, CharacterID: characterID, CharRef: charRef}
	req.Sig = SignCombatSnapshotRequest(req, key)
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func callSnapshotRPC(t *testing.T, store storageIO, key []byte, payload string) (CombatSnapshot, error) {
	t.Helper()
	fn := rpcCombatSnapshot(store, key)
	out, err := fn(context.Background(), silentLogger{}, nil, nil, payload)
	if err != nil {
		return CombatSnapshot{}, err
	}
	var snap CombatSnapshot
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatalf("snapshot response: %v (%s)", err, out)
	}
	return snap, nil
}

func rpcCode(err error) int {
	var rerr *runtime.Error
	if errors.As(err, &rerr) {
		return int(rerr.Code)
	}
	return 0
}

func TestCombatSnapshotFromSaveEquipmentAndVersion(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	key := snapshotTestKey()

	st, err := mutateCharacter(ctx, store, "u-e", "c-e", true, func(s *CharacterState) error {
		s.Name, s.Realm = "Eve", 1
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if st.Revision != 1 || st.CharRef == "" {
		t.Fatalf("fresh state revision=%d charref=%q, want 1/bound", st.Revision, st.CharRef)
	}

	// Default save: nothing equipped -> base reference armor, no weapons,
	// damage scale 1.0 and level derived from XP.
	payload := signedSnapshotPayload(t, key, "u-e", "c-e", st.CharRef)
	snap, err := callSnapshotRPC(t, store, key, payload)
	if err != nil {
		t.Fatalf("default snapshot: %v", err)
	}
	if snap.Format != CombatSnapshotFormat || snap.UserID != "u-e" || snap.CharacterID != "c-e" ||
		snap.CharRef != st.CharRef || snap.Name != "Eve" || snap.Realm != 1 {
		t.Fatalf("snapshot identity = %+v", snap)
	}
	if snap.Level != 1 || snap.Stats.Level != 1 || snap.Revision != 1 ||
		snap.PrimaryWeapon != 0 || snap.AltWeapon != 0 ||
		snap.Stats.PhysicalArmor != CombatBasePhysicalArmor ||
		snap.Stats.ElementalArmor != CombatBaseElementalArmor ||
		snap.Stats.DamageScale != 1.0 ||
		snap.Stats.Resistances != [6]int{} {
		t.Fatalf("default stats = %+v", snap)
	}

	// Equip the starter sword: primary weapon 6 (sword_shield), revision 2.
	equipped := func(uid int64) *CharacterState {
		t.Helper()
		s, err := mutateCharacter(ctx, store, "u-e", "c-e", false, func(s *CharacterState) error {
			return s.Equip(uid)
		})
		if err != nil {
			t.Fatalf("equip uid %d: %v", uid, err)
		}
		return s
	}
	equipped(1)
	snap, err = callSnapshotRPC(t, store, key, payload)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revision != 2 || snap.PrimaryWeapon != 6 || snap.AltWeapon != 0 {
		t.Fatalf("after sword: rev=%d primary=%d alt=%d, want 2/6/0",
			snap.Revision, snap.PrimaryWeapon, snap.AltWeapon)
	}

	// Equip the chest and helm: armor adds the slice pieces on top of the
	// reference base, revision advances every mutation.
	equipped(2) // cloth_vest: +64 physical / +102 elemental
	snap, err = callSnapshotRPC(t, store, key, payload)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revision != 3 || snap.Stats.PhysicalArmor != 393+64 ||
		snap.Stats.ElementalArmor != 347+102 {
		t.Fatalf("after vest: %+v", snap.Stats)
	}
	equipped(3) // cloth_helm: +27 physical / +44 elemental
	snap, err = callSnapshotRPC(t, store, key, payload)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revision != 4 || snap.Stats.PhysicalArmor != 393+64+27 ||
		snap.Stats.ElementalArmor != 347+102+44 {
		t.Fatalf("after helm: %+v", snap.Stats)
	}

	// Acquire and equip bow_vado: fills the alternate weapon slot (7).
	_, err = mutateCharacter(ctx, store, "u-e", "c-e", false, func(s *CharacterState) error {
		s.Items = append(s.Items, Item{UID: 6, DefID: "bow_vado", Count: 1, Container: ContainerBag, Slot: -1})
		return s.Equip(6)
	})
	if err != nil {
		t.Fatalf("add/equip bow: %v", err)
	}
	snap, err = callSnapshotRPC(t, store, key, payload)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revision != 5 || snap.PrimaryWeapon != 6 || snap.AltWeapon != 1 {
		t.Fatalf("after bow: rev=%d primary=%d alt=%d, want 5/6/1",
			snap.Revision, snap.PrimaryWeapon, snap.AltWeapon)
	}
	cur, err := readCharacter(ctx, store, "u-e", "c-e", false)
	if err != nil {
		t.Fatal(err)
	}
	slots := map[string]int{}
	for _, it := range cur.Items {
		if it.Container == ContainerEquipment {
			slots[it.DefID] = it.Slot
		}
	}
	if slots["rusty_sword"] != SlotWeapon || slots["bow_vado"] != SlotWeaponAlt ||
		slots["cloth_vest"] != SlotChest || slots["cloth_helm"] != SlotHead {
		t.Fatalf("equipment slots = %v", slots)
	}

	// A third weapon does not fit the two weapon slots.
	_, err = mutateCharacter(ctx, store, "u-e", "c-e", false, func(s *CharacterState) error {
		s.Items = append(s.Items, Item{UID: 7, DefID: "sword_shield_vado", Count: 1, Container: ContainerBag, Slot: -1})
		return s.Equip(7)
	})
	if !errors.Is(err, ErrCannotEquip) {
		t.Fatalf("third weapon = %v, want ErrCannotEquip", err)
	}

	// Level gate: royal_blade needs level 40.
	_, err = mutateCharacter(ctx, store, "u-e", "c-e", false, func(s *CharacterState) error {
		s.Items = append(s.Items, Item{UID: 8, DefID: "royal_blade", Count: 1, Container: ContainerBag, Slot: -1})
		return s.Equip(8)
	})
	if !errors.Is(err, ErrCannotEquip) {
		t.Fatalf("royal_blade at level 1 = %v, want ErrCannotEquip", err)
	}

	// XP changes level; the snapshot follows the server-derived level, and
	// the fetching RPC itself never advances the revision.
	_, err = mutateCharacter(ctx, store, "u-e", "c-e", false, func(s *CharacterState) error {
		return s.AddXP(int64(XPToNext(1)))
	})
	if err != nil {
		t.Fatal(err)
	}
	revBefore := int64(-1)
	if cur, found, err := peekCharacter(ctx, store, "u-e", "c-e"); err != nil || !found {
		t.Fatalf("peek: found=%v err=%v", found, err)
	} else {
		revBefore = cur.Revision
	}
	snap, err = callSnapshotRPC(t, store, key, payload)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Level != 2 || snap.Stats.Level != 2 || snap.Revision != revBefore {
		t.Fatalf("level up snapshot level=%d stats.level=%d rev=%d (want 2/2/%d)",
			snap.Level, snap.Stats.Level, snap.Revision, revBefore)
	}
	snapAgain, err := callSnapshotRPC(t, store, key, payload)
	if err != nil || snapAgain.Revision != revBefore {
		t.Fatalf("snapshot read changed revision: %d -> %d (%v)", snap.Revision, snapAgain.Revision, err)
	}
	t.Logf("snapshot: level=%d armor=%d/%d weapons=%d/%d revision=%d",
		snap.Level, snap.Stats.PhysicalArmor, snap.Stats.ElementalArmor,
		snap.PrimaryWeapon, snap.AltWeapon, snap.Revision)
}

func TestCombatSnapshotAuthIdentityAndOldSave(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	key := snapshotTestKey()

	// Two characters with the SAME display name, different users: snapshots
	// are isolated by (user_id, character_id, char_ref), never by name.
	if _, err := mutateCharacter(ctx, store, "u-alice", "c-alice", true, func(s *CharacterState) error {
		s.Name, s.Realm = "SameName", 1
		return s.Equip(2) // vest only -> 457 armor
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mutateCharacter(ctx, store, "u-bob", "c-bob", true, func(s *CharacterState) error {
		s.Name, s.Realm = "SameName", 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a, foundA, err := peekCharacter(ctx, store, "u-alice", "c-alice")
	if err != nil || !foundA {
		t.Fatalf("peek alice: found=%v err=%v", foundA, err)
	}
	b, foundB, err := peekCharacter(ctx, store, "u-bob", "c-bob")
	if err != nil || !foundB {
		t.Fatalf("peek bob: found=%v err=%v", foundB, err)
	}
	snapA, err := callSnapshotRPC(t, store, key, signedSnapshotPayload(t, key, "u-alice", "c-alice", a.CharRef))
	if err != nil {
		t.Fatal(err)
	}
	snapB, err := callSnapshotRPC(t, store, key, signedSnapshotPayload(t, key, "u-bob", "c-bob", b.CharRef))
	if err != nil {
		t.Fatal(err)
	}
	if snapA.Name != snapB.Name || snapA.Stats.PhysicalArmor == snapB.Stats.PhysicalArmor {
		t.Fatalf("same-name snapshots collided: A=%+v B=%+v", snapA, snapB)
	}
	if snapA.Stats.PhysicalArmor != 393+64 || snapB.Stats.PhysicalArmor != 393 {
		t.Fatalf("same-name armor A=%d B=%d", snapA.Stats.PhysicalArmor, snapB.Stats.PhysicalArmor)
	}

	// Auth failures: tampered signature, wrong charref, missing character.
	payload := signedSnapshotPayload(t, key, "u-alice", "c-alice", a.CharRef)
	if _, err := callSnapshotRPC(t, store, []byte("other-key"), payload); rpcCode(err) != 16 {
		t.Fatalf("wrong key = %v (code %d), want 16", err, rpcCode(err))
	}
	tampered := strings.Replace(payload, `"character_id":"c-alice"`, `"character_id":"c-bob"`, 1)
	if _, err := callSnapshotRPC(t, store, key, tampered); rpcCode(err) != 16 {
		t.Fatalf("tampered char = %v (code %d), want 16", err, rpcCode(err))
	}
	wrongRef := signedSnapshotPayload(t, key, "u-alice", "c-alice", "cr_someone_else")
	if _, err := callSnapshotRPC(t, store, key, wrongRef); rpcCode(err) != 7 {
		t.Fatalf("wrong charref = %v (code %d), want 7", err, rpcCode(err))
	}
	missing := signedSnapshotPayload(t, key, "u-alice", "c-missing", "")
	if _, err := callSnapshotRPC(t, store, key, missing); rpcCode(err) != 5 {
		t.Fatalf("missing character = %v (code %d), want 5", err, rpcCode(err))
	}

	// Old save compatibility: a persisted record with no revision and no
	// char_ref (pre-M6-4 format) still yields a usable snapshot at version 0.
	oldJSON := `{"format":1,"user_id":"u-old","character_id":"c-old","name":"OldHero","realm":1,"xp_total":0,"level":1,"gold":0,"bag_slots":30,"items":[{"uid":1,"def_id":"rusty_sword","count":1,"container":1,"slot":1}],"updated_at":1700000000}`
	if err := store.WriteCharacter(ctx, "u-old", "c-old", oldJSON, ""); err != nil {
		t.Fatal(err)
	}
	oldSnap, err := callSnapshotRPC(t, store, key, signedSnapshotPayload(t, key, "u-old", "c-old", ""))
	if err != nil {
		t.Fatalf("old save snapshot: %v", err)
	}
	if oldSnap.Revision != 0 || oldSnap.PrimaryWeapon != 6 || oldSnap.AltWeapon != 0 ||
		oldSnap.Stats.PhysicalArmor != 393 || oldSnap.Stats.ElementalArmor != 347 ||
		oldSnap.UserID != "u-old" || oldSnap.CharacterID != "c-old" {
		t.Fatalf("old save snapshot = %+v", oldSnap)
	}
}

// TestCombatSnapshotGoldenVector pins the cross-repo contract shared with
// go-zone-server/internal/combatsnap (the zone verifies the same request
// signature and decodes the same response shape).
func TestCombatSnapshotGoldenVector(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "combat_snapshot_v1.json"))
	if err != nil {
		t.Fatalf("read golden vector: %v", err)
	}
	var golden struct {
		Version  int                   `json:"version"`
		Key      string                `json:"key"`
		Request  CombatSnapshotRequest `json:"request"`
		Response map[string]any        `json:"response"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("parse golden vector: %v", err)
	}
	if golden.Version != 1 || golden.Key == "" {
		t.Fatalf("golden header: %+v", golden)
	}
	key := []byte(golden.Key)
	if !VerifyCombatSnapshotRequest(golden.Request, key) ||
		SignCombatSnapshotRequest(golden.Request, key) != golden.Request.Sig {
		t.Fatalf("golden request signature mismatch: want %s", golden.Request.Sig)
	}

	st := &CharacterState{
		Format: StateFormat, UserID: "u_snap", CharacterID: "c_snap", CharRef: "cr_snap",
		Name: "Snap", Realm: 1, XP: 0, Level: 1, Revision: 5, UpdatedAt: 1700000000,
		Items: []Item{
			{UID: 1, DefID: "rusty_sword", Count: 1, Container: ContainerEquipment, Slot: SlotWeapon},
			{UID: 2, DefID: "bow_vado", Count: 1, Container: ContainerEquipment, Slot: SlotWeaponAlt},
			{UID: 3, DefID: "cloth_vest", Count: 1, Container: ContainerEquipment, Slot: SlotChest},
			{UID: 4, DefID: "cloth_helm", Count: 1, Container: ContainerEquipment, Slot: SlotHead},
		},
	}
	out, err := json.Marshal(ComputeCombatSnapshot(st))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, golden.Response) {
		t.Fatalf("snapshot response differs from golden vector:\n got: %s\nwant: %v", string(out), golden.Response)
	}
}

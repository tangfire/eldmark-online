package main

// The Nakama half of the M6-2C.1c golden vector: reads the SAME
// testdata/kill_rewards_v1.json the zone constructed
// (go-zone-server/internal/game/kill_vector_test.go), verifies the
// signatures with the existing helpers, and consumes it through the
// EXISTING settlement and quest functions over the existing fakeStore —
// no new paymaster, no new quest logic.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// goldenZoneKey mirrors go-zone-server/internal/game/kill_vector_test.go
// (out-of-band test key for the committed vector — NOT a production
// secret; production signs with ZONE_TICKET_KEY at runtime).
const goldenZoneKey = "m6-2c1c-kill-vector-v1"

// killVector mirrors the committed JSON (the zone's reward.KillIntentSet
// shape; nakama's SettleGrant/GameplayEvent types share the field tags —
// that identity IS the wire contract this test pins).
type killVector struct {
	Version int    `json:"version"`
	EventID string `json:"event_id"`
	NpcName string `json:"npc_name"`
	Members []struct {
		CharRef     string `json:"char_ref"`
		UserID      string `json:"user_id"`
		CharacterID string `json:"character_id"`
		XP          int64  `json:"xp"`
		Gold        int64  `json:"gold"`
		Gray        bool   `json:"gray"`
	} `json:"members"`
	Grants []SettleGrant `json:"grants"`
	Event  GameplayEvent `json:"quest_event"`
}

func loadKillVector(t *testing.T) killVector {
	t.Helper()
	path := filepath.Join("..", "testdata", "kill_rewards_v1.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden vector: %v", err)
	}
	var v killVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("parse golden vector: %v", err)
	}
	if v.Version != 1 || len(v.Grants) == 0 || len(v.Grants) != len(v.Members) {
		t.Fatalf("vector shape: version=%d members=%d grants=%d",
			v.Version, len(v.Members), len(v.Grants))
	}
	return v
}

// settleOne applies ONE grant through the existing settlement path
// (mutateCharacter OCC + appendSettled idempotency + AddXP/AddGold) — the
// exact inner logic of rpcSettleCombat. Returns whether it applied.
func settleOne(ctx context.Context, store *fakeStore, g SettleGrant) (bool, error) {
	_, err := mutateCharacter(ctx, store, g.UserID, g.CharacterID, false,
		func(s *CharacterState) error {
			if !appendSettled(s, g.GrantID) {
				return errSettleDuplicate
			}
			if err := s.AddXP(g.XP); err != nil {
				return err
			}
			return s.AddGold(g.Gold)
		})
	if errors.Is(err, errSettleDuplicate) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// TestGoldenVectorSignaturesAndSettlement walks the full contract:
// signature verification, first settlement of every recipient, replay,
// out-of-order settlement, concurrent duplicates and a partial failure
// that converges on retry (only the missing recipient is paid).
func TestGoldenVectorSignaturesAndSettlement(t *testing.T) {
	ctx := context.Background()
	v := loadKillVector(t)
	key := []byte(goldenZoneKey)

	//1. every signature verifies with the EXISTING helpers, and the keys
	//    are exactly the documented ones.
	for i, g := range v.Grants {
		// the idempotency key is the global CharRef (H6): two accounts
		// sharing a legacy CharacterID still get distinct keys
		if g.GrantID != v.EventID+":"+v.Members[i].CharRef {
			t.Fatalf("grant %d id = %q, want %q", i, g.GrantID, v.EventID+":"+v.Members[i].CharRef)
		}
		if !VerifySettle(g, key) {
			t.Fatalf("grant %d signature failed: %+v", i, g)
		}
		if v.Members[i].CharacterID != g.CharacterID || v.Members[i].XP != g.XP ||
			v.Members[i].Gold != g.Gold {
			t.Fatalf("member %d does not match its grant: %+v vs %+v", i, v.Members[i], g)
		}
	}
	if v.Event.EventID != v.EventID || v.Event.Type != "kill_npc" ||
		v.Event.Target != v.NpcName {
		t.Fatalf("quest event = %+v", v.Event)
	}
	if !VerifyGameplay(v.Event, key) {
		t.Fatal("quest event signature failed")
	}

	//2. fresh store: every recipient settles exactly once.
	store := newFakeStore()
	for _, m := range v.Members {
		if _, err := readCharacter(ctx, store, m.UserID, m.CharacterID, true); err != nil {
			t.Fatal(err)
		}
	}
	for i, g := range v.Grants {
		applied, err := settleOne(ctx, store, g)
		if err != nil || !applied {
			t.Fatalf("grant %d first settle: applied=%v err=%v", i, applied, err)
		}
	}
	for _, m := range v.Members {
		st, err := readCharacter(ctx, store, m.UserID, m.CharacterID, false)
		if err != nil {
			t.Fatal(err)
		}
		if st.XP != m.XP || st.Gold != m.Gold {
			t.Fatalf("%s: xp=%d gold=%d, want %d/%d", m.CharacterID, st.XP, st.Gold, m.XP, m.Gold)
		}
		if len(st.SettledGrants) != 1 {
			t.Fatalf("%s: settled = %v, want exactly the one grant", m.CharacterID, st.SettledGrants)
		}
	}

	//3. replay of the WHOLE vector: every grant is a duplicate, nothing
	//    moves (the retry contract: same keys, same frozen list).
	writes := store.writes
	for _, g := range v.Grants {
		applied, err := settleOne(ctx, store, g)
		if err != nil || applied {
			t.Fatalf("replay applied=%v err=%v, want duplicate no-op", applied, err)
		}
	}
	if store.writes != writes {
		t.Fatalf("replay wrote %d times", store.writes-writes)
	}

	//4. out-of-order settlement on a fresh store converges to the same
	//    totals (per-recipient keys are independent).
	ooo := newFakeStore()
	for _, m := range v.Members {
		if _, err := readCharacter(ctx, ooo, m.UserID, m.CharacterID, true); err != nil {
			t.Fatal(err)
		}
	}
	for i := len(v.Grants) - 1; i >= 0; i-- {
		if applied, err := settleOne(ctx, ooo, v.Grants[i]); err != nil || !applied {
			t.Fatalf("ooo grant %d: applied=%v err=%v", i, applied, err)
		}
	}
	for _, m := range v.Members {
		st, _ := readCharacter(ctx, ooo, m.UserID, m.CharacterID, false)
		if st.XP != m.XP || st.Gold != m.Gold {
			t.Fatalf("ooo %s: xp=%d gold=%d, want %d/%d", m.CharacterID, st.XP, st.Gold, m.XP, m.Gold)
		}
	}

	//5. concurrent duplicates of ONE grant apply exactly once.
	conc := newFakeStore()
	if _, err := readCharacter(ctx, conc, v.Members[0].UserID, v.Members[0].CharacterID, true); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	appliedCh := make(chan bool, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := settleOne(ctx, conc, v.Grants[0])
			if err != nil {
				ok = false
			}
			appliedCh <- ok
		}()
	}
	wg.Wait()
	close(appliedCh)
	appliedCount := 0
	for ok := range appliedCh {
		if ok {
			appliedCount++
		}
	}
	if appliedCount != 1 {
		t.Fatalf("%d concurrent settles applied, want exactly1", appliedCount)
	}

	//6. PARTIAL FAILURE then retry: the first recipient settles, the
	//    second fails (simulated), a full retry converges — the paid one
	//    is a duplicate, the missing one is paid exactly once.
	partial := newFakeStore()
	for _, m := range v.Members {
		if _, err := readCharacter(ctx, partial, m.UserID, m.CharacterID, true); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := settleOne(ctx, partial, v.Grants[0]); err != nil || !ok {
		t.Fatalf("step1: applied=%v err=%v", ok, err)
	}
	// step2 FAILS before its mutation (injected failure: the second grant
	// is simply never applied — a transport error, a crashed worker, an
	// OCC give-up). No state change for recipient2.
	st1, _ := readCharacter(ctx, partial, v.Members[0].UserID, v.Members[0].CharacterID, false)
	st2, _ := readCharacter(ctx, partial, v.Members[1].UserID, v.Members[1].CharacterID, false)
	if st1.XP != v.Members[0].XP || st2.XP != 0 {
		t.Fatalf("after partial: xp=%d/%d, want %d/0", st1.XP, st2.XP, v.Members[0].XP)
	}
	// retry the WHOLE list
	for _, g := range v.Grants {
		if _, err := settleOne(ctx, partial, g); err != nil {
			t.Fatalf("retry: %v", err)
		}
	}
	st1, _ = readCharacter(ctx, partial, v.Members[0].UserID, v.Members[0].CharacterID, false)
	st2, _ = readCharacter(ctx, partial, v.Members[1].UserID, v.Members[1].CharacterID, false)
	if st1.XP != v.Members[0].XP || st1.Gold != v.Members[0].Gold {
		t.Fatalf("paid recipient double-paid: xp=%d gold=%d", st1.XP, st1.Gold)
	}
	if st2.XP != v.Members[1].XP || st2.Gold != v.Members[1].Gold {
		t.Fatalf("missing recipient not converged: xp=%d gold=%d, want %d/%d",
			st2.XP, st2.Gold, v.Members[1].XP, v.Members[1].Gold)
	}
}

// TestGoldenVectorQuestProgress consumes the SAME vector's quest event
// through the existing quest functions: both participants accept the
// daily quest, the kill advances each of them exactly once, and a replay
// of the event changes nothing.
func TestGoldenVectorQuestProgress(t *testing.T) {
	ctx := context.Background()
	v := loadKillVector(t)
	def, ok := questDef("daily_patrol") // target "*" accepts any NPC kill
	if !ok {
		t.Fatal("daily_patrol missing from the catalog")
	}
	now := int64(1700000000)

	store := newFakeStore()
	progress := map[string]*QuestProgress{}
	for _, m := range v.Members {
		if _, err := readCharacter(ctx, store, m.UserID, m.CharacterID, true); err != nil {
			t.Fatal(err)
		}
		q := &QuestProgress{}
		q.resetExpiredDaily(now)
		if err := q.Accept(def, now); err != nil {
			t.Fatalf("%s accept: %v", m.CharacterID, err)
		}
		progress[m.CharacterID] = q
	}

	apply := func() int {
		total := 0
		for _, sub := range v.Event.Participants {
			q := progress[sub.CharacterID]
			var changes []QuestAdvance
			if q.ApplyEvent(v.Event.EventID, v.Event.Type, v.Event.Target, now, &changes) {
				total += len(changes)
			}
		}
		return total
	}
	if got := apply(); got != len(v.Event.Participants) {
		t.Fatalf("first delivery advanced %d objectives, want %d", got, len(v.Event.Participants))
	}
	for id, q := range progress {
		if got := q.Active[0].Progress["kill_two"]; got != 1 {
			t.Fatalf("%s progress = %d, want1", id, got)
		}
	}
	// replay (same event id) must not advance anything
	if got := apply(); got != 0 {
		t.Fatalf("replay advanced %d objectives, want0", got)
	}
	for id, q := range progress {
		if got := q.Active[0].Progress["kill_two"]; got != 1 {
			t.Fatalf("%s progress after replay = %d, want1", id, got)
		}
	}
}

// The idempotency windows this test does NOT cover, stated honestly:
//   - Nakama crashing between two recipients' writes: each grant is one
//     OCC mutation, so a crash leaves either side unapplied and the zone's
//     retry (same ids) converges — the partial-failure case above is the
//     software-level model of it, not a process-kill test.
//   - settledCap (128) and appliedEventsCap (128) eviction: after128
//     newer grants/events an OLD id could fall out of the bounded lists
//     and re-apply. The window is bounded and documented; the production
//     fix (if ever needed) is a durable dedup store, not these tests.

// TestTwinLegacyKeysSettleSeparately is the H6 consumption half: two
// accounts sharing ONE legacy CharacterID are two storage records — the
// owner-scoped keying must keep them apart, both grants settle, and a
// replay of either never touches the other. The grants mirror exactly
// what the zone's reward.BuildKillIntents produces for this case (id =
// event:charRef, one per payee — pinned by the zone-side review test).
func TestTwinLegacyKeysSettleSeparately(t *testing.T) {
	ctx := context.Background()
	key := []byte(goldenZoneKey)
	const eventID = "kill:inst-twin#9#1:77"
	grants := []SettleGrant{
		{GrantID: eventID + ":cr_A", CharacterID: "char-Twin", UserID: "u1", XP: 40, Gold: 2},
		{GrantID: eventID + ":cr_B", CharacterID: "char-Twin", UserID: "u2", XP: 40, Gold: 2},
	}
	if grants[0].GrantID == grants[1].GrantID {
		t.Fatal("twin payees share the idempotency key")
	}
	for i := range grants {
		grants[i].Sig = SignSettle(grants[i], key)
		if !VerifySettle(grants[i], key) {
			t.Fatalf("grant %d signature failed", i)
		}
	}

	store := newFakeStore()
	for _, g := range grants {
		if _, err := readCharacter(ctx, store, g.UserID, g.CharacterID, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, g := range grants {
		if ok, err := settleOne(ctx, store, g); err != nil || !ok {
			t.Fatalf("settle %s: ok=%v err=%v", g.GrantID, ok, err)
		}
	}
	// both records exist independently with their own totals
	for _, g := range grants {
		st, err := readCharacter(ctx, store, g.UserID, g.CharacterID, false)
		if err != nil || st.XP != g.XP || st.Gold != g.Gold {
			t.Fatalf("%s/%s: xp=%d gold=%d err=%v, want %d/%d",
				g.UserID, g.CharacterID, st.XP, st.Gold, err, g.XP, g.Gold)
		}
	}
	// replaying one grant must not disturb the twin's record
	writes := store.writes
	if ok, err := settleOne(ctx, store, grants[0]); err != nil || ok {
		t.Fatalf("replay applied=%v err=%v", ok, err)
	}
	if store.writes != writes {
		t.Fatal("replay wrote to the store")
	}
	st, _ := readCharacter(ctx, store, "u2", "char-Twin", false)
	if st.XP != 40 {
		t.Fatalf("twin record changed: xp=%d", st.XP)
	}
}

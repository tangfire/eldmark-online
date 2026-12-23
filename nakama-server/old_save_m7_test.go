package main

import (
	"context"
	"encoding/json"
	"testing"
)

// M7-01 §H: old-save compatibility regression. A pre-M6-4 character JSON
// (no revision/fingerprints/inventory lists/quests/economy, legacy 3-item
// starter kit with slot -1, stale level) must load through the production
// handlers, normalize slots, recompute level and remain usable by
// inventory/merchant/consume/settle/quest RPCs without losing fields.
func TestOldSaveCompatibilityM7(t *testing.T) {
	key := []byte("old-save-key")
	store := newFakeStore()
	legacy := `{
  "format":1,"user_id":"u-old","character_id":"c-old","name":"OldHero","realm":1,
  "xp_total":0,"level":99,"gold":100,"bag_slots":30,
  "items":[
    {"uid":1,"def_id":"rusty_sword","count":1,"container":0,"slot":-1,"bound":true},
    {"uid":2,"def_id":"cloth_vest","count":1,"container":0,"slot":-1,"bound":true},
    {"uid":3,"def_id":"cloth_helm","count":1,"container":0,"slot":-1,"bound":true}
  ],
  "claimed_rewards":[],"settled_grants":[],"handoff_saves":[],"updated_at":1700000000
}`
	if err := store.WriteCharacter(context.Background(), "u-old", "c-old", legacy, ""); err != nil {
		t.Fatal(err)
	}
	ctx := invCtx("u-old")
	prof := mustCallC(t, rpcGetProfile(store), ctx, map[string]any{"character_id": "c-old"})
	if int(prof["level"].(float64)) != 1 || int64(prof["gold"].(float64)) != 100 ||
		len(prof["items"].([]any)) != 3 {
		t.Fatalf("legacy profile = %v (level must be re-derived, items kept)", prof)
	}
	cur, _, _ := peekCharacter(context.Background(), store, "u-old", "c-old")
	if cur.Revision < 1 || cur.ItemAt(ContainerBag, 0) == nil || cur.ItemAt(ContainerBag, 2) == nil {
		t.Fatalf("legacy slots not normalized/revision not stamped: rev=%d items=%+v", cur.Revision, cur.Items)
	}

	// Inventory op + fingerprint idempotency on a legacy-loaded character.
	inv := rpcInventoryOp(store)
	move := map[string]any{
		"character_id": "c-old", "op": InventoryOpMove, "request_id": "legacy-move",
		"from_container": 0, "from_slot": 0, "to_container": 0, "to_slot": 5,
		"count": 0, "expected_uid": 1,
	}
	r := mustCallC(t, inv, ctx, move)
	if r["duplicate"] != false {
		t.Fatalf("legacy inventory move: %v", r)
	}
	if d := mustCallC(t, inv, ctx, move); d["duplicate"] != true {
		t.Fatalf("legacy duplicate move: %v", d)
	}
	bad := map[string]any{
		"character_id": "c-old", "op": InventoryOpMove, "request_id": "legacy-move",
		"from_container": 0, "from_slot": 0, "to_container": 0, "to_slot": 6,
		"count": 0, "expected_uid": 1,
	}
	expectRPCCode(t, inv, ctx, bad, 9, "legacy-loaded request id reuse with different params")

	// Merchant buy + signed consume + settle + quest chain all work.
	buy := mustCallC(t, rpcMerchantBuy(store), ctx, map[string]any{
		"character_id": "c-old", "request_id": "legacy-buy", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 1,
	})
	if int64(buy["gold"].(float64)) != 94 || buy["duplicate"] != false {
		t.Fatalf("legacy buy = %v", buy)
	}
	creq := signedConsume(key, "legacy-consume", "u-old", "c-old", "potion_health")
	cr := mustCallC(t, rpcZoneConsumeItem(store, key), context.Background(), creq)
	if cr["applied"] != true || int(cr["remaining"].(float64)) != 0 {
		t.Fatalf("legacy consume = %v", cr)
	}
	gr := signedGrant(key, "legacy-grant", "u-old", "c-old", 40, 2)
	sr := mustCallC(t, rpcSettleCombat(store, key), context.Background(), gr)
	if sr["applied"] != true || int64(sr["xp_total"].(float64)) != 40 || int64(sr["gold"].(float64)) != 96 {
		t.Fatalf("legacy settle = %v", sr)
	}
	mustCallC(t, rpcAcceptQuest(store), ctx, map[string]any{"character_id": "c-old", "quest_id": "daily_patrol"})
	for i := 1; i <= 2; i++ {
		ev := signedEvent(key, "legacy-ev-"+string(rune('0'+i)), ObjectiveKillNPC, "Hollow Guard", "u-old", "c-old")
		if r := mustCallC(t, rpcProgressEvent(store, key), context.Background(), ev); r["applied"] != float64(1) {
			t.Fatalf("legacy progress %d = %v", i, r)
		}
	}
	qr := mustCallC(t, rpcClaimQuest(store), ctx, map[string]any{"character_id": "c-old", "quest_id": "daily_patrol"})
	if int64(qr["xp_gained"].(float64)) != 60 || int64(qr["gold_gained"].(float64)) != 10 {
		t.Fatalf("legacy quest claim = %v", qr)
	}
	cur, _, _ = peekCharacter(context.Background(), store, "u-old", "c-old")
	snap := ComputeCombatSnapshot(cur)
	if snap.Level != LevelForXP(cur.XP) || cur.XP != 100 || cur.Gold != 106 ||
		cur.CountItem("potion_health") != 0 || cur.Quests.IsCompleted("daily_patrol") == false {
		t.Fatalf("legacy final state xp=%d gold=%d potions=%d snapLevel=%d quests=%+v",
			cur.XP, cur.Gold, cur.CountItem("potion_health"), snap.Level, cur.Quests)
	}
	// The persisted JSON remains a valid object carrying new optional fields.
	raw, _, found, err := store.ReadCharacter(context.Background(), "u-old", "c-old")
	if err != nil || !found || !json.Valid([]byte(raw)) {
		t.Fatalf("legacy save not persisted as valid JSON: found=%v err=%v", found, err)
	}
	t.Logf("old save compatibility: legacy 3-item slot -1 save normalized; inventory/merchant/consume/settle/quest chain OK (xp=%d gold=%d rev=%d)",
		cur.XP, cur.Gold, cur.Revision)
}

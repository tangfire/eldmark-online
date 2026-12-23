package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
)

// M7-01 §C: economy/storage consistency over the production Nakama handlers
// and the in-memory OCC fakeStore (not a real database). Covers request-id
// parameter mismatches, lost responses, duplicate/late confirmations,
// service restart, quest duplicate submissions, multi-character/same-name
// isolation and concurrent purchases.

func seedConsistencyChar(t *testing.T, store *fakeStore, user, char string, gold int64) *CharacterState {
	t.Helper()
	st, err := mutateCharacter(context.Background(), store, user, char, true, func(s *CharacterState) error {
		s.Name, s.Realm = "Alex", 1
		s.Gold = 0
		return s.AddGold(gold)
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func signedConsume(key []byte, eventID, user, char, item string) ConsumeItemRequest {
	r := ConsumeItemRequest{EventID: eventID, UserID: user, CharacterID: char, ItemDefID: item, Count: 1}
	r.Sig = SignConsumeItem(r, key)
	return r
}

func signedGrant(key []byte, grantID, user, char string, xp, gold int64) SettleGrant {
	g := SettleGrant{GrantID: grantID, CharacterID: char, UserID: user, XP: xp, Gold: gold}
	g.Sig = SignSettle(g, key)
	return g
}

func signedEvent(key []byte, eventID, evType, target, user, char string) GameplayEvent {
	e := GameplayEvent{EventID: eventID, Type: evType, Target: target,
		Participants: []QuestSubject{{UserID: user, CharacterID: char}}}
	e.Sig = SignGameplay(e, key)
	return e
}

func mustCallC(t *testing.T, fn nakamaRpcFunc, ctx context.Context, payload any) map[string]any {
	t.Helper()
	r, err := callRPC(t, fn, ctx, payload)
	if err != nil {
		t.Fatalf("rpc failed: %v (payload=%+v)", err, payload)
	}
	return r
}

func expectRPCCode(t *testing.T, fn nakamaRpcFunc, ctx context.Context, payload any, want int, what string) {
	t.Helper()
	_, err := callRPC(t, fn, ctx, payload)
	if rpcCode(err) != want {
		t.Fatalf("%s: code=%d (%v), want %d", what, rpcCode(err), err, want)
	}
}

func TestConsistencyIdempotencyParameterMismatchRejected(t *testing.T) {
	key := []byte("consistency-key")
	store := newFakeStore()
	seedConsistencyChar(t, store, "u1", "c1", 100)
	ctx := invCtx("u1")

	// --- inventory_op: same request_id, different parameters is a conflict.
	inv := rpcInventoryOp(store)
	move := map[string]any{
		"character_id": "c1", "op": InventoryOpMove, "request_id": "inv-1",
		"from_container": 0, "from_slot": 3, "to_container": 0, "to_slot": 10,
		"count": 0, "expected_uid": 4,
	}
	r1 := mustCallC(t, inv, ctx, move)
	if r1["duplicate"] != false {
		t.Fatalf("first inventory op: %v", r1)
	}
	revInv := int64(r1["revision"].(float64))
	dup := mustCallC(t, inv, ctx, move)
	if dup["duplicate"] != true || int64(dup["revision"].(float64)) != revInv {
		t.Fatalf("same inventory request: %v", dup)
	}
	badMove := map[string]any{
		"character_id": "c1", "op": InventoryOpMove, "request_id": "inv-1",
		"from_container": 0, "from_slot": 3, "to_container": 0, "to_slot": 11,
		"count": 0, "expected_uid": 4,
	}
	expectRPCCode(t, inv, ctx, badMove, 9, "inventory request_id reuse with different params")
	cur, _, _ := peekCharacter(context.Background(), store, "u1", "c1")
	if cur.Revision != revInv || cur.ItemAt(ContainerBag, 10) == nil || cur.ItemAt(ContainerBag, 11) != nil {
		t.Fatalf("mismatched inventory request mutated state: rev=%d items=%+v", cur.Revision, cur.Items)
	}
	// Legacy save: only the old id list exists; replay stays duplicate-only.
	legacy := `{"format":1,"user_id":"u-old","character_id":"c-old","name":"Old","realm":1,"xp_total":0,"level":1,"gold":0,"bag_slots":30,"items":[{"uid":1,"def_id":"rusty_sword","count":1,"container":0,"slot":0,"bound":true},{"uid":2,"def_id":"cloth_vest","count":1,"container":0,"slot":1,"bound":true},{"uid":3,"def_id":"cloth_helm","count":1,"container":0,"slot":2,"bound":true},{"uid":4,"def_id":"potion_health","count":3,"container":0,"slot":3,"bound":true},{"uid":5,"def_id":"potion_stamina","count":2,"container":0,"slot":4,"bound":true}],"inventory_requests":["legacy-req"],"updated_at":1700000000}`
	if err := store.WriteCharacter(context.Background(), "u-old", "c-old", legacy, ""); err != nil {
		t.Fatal(err)
	}
	legResp := mustCallC(t, inv, invCtx("u-old"), map[string]any{
		"character_id": "c-old", "op": InventoryOpMove, "request_id": "legacy-req",
		"from_container": 0, "from_slot": 3, "to_container": 0, "to_slot": 10,
		"count": 0, "expected_uid": 4,
	})
	if legResp["duplicate"] != true {
		t.Fatalf("legacy duplicate response = %v", legResp)
	}
	oldCur, _, _ := peekCharacter(context.Background(), store, "u-old", "c-old")
	if oldCur.ItemAt(ContainerBag, 3) == nil || oldCur.ItemAt(ContainerBag, 10) != nil {
		t.Fatalf("legacy duplicate mutated state: %+v", oldCur.Items)
	}

	// --- merchant buy: same request_id with different item/count/action.
	buy := rpcMerchantBuy(store)
	sell := rpcMerchantSell(store)
	buyback := rpcMerchantBuyback(store)
	buyReq := map[string]any{
		"character_id": "c1", "request_id": "buy-1", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 2,
	}
	br := mustCallC(t, buy, ctx, buyReq)
	if int64(br["gold"].(float64)) != 88 || br["duplicate"] != false {
		t.Fatalf("buy: %v", br)
	}
	revBuy := int64(br["revision"].(float64))
	if d := mustCallC(t, buy, ctx, buyReq); d["duplicate"] != true || int64(d["gold"].(float64)) != 88 {
		t.Fatalf("duplicate buy: %v", d)
	}
	badBuy := map[string]any{
		"character_id": "c1", "request_id": "buy-1", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 1,
	}
	expectRPCCode(t, buy, ctx, badBuy, 9, "buy request_id reuse with different count")
	badItem := map[string]any{
		"character_id": "c1", "request_id": "buy-1", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_stamina", "count": 2,
	}
	expectRPCCode(t, buy, ctx, badItem, 9, "buy request_id reuse with different item")
	expectRPCCode(t, sell, ctx, map[string]any{
		"character_id": "c1", "request_id": "buy-1", "merchant_id": "vado_provisioner",
		"item_uid": 6, "count": 1,
	}, 9, "merchant request_id reused across actions")
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	if cur.Revision != revBuy || cur.Gold != 88 || cur.CountItem("potion_health") != 5 {
		t.Fatalf("mismatched merchant request mutated state: rev=%d gold=%d potions=%d",
			cur.Revision, cur.Gold, cur.CountItem("potion_health"))
	}

	// --- merchant sell + buyback duplicate/mismatch.
	unboundUID := uidByDef(cur, "potion_health", boolPtr(false))
	sellReq := map[string]any{
		"character_id": "c1", "request_id": "sell-1", "merchant_id": "vado_provisioner",
		"item_uid": unboundUID, "count": 1,
	}
	sr := mustCallC(t, sell, ctx, sellReq)
	if int64(sr["gold"].(float64)) != 89 || int64(sr["buyback_id"].(float64)) != 1 {
		t.Fatalf("sell: %v", sr)
	}
	revSell := int64(sr["revision"].(float64))
	if d := mustCallC(t, sell, ctx, sellReq); d["duplicate"] != true || int64(d["gold"].(float64)) != 89 {
		t.Fatalf("duplicate sell: %v", d)
	}
	expectRPCCode(t, sell, ctx, map[string]any{
		"character_id": "c1", "request_id": "sell-1", "merchant_id": "vado_provisioner",
		"item_uid": unboundUID, "count": 2,
	}, 9, "sell request_id reuse with different count")
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	if cur.Revision != revSell || cur.Gold != 89 || cur.CountItem("potion_health") != 4 || len(cur.Buyback) != 1 {
		t.Fatalf("mismatched sell mutated state: rev=%d gold=%d potions=%d buyback=%+v",
			cur.Revision, cur.Gold, cur.CountItem("potion_health"), cur.Buyback)
	}
	bbReq := map[string]any{
		"character_id": "c1", "request_id": "bb-1", "merchant_id": "vado_provisioner",
		"buyback_id": 1, "count": 1,
	}
	brr := mustCallC(t, buyback, ctx, bbReq)
	if int64(brr["gold"].(float64)) != 88 || int64(brr["total"].(float64)) != 1 {
		t.Fatalf("buyback: %v", brr)
	}
	revBB := int64(brr["revision"].(float64))
	if d := mustCallC(t, buyback, ctx, bbReq); d["duplicate"] != true || int64(d["gold"].(float64)) != 88 {
		t.Fatalf("duplicate buyback: %v", d)
	}
	expectRPCCode(t, buyback, ctx, map[string]any{
		"character_id": "c1", "request_id": "bb-1", "merchant_id": "vado_provisioner",
		"buyback_id": 1, "count": 2,
	}, 9, "buyback request_id reuse with different count")
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	if cur.Revision != revBB || cur.Gold != 88 || cur.CountItem("potion_health") != 5 {
		t.Fatalf("mismatched buyback mutated state: rev=%d gold=%d potions=%d",
			cur.Revision, cur.Gold, cur.CountItem("potion_health"))
	}

	// --- consume: same event_id with a different item is a conflict.
	consume := rpcZoneConsumeItem(store, key)
	creq := signedConsume(key, "consume-1", "u1", "c1", "potion_health")
	cr := mustCallC(t, consume, context.Background(), creq)
	if cr["applied"] != true || int(cr["remaining"].(float64)) != 4 {
		t.Fatalf("consume: %v", cr)
	}
	revConsume := int64(cr["revision"].(float64))
	if d := mustCallC(t, consume, context.Background(), creq); d["duplicate"] != true || d["applied"] != false ||
		int64(d["revision"].(float64)) != revConsume {
		t.Fatalf("duplicate consume: %v", d)
	}
	mismatchConsume := signedConsume(key, "consume-1", "u1", "c1", "potion_stamina")
	expectRPCCode(t, consume, context.Background(), mismatchConsume, 9, "consume event_id reuse with different item")
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	if cur.Revision != revConsume || cur.CountItem("potion_health") != 4 || cur.CountItem("potion_stamina") != 2 {
		t.Fatalf("mismatched consume mutated state: rev=%d hp=%d stam=%d",
			cur.Revision, cur.CountItem("potion_health"), cur.CountItem("potion_stamina"))
	}

	// --- settle_combat: same grant_id with different amounts is a conflict.
	settle := rpcSettleCombat(store, key)
	g1 := signedGrant(key, "grant-1", "u1", "c1", 40, 2)
	sr1 := mustCallC(t, settle, context.Background(), g1)
	if sr1["applied"] != true || int64(sr1["xp_total"].(float64)) != 40 || int64(sr1["gold"].(float64)) != 90 {
		t.Fatalf("settle: %v", sr1)
	}
	revSettle := cur.Revision + 1
	if d := mustCallC(t, settle, context.Background(), g1); d["duplicate"] != true || d["applied"] != false ||
		int64(d["xp_total"].(float64)) != 40 || int64(d["gold"].(float64)) != 90 {
		t.Fatalf("duplicate settle: %v", d)
	}
	gBad := signedGrant(key, "grant-1", "u1", "c1", 80, 2)
	expectRPCCode(t, settle, context.Background(), gBad, 9, "grant_id reuse with different xp")
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	if cur.Revision != revSettle || cur.XP != 40 || cur.Gold != 90 {
		t.Fatalf("mismatched grant mutated state: rev=%d/%d xp=%d gold=%d", cur.Revision, revSettle, cur.XP, cur.Gold)
	}
	if len(cur.RequestFingerprints) == 0 {
		t.Fatal("request fingerprints not persisted in the character state")
	}
	t.Logf("idempotency mismatch checks: inv/merchant/consume/grant rejected with code 9; fingerprints=%d", len(cur.RequestFingerprints))
}

func TestConsistencyLostResponseRestartAndQuestDuplicate(t *testing.T) {
	oldNow := nowTick
	nowTick = func() int64 { return 1_700_000_000 }
	defer func() { nowTick = oldNow }()
	key := []byte("restart-key")
	store := newFakeStore()
	ctx := invCtx("u-r")
	user, charID := "u-r", "c-r"
	// Create the profile first (binds charref), then fund it for the merchant.
	prof := mustCallC(t, rpcGetProfile(store), ctx, map[string]any{
		"character_id": charID, "character_name": "RestartHero", "realm": 1,
	})
	if prof["char_ref"] == "" {
		t.Fatalf("profile has no charref: %v", prof)
	}
	if err := mutateCharacterInto(store, user, charID, func(s *CharacterState) error {
		s.Gold = 100
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Process 1: mutations whose responses may be lost.
	buy := rpcMerchantBuy(store)
	consume := rpcZoneConsumeItem(store, key)
	settle := rpcSettleCombat(store, key)
	progress := rpcProgressEvent(store, key)
	acceptQ := rpcAcceptQuest(store)
	claimQ := rpcClaimQuest(store)
	claimDaily := rpcClaimReward(store)

	buyReq := map[string]any{
		"character_id": charID, "request_id": "buy-lost", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 2,
	}
	if r := mustCallC(t, buy, ctx, buyReq); r["duplicate"] != false || int64(r["gold"].(float64)) != 88 {
		t.Fatalf("buy: %v", r)
	}
	creq := signedConsume(key, "consume-lost", user, charID, "potion_health")
	if r := mustCallC(t, consume, context.Background(), creq); r["applied"] != true || int(r["remaining"].(float64)) != 4 {
		t.Fatalf("consume: %v", r)
	}
	g := signedGrant(key, "grant-lost", user, charID, 40, 2)
	if r := mustCallC(t, settle, context.Background(), g); r["applied"] != true || int64(r["xp_total"].(float64)) != 40 {
		t.Fatalf("settle: %v", r)
	}
	mustCallC(t, acceptQ, ctx, map[string]any{"character_id": charID, "quest_id": "daily_patrol"})
	for i := 1; i <= 2; i++ {
		ev := signedEvent(key, fmt.Sprintf("q-lost-%d", i), ObjectiveKillNPC, "Hollow Guard", user, charID)
		if r := mustCallC(t, progress, context.Background(), ev); r["applied"] != float64(1) {
			t.Fatalf("progress %d: %v", i, r)
		}
	}
	if r := mustCallC(t, claimQ, ctx, map[string]any{"character_id": charID, "quest_id": "daily_patrol"}); int64(r["xp_gained"].(float64)) != 60 ||
		int64(r["gold_gained"].(float64)) != 10 {
		t.Fatalf("claim quest: %v", r)
	}
	if r := mustCallC(t, claimDaily, ctx, map[string]any{"character_id": charID, "kind": "daily"}); r["xp_gained"] == nil {
		t.Fatalf("claim daily: %v", r)
	}
	before, _, _ := peekCharacter(context.Background(), store, user, charID)
	beforeRev := before.Revision
	beforeXP, beforeGold := before.XP, before.Gold
	beforePotions := before.CountItem("potion_health")

	// Process 1 duplicates (lost response retries): no state/revision change.
	if r := mustCallC(t, buy, ctx, buyReq); r["duplicate"] != true || int64(r["gold"].(float64)) != beforeGold {
		t.Fatalf("duplicate buy: %v", r)
	}
	if r := mustCallC(t, consume, context.Background(), creq); r["duplicate"] != true || int(r["remaining"].(float64)) != 4 {
		t.Fatalf("duplicate consume: %v", r)
	}
	if r := mustCallC(t, settle, context.Background(), g); r["duplicate"] != true || int64(r["xp_total"].(float64)) != beforeXP {
		t.Fatalf("duplicate settle: %v", r)
	}
	if r := mustCallC(t, progress, context.Background(), signedEvent(key, "q-lost-2", ObjectiveKillNPC, "Hollow Guard", user, charID)); r["duplicates"] != float64(1) ||
		r["applied"] != float64(0) {
		t.Fatalf("duplicate progress: %v", r)
	}
	expectRPCCode(t, claimQ, ctx, map[string]any{"character_id": charID, "quest_id": "daily_patrol"}, 6, "duplicate quest claim")
	expectRPCCode(t, claimDaily, ctx, map[string]any{"character_id": charID, "kind": "daily"}, 6, "duplicate daily claim")
	after, _, _ := peekCharacter(context.Background(), store, user, charID)
	if after.Revision != beforeRev || after.XP != beforeXP || after.Gold != beforeGold ||
		after.CountItem("potion_health") != beforePotions {
		t.Fatalf("duplicate submissions changed state: rev %d->%d xp %d->%d gold %d->%d potions %d->%d",
			beforeRev, after.Revision, beforeXP, after.XP, beforeGold, after.Gold, beforePotions, after.CountItem("potion_health"))
	}

	// Process restart: rebuild the in-memory store from the persisted JSON and
	// construct fresh handler closures (real PostgreSQL is BLOCKED by Docker).
	raw, _, found, err := store.ReadCharacter(context.Background(), user, charID)
	if err != nil || !found {
		t.Fatalf("read persisted character: found=%v err=%v", found, err)
	}
	restarted := newFakeStore()
	if err := restarted.WriteCharacter(context.Background(), user, charID, raw, ""); err != nil {
		t.Fatal(err)
	}
	buy2 := rpcMerchantBuy(restarted)
	consume2 := rpcZoneConsumeItem(restarted, key)
	settle2 := rpcSettleCombat(restarted, key)
	progress2 := rpcProgressEvent(restarted, key)
	claimQ2 := rpcClaimQuest(restarted)
	claimDaily2 := rpcClaimReward(restarted)
	// Same-parameter replays after restart stay duplicate; mismatch is rejected.
	if r := mustCallC(t, buy2, ctx, buyReq); r["duplicate"] != true || int64(r["gold"].(float64)) != beforeGold {
		t.Fatalf("restart duplicate buy: %v", r)
	}
	if r := mustCallC(t, consume2, context.Background(), creq); r["duplicate"] != true || int(r["remaining"].(float64)) != 4 {
		t.Fatalf("restart duplicate consume: %v", r)
	}
	if r := mustCallC(t, settle2, context.Background(), g); r["duplicate"] != true || int64(r["xp_total"].(float64)) != beforeXP {
		t.Fatalf("restart duplicate settle: %v", r)
	}
	expectRPCCode(t, buy2, ctx, map[string]any{
		"character_id": charID, "request_id": "buy-lost", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 1,
	}, 9, "restart request_id reuse with different count")
	if r := mustCallC(t, progress2, context.Background(), signedEvent(key, "q-lost-1", ObjectiveKillNPC, "Hollow Guard", user, charID)); r["duplicates"] != float64(1) ||
		r["applied"] != float64(0) {
		t.Fatalf("restart duplicate progress: %v", r)
	}
	expectRPCCode(t, claimQ2, ctx, map[string]any{"character_id": charID, "quest_id": "daily_patrol"}, 6, "restart duplicate quest claim")
	expectRPCCode(t, claimDaily2, ctx, map[string]any{"character_id": charID, "kind": "daily"}, 6, "restart duplicate daily claim")
	cur2, _, _ := peekCharacter(context.Background(), restarted, user, charID)
	if cur2.XP != beforeXP || cur2.Gold != beforeGold || cur2.CountItem("potion_health") != beforePotions {
		t.Fatalf("restart duplicates changed state: xp=%d gold=%d potions=%d", cur2.XP, cur2.Gold, cur2.CountItem("potion_health"))
	}
	// A new request after restart still works (service usable, not stuck).
	newBuy := map[string]any{
		"character_id": charID, "request_id": "buy-after-restart", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 1,
	}
	if r := mustCallC(t, buy2, ctx, newBuy); r["duplicate"] != false || int64(r["gold"].(float64)) != beforeGold-6 {
		t.Fatalf("new buy after restart: %v", r)
	}
	// Old save without request_fingerprints: duplicate list entry is still
	// duplicate-only (never double-charges), even with different parameters.
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "request_fingerprints")
	legacyRaw, _ := json.Marshal(doc)
	legacyStore := newFakeStore()
	if err := legacyStore.WriteCharacter(context.Background(), user, charID, string(legacyRaw), ""); err != nil {
		t.Fatal(err)
	}
	legacyBuy := rpcMerchantBuy(legacyStore)
	legacyResp := mustCallC(t, legacyBuy, ctx, map[string]any{
		"character_id": charID, "request_id": "buy-lost", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 1,
	})
	if legacyResp["duplicate"] != true {
		t.Fatalf("legacy save duplicate response = %v", legacyResp)
	}
	legacyCur, _, _ := peekCharacter(context.Background(), legacyStore, user, charID)
	if legacyCur.Gold != beforeGold || legacyCur.CountItem("potion_health") != beforePotions {
		t.Fatalf("legacy save duplicate mutated state: gold=%d potions=%d", legacyCur.Gold, legacyCur.CountItem("potion_health"))
	}
	t.Logf("lost-response/restart: rev=%d xp=%d gold=%d potions=%d; duplicates and quest/daily re-submits did not double-apply; old save compatible",
		beforeRev, beforeXP, beforeGold, beforePotions)
}

func TestConsistencyMultiCharacterAndSameNameIsolation(t *testing.T) {
	key := []byte("isolation-key")
	store := newFakeStore()
	type actor struct {
		user, char string
		gold       int64
		ref        string
	}
	actors := []*actor{
		{"u1", "c1", 100, ""},
		{"u1", "c2", 50, ""},
		{"u2", "c1", 200, ""},
		{"u2", "c2", 30, ""},
	}
	seenRefs := map[string]bool{}
	for _, a := range actors {
		p := mustCallC(t, rpcGetProfile(store), invCtx(a.user), map[string]any{
			"character_id": a.char, "character_name": "Alex", "realm": 1,
		})
		a.ref = p["char_ref"].(string)
		if a.ref == "" || seenRefs[a.ref] {
			t.Fatalf("charref not unique for %s/%s: %q (seen=%v)", a.user, a.char, a.ref, seenRefs)
		}
		seenRefs[a.ref] = true
		if err := mutateCharacterInto(store, a.user, a.char, func(s *CharacterState) error {
			s.Gold = 0
			return s.AddGold(a.gold)
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Same request_id on every character is independent (per-character scope).
	buy := rpcMerchantBuy(store)
	for _, a := range actors {
		r := mustCallC(t, buy, invCtx(a.user), map[string]any{
			"character_id": a.char, "request_id": "shared-buy", "merchant_id": "vado_provisioner",
			"item_def_id": "potion_health", "count": 1,
		})
		if r["duplicate"] != false || int64(r["gold"].(float64)) != a.gold-6 {
			t.Fatalf("isolated buy %s/%s: %v (want gold %d)", a.user, a.char, r, a.gold-6)
		}
	}
	// Same event_id on each character consumes only that character's stack.
	consume := rpcZoneConsumeItem(store, key)
	for _, a := range actors {
		req := signedConsume(key, "shared-consume", a.user, a.char, "potion_health")
		r := mustCallC(t, consume, context.Background(), req)
		if r["applied"] != true || int(r["remaining"].(float64)) != 3 {
			t.Fatalf("isolated consume %s/%s: %v", a.user, a.char, r)
		}
	}
	// Settle only u1/c1; equip a helm only on u1/c1.
	settle := rpcSettleCombat(store, key)
	if r := mustCallC(t, settle, context.Background(), signedGrant(key, "grant-u1-c1", "u1", "c1", 40, 2)); r["applied"] != true {
		t.Fatalf("settle u1/c1: %v", r)
	}
	helmBuy := mustCallC(t, buy, invCtx("u1"), map[string]any{
		"character_id": "c1", "request_id": "helm-u1-c1", "merchant_id": "vado_armorer",
		"item_def_id": "cloth_helm", "count": 1,
	})
	if helmBuy["duplicate"] != false {
		t.Fatalf("helm buy: %v", helmBuy)
	}
	u1c1, _, _ := peekCharacter(context.Background(), store, "u1", "c1")
	helmUID := uidByDef(u1c1, "cloth_helm", boolPtr(false))
	if helmUID == 0 {
		t.Fatal("bought helm missing")
	}
	if r := mustCallC(t, rpcEquipItem(store), invCtx("u1"), map[string]any{"character_id": "c1", "item_uid": helmUID}); r["ok"] != true {
		t.Fatalf("equip helm: %v", r)
	}
	// Verify each character's authoritative state is independent.
	for _, a := range actors {
		cur, _, _ := peekCharacter(context.Background(), store, a.user, a.char)
		snap := ComputeCombatSnapshot(cur)
		if cur.UserID != a.user || cur.CharacterID != a.char {
			t.Fatalf("owner mismatch %s/%s -> %s/%s", a.user, a.char, cur.UserID, cur.CharacterID)
		}
		wantGold := a.gold - 6
		if a.user == "u1" && a.char == "c1" {
			wantGold += 2 - 7 // settle +2, helm -7
		}
		if cur.Gold != wantGold || cur.CountItem("potion_health") != 3 || cur.XP != map[bool]int64{true: 40}[a.user == "u1" && a.char == "c1"] {
			t.Fatalf("%s/%s state leaked: gold=%d/%d potions=%d xp=%d", a.user, a.char, cur.Gold, wantGold, cur.CountItem("potion_health"), cur.XP)
		}
		wantArmor := CombatBasePhysicalArmor
		if a.user == "u1" && a.char == "c1" {
			wantArmor += itemDefs["cloth_helm"].PhysicalArmor
		}
		if snap.Stats.PhysicalArmor != wantArmor || snap.Consumables != [2]int{3, 2} {
			t.Fatalf("%s/%s snapshot leaked: armor=%d/%d consumables=%v", a.user, a.char,
				snap.Stats.PhysicalArmor, wantArmor, snap.Consumables)
		}
	}
	// A session cannot act on another user's character.
	expectRPCCode(t, rpcInventoryOp(store), invCtx("u1"), map[string]any{
		"character_id": "c1", "user_id": "u2", "op": InventoryOpMove,
		"from_container": 0, "from_slot": 0, "to_container": 0, "to_slot": 10,
		"count": 0, "expected_uid": 1,
	}, 7, "stolen user_id")
	// A duplicate shared-buy on one character stays isolated.
	if r := mustCallC(t, buy, invCtx("u2"), map[string]any{
		"character_id": "c2", "request_id": "shared-buy", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 1,
	}); r["duplicate"] != true {
		t.Fatalf("duplicate shared-buy u2/c2: %v", r)
	}
	u2c2, _, _ := peekCharacter(context.Background(), store, "u2", "c2")
	if u2c2.Gold != 24 || u2c2.CountItem("potion_health") != 3 {
		t.Fatalf("u2/c2 changed on duplicate: gold=%d potions=%d", u2c2.Gold, u2c2.CountItem("potion_health"))
	}
	t.Logf("isolation: 4 same-name actors (2 accounts x 2 characters) kept independent gold/items/xp/armor; charrefs unique=%d", len(seenRefs))
}

func TestConsistencyConcurrentPurchasesAndIdempotency(t *testing.T) {
	store := newFakeStore()
	ctx := invCtx("u1")
	seedMerchantChar(t, store, "u1", "race", 30) // exactly 5 potions at 6 gold
	buy := rpcMerchantBuy(store)
	const n = 8
	type res struct {
		resp map[string]any
		err  error
	}
	run := func(char string, sameID bool) []res {
		out := make([]res, n)
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				rid := fmt.Sprintf("race-%d", i)
				if sameID {
					rid = "race-same"
				}
				for attempt := 0; attempt < 12; attempt++ {
					r, err := callRPC(t, buy, ctx, map[string]any{
						"character_id": char, "request_id": rid, "merchant_id": "vado_provisioner",
						"item_def_id": "potion_health", "count": 1,
					})
					if rpcCode(err) == 10 && attempt < 11 { // ABORTED: retry like a client
						continue
					}
					out[i] = res{r, err}
					return
				}
			}(i)
		}
		wg.Wait()
		return out
	}
	results := run("race", false)
	successes, insufficient, other := 0, 0, 0
	for _, r := range results {
		switch {
		case r.err == nil && r.resp["duplicate"] == false:
			successes++
		case rpcCode(r.err) == 9:
			insufficient++
		default:
			other++
			t.Logf("unexpected concurrent buy result: resp=%v err=%v code=%d", r.resp, r.err, rpcCode(r.err))
		}
	}
	if successes != 5 || insufficient != 3 || other != 0 {
		t.Fatalf("concurrent purchases: success=%d insufficient=%d other=%d, want 5/3/0", successes, insufficient, other)
	}
	race, _, _ := peekCharacter(context.Background(), store, "u1", "race")
	if race.Gold != 0 || race.CountItem("potion_health") != 8 || len(race.EconomyLog) != 5 {
		t.Fatalf("concurrent purchase state: gold=%d potions=%d log=%d, want 0/8/5",
			race.Gold, race.CountItem("potion_health"), len(race.EconomyLog))
	}

	// Concurrent retries with the same request_id: one applies, seven are
	// duplicates, and the character is charged once.
	seedMerchantChar(t, store, "u1", "dupe", 100)
	dupeResults := run("dupe", true)
	applied, duplicate, errorsN := 0, 0, 0
	for _, r := range dupeResults {
		switch {
		case r.err != nil:
			errorsN++
		case r.resp["duplicate"] == true:
			duplicate++
		default:
			applied++
		}
	}
	if applied != 1 || duplicate != n-1 || errorsN != 0 {
		t.Fatalf("same request_id concurrency: applied=%d duplicate=%d errors=%d, want 1/%d/0", applied, duplicate, errorsN, n-1)
	}
	dupe, _, _ := peekCharacter(context.Background(), store, "u1", "dupe")
	if dupe.Gold != 94 || dupe.CountItem("potion_health") != 4 || len(dupe.EconomyLog) != 1 {
		t.Fatalf("same request_id state: gold=%d potions=%d log=%d, want 94/4/1",
			dupe.Gold, dupe.CountItem("potion_health"), len(dupe.EconomyLog))
	}
	t.Logf("concurrent buys: 8 different requests -> %d applied/%d insufficient, gold=%d; 8 same request -> 1 applied/%d duplicate, gold=%d",
		successes, insufficient, race.Gold, duplicate, dupe.Gold)
}

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// M6-4 §K: cross-module acceptance chain over the production Nakama
// handlers and the in-memory OCC store (fakeStore — not a real database):
// enter -> equip -> combat kill/reward -> consume -> quest/XP/gold -> level
// up -> equip new armor -> switch zone -> reconnect, with negative cases:
// duplicate/late settlement, failed target zone join rollback, same-account
// other character isolation and the zone-local state retention policy.

func TestChainKEnterEquipCombatConsumeKillLevelSwitchReconnect(t *testing.T) {
	key := []byte("chain-k-key")
	store := newFakeStore()
	cfg := zoneConfig{
		ZoneID: "vado_gris_a", Host: "127.0.0.1", Port: 24700,
		TicketKey: key, TTL: 30 * time.Second, Protocol: 2, SimVer: 1,
	}
	reg := newZoneRegistry(time.Minute)
	reg.Upsert(zoneRecord{ZoneID: "vado_gris_a", Host: "127.0.0.1", Port: 24700,
		Protocol: 2, MaxPlayers: 32, State: "live"})
	reg.Upsert(zoneRecord{ZoneID: "vado_gris_b", Host: "127.0.0.1", Port: 24701,
		Protocol: 2, MaxPlayers: 32, State: "live"})

	ctx := invCtx("u-chain")
	user := "u-chain"
	charID := "char-chain"
	call := func(fn nakamaRpcFunc, payload any) map[string]any {
		t.Helper()
		r, err := callRPC(t, fn, ctx, payload)
		if err != nil {
			t.Fatalf("rpc failed: %v (payload %+v)", err, payload)
		}
		return r
	}
	profile := func() map[string]any {
		return call(rpcGetProfile(store), map[string]any{
			"character_id": charID, "character_name": "ChainHero", "realm": 1,
		})
	}
	quests := func() map[string]any {
		return call(rpcGetQuests(store), map[string]any{"character_id": charID})
	}
	itemUID := func(p map[string]any, defID string, bound *bool) int64 {
		t.Helper()
		for _, raw := range p["items"].([]any) {
			it := raw.(map[string]any)
			if it["def_id"] != defID {
				continue
			}
			if bound != nil && bool(it["bound"].(bool)) != *bound {
				continue
			}
			return int64(it["uid"].(float64))
		}
		return 0
	}
	equippedDefs := func(p map[string]any) []string {
		var out []string
		for _, raw := range p["items"].([]any) {
			it := raw.(map[string]any)
			if int(it["container"].(float64)) == ContainerEquipment {
				out = append(out, it["def_id"].(string))
			}
		}
		return out
	}
	signedSnapshot := func() CombatSnapshot {
		t.Helper()
		p := profile()
		req := CombatSnapshotRequest{UserID: user, CharacterID: charID, CharRef: p["char_ref"].(string)}
		req.Sig = SignCombatSnapshotRequest(req, key)
		snap, err := callSnapshotRPC(t, store, key, chainJSON(t, req))
		if err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		return snap
	}
	settle := rpcSettleCombat(store, key)
	progress := rpcProgressEvent(store, key)
	doSettle := func(grantID string, xp, gold int64) map[string]any {
		g := SettleGrant{GrantID: grantID, CharacterID: charID, UserID: user, XP: xp, Gold: gold}
		g.Sig = SignSettle(g, key)
		return call(settle, g)
	}
	doKillEvent := func(eventID, target string) map[string]any {
		e := GameplayEvent{EventID: eventID, Type: "kill_npc", Target: target,
			Participants: []QuestSubject{{UserID: user, CharacterID: charID}}}
		e.Sig = SignGameplay(e, key)
		return call(progress, e)
	}

	// 1. Enter: profile creation and the first zone ticket.
	prof := profile()
	if int(prof["level"].(float64)) != 1 || int(prof["gold"].(float64)) != 0 ||
		len(prof["items"].([]any)) != 5 || prof["char_ref"].(string) == "" {
		t.Fatalf("fresh profile = %v", prof)
	}
	charRef := prof["char_ref"].(string)
	joinA := call(rpcJoinZone(cfg, reg, store), map[string]any{
		"character_id": charID, "character_name": "ChainHero", "zone_id": "vado_gris_a",
	})
	claimsA := ticketClaimsOf(t, joinA["ticket"].(string))
	if claimsA["zone"] != "vado_gris_a" || claimsA["cr"] != charRef ||
		claimsA["name"] != "ChainHero" || int(claimsA["rl"].(float64)) != 1 {
		t.Fatalf("zone A ticket claims = %v", claimsA)
	}
	t.Logf("K1 enter: charref=%s zone=%s", charRef, claimsA["zone"])

	// 2. Equip sword and armor (client intents).
	swordUID := itemUID(prof, "rusty_sword", nil)
	vestUID := itemUID(prof, "cloth_vest", nil)
	if r := call(rpcEquipItem(store), map[string]any{"character_id": charID, "item_uid": swordUID}); r["ok"] != true {
		t.Fatalf("equip sword: %v", r)
	}
	if r := call(rpcEquipItem(store), map[string]any{"character_id": charID, "item_uid": vestUID}); r["ok"] != true {
		t.Fatalf("equip vest: %v", r)
	}
	prof = profile()
	if got := equippedDefs(prof); len(got) != 2 {
		t.Fatalf("equipped = %v, want sword+vest", got)
	}
	snap := signedSnapshot()
	if snap.PrimaryWeapon != 6 || snap.AltWeapon != 0 ||
		snap.Stats.PhysicalArmor != 393+64 || snap.Stats.ElementalArmor != 347+102 ||
		snap.Consumables != [2]int{3, 2} {
		t.Fatalf("snapshot after equip = %+v", snap)
	}

	// 3. Combat kills -> signed grants + quest events (with duplicate retries).
	if r := call(rpcAcceptQuest(store), map[string]any{"character_id": charID, "quest_id": "daily_patrol"}); r["ok"] != true {
		t.Fatalf("accept daily: %v", r)
	}
	if r := call(rpcAcceptQuest(store), map[string]any{"character_id": charID, "quest_id": "ford_captain_felled"}); r["ok"] != true {
		t.Fatalf("accept captain quest: %v", r)
	}
	// Bandit: 40 xp / 2 gold; repeated settle and quest event are duplicates.
	if r := doSettle("kill:za:1", 40, 2); r["applied"] != true {
		t.Fatalf("bandit settle: %v", r)
	}
	if r := doSettle("kill:za:1", 40, 2); r["applied"] != false || r["duplicate"] != true {
		t.Fatalf("duplicate bandit settle: %v", r)
	}
	if r := doKillEvent("kill:za:1", "Bandit Swordsman"); int(r["applied"].(float64)) != 1 {
		t.Fatalf("bandit quest event: %v", r)
	}
	if r := doKillEvent("kill:za:1", "Bandit Swordsman"); int(r["duplicates"].(float64)) != 1 {
		t.Fatalf("duplicate bandit quest event: %v", r)
	}
	// Captain life 1 and 2: 400 xp / 50 gold each.
	for i, id := range []string{"kill:za:2", "kill:za:3"} {
		if r := doSettle(id, 400, 50); r["applied"] != true {
			t.Fatalf("captain settle %d: %v", i, r)
		}
		if r := doKillEvent(id, "Ford Captain"); int(r["applied"].(float64)) != 1 {
			t.Fatalf("captain quest event %d: %v", i, r)
		}
	}
	// Claim both quests: daily +60 xp/+10 gold, captain +100 xp/+20 gold.
	qdaily := call(rpcClaimQuest(store), map[string]any{"character_id": charID, "quest_id": "daily_patrol"})
	qcap := call(rpcClaimQuest(store), map[string]any{"character_id": charID, "quest_id": "ford_captain_felled"})
	if int64(qdaily["xp_gained"].(float64)) != 60 || int64(qcap["xp_gained"].(float64)) != 100 {
		t.Fatalf("quest claims = %v / %v", qdaily, qcap)
	}
	// Second claim is rejected (already claimed/completed).
	if _, err := callRPC(t, rpcClaimQuest(store), ctx, map[string]any{
		"character_id": charID, "quest_id": "daily_patrol",
	}); err == nil {
		t.Fatal("second daily claim succeeded")
	}
	prof = profile()
	xpTotal := int64(prof["xp_total"].(float64))
	gold := int64(prof["gold"].(float64))
	level := int(prof["level"].(float64))
	if xpTotal != 40+800+160 || gold != 2+100+30 || level != LevelForXP(xpTotal) || level != 2 {
		t.Fatalf("after combat/quests: xp=%d gold=%d level=%d (want 1000/132/2)", xpTotal, gold, level)
	}
	t.Logf("K3 rewards: xp=%d gold=%d level=%d", xpTotal, gold, level)

	// 4. Merchant purchase + signed consumption, idempotent retry.
	buy := call(rpcMerchantBuy(store), map[string]any{
		"character_id": charID, "request_id": "k-buy-1", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 2,
	})
	if int64(buy["total"].(float64)) != 12 || int64(buy["gold"].(float64)) != gold-12 {
		t.Fatalf("buy potions: %v", buy)
	}
	consume := rpcZoneConsumeItem(store, key)
	creq := ConsumeItemRequest{EventID: "consume:za:" + charRef + ":100:0", UserID: user,
		CharacterID: charID, ItemDefID: "potion_health", Count: 1}
	creq.Sig = SignConsumeItem(creq, key)
	cres, err := callRPC(t, consume, context.Background(), creq)
	if err != nil || cres["applied"] != true || int(cres["remaining"].(float64)) != 4 {
		t.Fatalf("consume: %v %v", cres, err)
	}
	cres2, err := callRPC(t, consume, context.Background(), creq)
	if err != nil || cres2["applied"] != false || cres2["duplicate"] != true ||
		int(cres2["remaining"].(float64)) != 4 {
		t.Fatalf("duplicate consume: %v %v", cres2, err)
	}
	badConsume := creq
	badConsume.EventID = "consume:za:bad"
	badConsume.Sig = "tampered"
	if _, err := callRPC(t, consume, context.Background(), badConsume); rpcCode(err) != 16 {
		t.Fatalf("bad consume signature code=%d", rpcCode(err))
	}
	snap = signedSnapshot()
	if snap.Consumables != [2]int{4, 2} || snap.Level != 2 {
		t.Fatalf("snapshot consumables after use = %+v", snap)
	}

	// 5. Level 2 + buy and equip new armor (head slot).
	helmBuy := call(rpcMerchantBuy(store), map[string]any{
		"character_id": charID, "request_id": "k-buy-helm", "merchant_id": "vado_armorer",
		"item_def_id": "cloth_helm", "count": 1,
	})
	if int64(helmBuy["total"].(float64)) != 7 {
		t.Fatalf("buy helm: %v", helmBuy)
	}
	prof = profile()
	helmUID := itemUID(prof, "cloth_helm", boolPtr(false))
	if helmUID == 0 {
		t.Fatalf("bought helm missing: %v", prof["items"])
	}
	if r := call(rpcEquipItem(store), map[string]any{"character_id": charID, "item_uid": helmUID}); r["ok"] != true {
		t.Fatalf("equip helm: %v", r)
	}
	snap = signedSnapshot()
	if snap.Stats.PhysicalArmor != 393+64+27 || snap.Stats.ElementalArmor != 347+102+44 ||
		snap.Level != 2 || snap.PrimaryWeapon != 6 {
		t.Fatalf("snapshot after new armor = %+v", snap)
	}
	// Inventory swap: move the unbound helm from head to bag and back? Use
	// inventory_op MOVE to unequip into a free bag slot then equip again.
	prof = profile()
	helmSlot := 0
	for _, raw := range prof["items"].([]any) {
		it := raw.(map[string]any)
		if int64(it["uid"].(float64)) == helmUID {
			helmSlot = int(it["slot"].(float64))
		}
	}
	freeBag := -1
	for slot := 0; slot < 30; slot++ {
		occupied := false
		for _, raw := range prof["items"].([]any) {
			it := raw.(map[string]any)
			if int(it["container"].(float64)) == ContainerBag && int(it["slot"].(float64)) == slot {
				occupied = true
			}
		}
		if !occupied {
			freeBag = slot
			break
		}
	}
	if _, err := callRPC(t, rpcInventoryOp(store), ctx, map[string]any{
		"character_id": charID, "op": InventoryOpMove, "request_id": "k-unequip-helm",
		"from_container": ContainerEquipment, "from_slot": helmSlot,
		"to_container": ContainerBag, "to_slot": freeBag, "expected_uid": helmUID,
	}); err != nil {
		t.Fatalf("inventory move unequip: %v", err)
	}
	if _, err := callRPC(t, rpcInventoryOp(store), ctx, map[string]any{
		"character_id": charID, "op": InventoryOpMove, "request_id": "k-reequip-helm",
		"from_container": ContainerBag, "from_slot": freeBag,
		"to_container": ContainerEquipment, "to_slot": SlotHead, "expected_uid": helmUID,
	}); err != nil {
		t.Fatalf("inventory move equip: %v", err)
	}
	snap = signedSnapshot()
	t.Logf("K5 armor: physical=%d elemental=%d", snap.Stats.PhysicalArmor, snap.Stats.ElementalArmor)

	// 6. Switch zone B; failed target join leaves the state untouched.
	profBefore := profile()
	joinB := call(rpcJoinZone(cfg, reg, store), map[string]any{
		"character_id": charID, "character_name": "ChainHero", "zone_id": "vado_gris_b",
	})
	claimsB := ticketClaimsOf(t, joinB["ticket"].(string))
	if claimsB["zone"] != "vado_gris_b" || claimsB["cr"] != charRef {
		t.Fatalf("zone B ticket = %v", claimsB)
	}
	if int64(joinB["port"].(float64)) != 24701 {
		t.Fatalf("zone B port = %v", joinB["port"])
	}
	if _, err := callRPC(t, rpcJoinZone(cfg, reg, store), ctx, map[string]any{
		"character_id": charID, "character_name": "ChainHero", "zone_id": "no_such_zone",
	}); err == nil {
		t.Fatal("join unknown zone succeeded")
	}
	// Conflicting identity intent is refused and does not overwrite.
	if _, err := callRPC(t, rpcJoinZone(cfg, reg, store), ctx, map[string]any{
		"character_id": charID, "character_name": "OtherName", "zone_id": "vado_gris_b",
	}); err == nil {
		t.Fatal("join with conflicting name succeeded")
	}
	profAfter := profile()
	if int64(profAfter["xp_total"].(float64)) != int64(profBefore["xp_total"].(float64)) ||
		int64(profAfter["gold"].(float64)) != int64(profBefore["gold"].(float64)) ||
		len(profAfter["items"].([]any)) != len(profBefore["items"].([]any)) {
		t.Fatalf("failed switch mutated state: before=%v after=%v", profBefore, profAfter)
	}

	// 7. Reconnect to zone B: same character, state preserved.
	joinB2 := call(rpcJoinZone(cfg, reg, store), map[string]any{
		"character_id": charID, "character_name": "ChainHero", "zone_id": "vado_gris_b",
	})
	claimsB2 := ticketClaimsOf(t, joinB2["ticket"].(string))
	if claimsB2["zone"] != "vado_gris_b" || claimsB2["cr"] != charRef ||
		claimsB2["n"] == claimsB["n"] {
		t.Fatalf("reconnect ticket = %v (old nonce %v)", claimsB2, claimsB["n"])
	}
	snapReconnect := signedSnapshot()
	// get_profile itself is an OCC write that advances Revision, so the
	// reconnect revision can only move forward; the committed combat state
	// (level, armor, weapons, consumables) must be identical.
	if snapReconnect.Revision < snap.Revision || snapReconnect.Level != 2 ||
		snapReconnect.Stats.PhysicalArmor != snap.Stats.PhysicalArmor ||
		snapReconnect.Stats.ElementalArmor != snap.Stats.ElementalArmor ||
		snapReconnect.PrimaryWeapon != snap.PrimaryWeapon ||
		snapReconnect.Consumables != snap.Consumables {
		t.Fatalf("reconnect snapshot changed: %+v vs %+v", snapReconnect, snap)
	}

	// 8. Old zone late duplicate settlement/event: no double reward.
	late := doSettle("kill:za:2", 400, 50)
	if late["applied"] != false || late["duplicate"] != true {
		t.Fatalf("late duplicate settle: %v", late)
	}
	lateEv := doKillEvent("kill:za:3", "Ford Captain")
	if int(lateEv["duplicates"].(float64)) != 1 || int(lateEv["applied"].(float64)) != 0 {
		t.Fatalf("late duplicate quest event: %v", lateEv)
	}
	profLate := profile()
	if int64(profLate["xp_total"].(float64)) != xpTotal || int64(profLate["gold"].(float64)) != gold-12-7 {
		t.Fatalf("late settlement changed totals: xp=%v gold=%v", profLate["xp_total"], profLate["gold"])
	}

	// 9. Same account, other character: isolated state and snapshot.
	alt := call(rpcGetProfile(store), map[string]any{
		"character_id": "char-alt", "character_name": "AltHero", "realm": 2,
	})
	if int(alt["level"].(float64)) != 1 || int64(alt["gold"].(float64)) != 0 ||
		len(alt["items"].([]any)) != 5 || alt["char_ref"] == charRef {
		t.Fatalf("alt profile = %v", alt)
	}
	altReq := CombatSnapshotRequest{UserID: user, CharacterID: "char-alt", CharRef: alt["char_ref"].(string)}
	altReq.Sig = SignCombatSnapshotRequest(altReq, key)
	altSnapDec, err := callSnapshotRPC(t, store, key, chainJSON(t, altReq))
	if err != nil {
		t.Fatalf("alt snapshot: %v", err)
	}
	if altSnapDec.PrimaryWeapon != 0 || altSnapDec.Stats.PhysicalArmor != 393 ||
		altSnapDec.Consumables != [2]int{3, 2} || altSnapDec.Revision != 1 {
		t.Fatalf("alt snapshot = %+v", altSnapDec)
	}
	if int64(profile()["gold"].(float64)) != gold-12-7 {
		t.Fatal("alt character mutated main character")
	}

	// 10. Retention policy: Nakama keeps level/XP/gold/items/quests; zone
	// local cooldowns and status effects are not part of the snapshot.
	rawSnap, _ := json.Marshal(snapReconnect)
	for _, forbidden := range []string{"cooldown", "status", "effects", "action"} {
		if strings.Contains(string(rawSnap), forbidden) {
			t.Fatalf("snapshot unexpectedly persists zone-local %q: %s", forbidden, string(rawSnap))
		}
	}
	finalQuests := quests()
	if len(finalQuests["completed"].([]any)) != 2 {
		t.Fatalf("completed quests = %v", finalQuests["completed"])
	}
	t.Logf("K chain complete: charref=%s level=%d xp=%d gold=%d items=%d quests_completed=%d zones=za->zb",
		charRef, level, xpTotal, gold-19, len(profLate["items"].([]any)), len(finalQuests["completed"].([]any)))
}

func chainJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestJoinZoneAllLostReturnsUnavailable: once the only registered zone has
// missed 3 heartbeats the registry reports it lost; join_zone without an
// explicit zone_id must return UNAVAILABLE (code 14) instead of falling
// through with the zero zoneRecord and signing a ticket with zone="" (which
// every real Zone rejects as wrong zone). A fresh heartbeat restores service.
func TestJoinZoneAllLostReturnsUnavailable(t *testing.T) {
	key := []byte("lost-zone-key")
	store := newFakeStore()
	cfg := zoneConfig{
		ZoneID: "vado_gris", Host: "127.0.0.1", Port: 24700,
		TicketKey: key, TTL: 30 * time.Second, Protocol: 2, SimVer: 1,
	}
	now := time.Unix(1_700_000_000, 0)
	reg := newZoneRegistry(6 * time.Second)
	reg.now = func() time.Time { return now }
	reg.Upsert(zoneRecord{ZoneID: "vado_gris", Host: "127.0.0.1", Port: 24700,
		Protocol: 2, MaxPlayers: 32, State: "live"})
	fn := rpcJoinZone(cfg, reg, store)
	ctx := invCtx("u-lost-zone")
	join := func(extra map[string]any) (map[string]any, error) {
		payload := map[string]any{"character_id": "char-lost", "character_name": "LostHero", "realm": 1}
		for k, v := range extra {
			payload[k] = v
		}
		return callRPC(t, fn, ctx, payload)
	}
	first, err := join(nil)
	if err != nil {
		t.Fatalf("live join: %v", err)
	}
	if claims := ticketClaimsOf(t, first["ticket"].(string)); claims["zone"] != "vado_gris" {
		t.Fatalf("live ticket zone = %v", claims["zone"])
	}
	now = now.Add(7 * time.Second) // past 3 missed 2 s heartbeats
	if _, err := join(nil); rpcCode(err) != 14 {
		t.Fatalf("all-lost implicit join: code=%d err=%v, want 14", rpcCode(err), err)
	}
	if _, err := join(map[string]any{"zone_id": "vado_gris"}); rpcCode(err) != 14 {
		t.Fatalf("all-lost explicit join: code=%d err=%v, want 14", rpcCode(err), err)
	}
	reg.Upsert(zoneRecord{ZoneID: "vado_gris", Host: "127.0.0.1", Port: 24700,
		Protocol: 2, MaxPlayers: 32, State: "live"})
	again, err := join(nil)
	if err != nil {
		t.Fatalf("re-registered join: %v", err)
	}
	if claims := ticketClaimsOf(t, again["ticket"].(string)); claims["zone"] != "vado_gris" {
		t.Fatalf("re-registered ticket zone = %v", claims["zone"])
	}
}

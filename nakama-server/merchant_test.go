package main

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func seedMerchantChar(t *testing.T, store *fakeStore, user, char string, gold int64) *CharacterState {
	t.Helper()
	st, err := mutateCharacter(context.Background(), store, user, char, true, func(s *CharacterState) error {
		s.Name, s.Realm = "Trader", 1
		s.Gold = 0
		return s.AddGold(gold)
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func uidByDef(st *CharacterState, defID string, bound *bool) int64 {
	for _, it := range st.Items {
		if it.DefID != defID {
			continue
		}
		if bound != nil && it.Bound != *bound {
			continue
		}
		return it.UID
	}
	return 0
}

func TestMerchantBuySellBuybackPricesOwnershipAndAudit(t *testing.T) {
	store := newFakeStore()
	seedMerchantChar(t, store, "u1", "c1", 100)
	ctx := invCtx("u1")
	buy := rpcMerchantBuy(store)
	sell := rpcMerchantSell(store)
	buyback := rpcMerchantBuyback(store)

	// BUY: server price (6 each), forged client price ignored, unbound stack
	// created separately from the bound starter stack.
	resp, err := callRPC(t, buy, ctx, map[string]any{
		"character_id": "c1", "request_id": "buy-1", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 2, "price": 1, "buy_price": 1,
	})
	if err != nil || resp["duplicate"] != false || int64(resp["gold"].(float64)) != 88 ||
		int64(resp["total"].(float64)) != 12 || int64(resp["unit_price"].(float64)) != 6 {
		t.Fatalf("buy: %v %v", resp, err)
	}
	rev1 := int64(resp["revision"].(float64))
	// Duplicate request id: no double charge, no extra items, no revision bump.
	resp, err = callRPC(t, buy, ctx, map[string]any{
		"character_id": "c1", "request_id": "buy-1", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 2, "price": 1,
	})
	if err != nil || resp["duplicate"] != true || int64(resp["gold"].(float64)) != 88 ||
		int64(resp["revision"].(float64)) != rev1 {
		t.Fatalf("duplicate buy: %v %v", resp, err)
	}
	cur, _, _ := peekCharacter(context.Background(), store, "u1", "c1")
	if cur.CountItem("potion_health") != 5 {
		t.Fatalf("potion_health total = %d, want 5 (3 bound + 2 bought)", cur.CountItem("potion_health"))
	}
	boundPotions, unboundPotions := 0, 0
	var boughtUID int64
	for _, it := range cur.Items {
		if it.DefID != "potion_health" {
			continue
		}
		if it.Bound {
			boundPotions += it.Count
		} else {
			unboundPotions += it.Count
			boughtUID = it.UID
		}
	}
	if boundPotions != 3 || unboundPotions != 2 || boughtUID == 0 {
		t.Fatalf("bound=%d unbound=%d boughtUID=%d, want 3/2/nonzero", boundPotions, unboundPotions, boughtUID)
	}
	// Audit trail has vendor_buy -12.
	if len(cur.EconomyLog) != 1 || cur.EconomyLog[0].Reason != ReasonVendorBuy ||
		cur.EconomyLog[0].GoldDelta != -12 || cur.EconomyLog[0].Count != 2 ||
		cur.EconomyLog[0].RequestID != "buy-1" {
		t.Fatalf("economy log after buy = %+v", cur.EconomyLog)
	}

	// Item not sold by that merchant.
	if _, err := callRPC(t, buy, ctx, map[string]any{
		"character_id": "c1", "request_id": "buy-badmerchant", "merchant_id": "vado_provisioner",
		"item_def_id": "cloth_vest", "count": 1,
	}); rpcCode(err) != 9 {
		t.Fatalf("wrong merchant item code=%d (%v), want9", rpcCode(err), err)
	}

	// SELL: bound starter stack cannot be sold.
	starterUID := uidByDef(cur, "potion_health", boolPtr(true))
	if _, err := callRPC(t, sell, ctx, map[string]any{
		"character_id": "c1", "request_id": "sell-bound", "merchant_id": "vado_provisioner",
		"item_uid": starterUID, "count": 1,
	}); rpcCode(err) != 9 {
		t.Fatalf("sell bound code=%d (%v), want9", rpcCode(err), err)
	}
	// Sell one bought unit: selling price floor(6/5)=1, forged client price ignored.
	sresp, err := callRPC(t, sell, ctx, map[string]any{
		"character_id": "c1", "request_id": "sell-1", "merchant_id": "vado_provisioner",
		"item_uid": boughtUID, "count": 1, "price": 999,
	})
	if err != nil || sresp["duplicate"] != false || int64(sresp["gold"].(float64)) != 89 ||
		int64(sresp["total"].(float64)) != 1 || int64(sresp["unit_price"].(float64)) != 1 {
		t.Fatalf("sell: %v %v", sresp, err)
	}
	buybackID := int64(sresp["buyback_id"].(float64))
	if buybackID != 1 {
		t.Fatalf("buyback id = %d, want 1", buybackID)
	}
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	if entry := cur.Buyback; len(entry) != 1 || entry[0].ID != 1 || entry[0].DefID != "potion_health" ||
		entry[0].Count != 1 || entry[0].UnitPrice != 1 {
		t.Fatalf("buyback state = %+v", cur.Buyback)
	}
	if cur.CountItem("potion_health") != 4 {
		t.Fatalf("potion total after sell = %d, want 4", cur.CountItem("potion_health"))
	}

	// BUYBACK: at the recorded selling price (1), forged price ignored.
	bresp, err := callRPC(t, buyback, ctx, map[string]any{
		"character_id": "c1", "request_id": "bb-1", "merchant_id": "vado_provisioner",
		"buyback_id": buybackID, "count": 1, "price": 0,
	})
	if err != nil || int64(bresp["gold"].(float64)) != 88 || int64(bresp["total"].(float64)) != 1 {
		t.Fatalf("buyback: %v %v", bresp, err)
	}
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	if len(cur.Buyback) != 0 || cur.CountItem("potion_health") != 5 {
		t.Fatalf("after buyback: buyback=%+v count=%d", cur.Buyback, cur.CountItem("potion_health"))
	}
	// Repeat buyback of the consumed entry is refused.
	if _, err := callRPC(t, buyback, ctx, map[string]any{
		"character_id": "c1", "request_id": "bb-2", "merchant_id": "vado_provisioner",
		"buyback_id": buybackID, "count": 1,
	}); rpcCode(err) != 9 {
		t.Fatalf("repeat buyback code=%d (%v), want9", rpcCode(err), err)
	}

	// Equipped unbound item cannot be sold (ownership/slot constraint).
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	unboundArmorUID := int64(0)
	if err := mutateCharacterInto(store, "u1", "c1", func(s *CharacterState) error {
		// buy unbound armor through the real add path, then equip it
		if err := s.AddItemsWithBinding("cloth_vest", 1, false); err != nil {
			return err
		}
		uid := uidByDef(s, "cloth_vest", boolPtr(false))
		if err := s.Equip(uid); err != nil {
			return err
		}
		unboundArmorUID = uid
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := callRPC(t, sell, ctx, map[string]any{
		"character_id": "c1", "request_id": "sell-equipped", "merchant_id": "vado_armorer",
		"item_uid": unboundArmorUID, "count": 1,
	}); rpcCode(err) != 9 {
		t.Fatalf("sell equipped code=%d (%v), want9", rpcCode(err), err)
	}
	// BaseValue 0 item (unbound bow) cannot be sold.
	var zeroUID int64
	if err := mutateCharacterInto(store, "u1", "c1", func(s *CharacterState) error {
		if err := s.AddItemsWithBinding("bow_vado", 1, false); err != nil {
			return err
		}
		zeroUID = uidByDef(s, "bow_vado", nil)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := callRPC(t, sell, ctx, map[string]any{
		"character_id": "c1", "request_id": "sell-zero", "merchant_id": "vado_provisioner",
		"item_uid": zeroUID, "count": 1,
	}); rpcCode(err) != 9 {
		t.Fatalf("sell zero value code=%d (%v), want9", rpcCode(err), err)
	}

	// Price change: buy/sell use the new catalog value, an existing buyback
	// keeps the price recorded when sold.
	oldValue := itemDefs["potion_health"].BaseValue
	itemDefs["potion_health"] = withBaseValue(itemDefs["potion_health"], 10)
	defer func() { itemDefs["potion_health"] = withBaseValue(itemDefs["potion_health"], oldValue) }()
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	unboundPotion := uidByDef(cur, "potion_health", boolPtr(false))
	// Sell one at new price floor(10/5)=2 -> buyback unit price 2.
	sresp, err = callRPC(t, sell, ctx, map[string]any{
		"character_id": "c1", "request_id": "sell-price-2", "merchant_id": "vado_provisioner",
		"item_uid": unboundPotion, "count": 1,
	})
	if err != nil || int64(sresp["unit_price"].(float64)) != 2 {
		t.Fatalf("sell at changed price: %v %v", sresp, err)
	}
	newBB := int64(sresp["buyback_id"].(float64))
	// Change again to BaseValue 20: buy now costs 20, old buyback still costs 2.
	itemDefs["potion_health"] = withBaseValue(itemDefs["potion_health"], 20)
	goldBefore := 0
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	goldBefore = int(cur.Gold)
	bresp, err = callRPC(t, buyback, ctx, map[string]any{
		"character_id": "c1", "request_id": "bb-price", "merchant_id": "vado_provisioner",
		"buyback_id": newBB, "count": 1,
	})
	if err != nil || int64(bresp["total"].(float64)) != 2 || int64(bresp["gold"].(float64)) != int64(goldBefore)-2 {
		t.Fatalf("buyback after price change: %v %v (goldBefore=%d)", bresp, err, goldBefore)
	}
	bresp, err = callRPC(t, buy, ctx, map[string]any{
		"character_id": "c1", "request_id": "buy-price-20", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 1,
	})
	if err != nil || int64(bresp["unit_price"].(float64)) != 20 || int64(bresp["total"].(float64)) != 20 {
		t.Fatalf("buy at changed price: %v %v", bresp, err)
	}
	t.Logf("merchant: buy potion_health unit=6 total=12 gold=88; sell unit=1; buyback unit=1; price-change buy=20 old-buyback=2")
}

func boolPtr(b bool) *bool { return &b }

func withBaseValue(def ItemDef, v int) ItemDef {
	def.BaseValue = v
	return def
}

func mutateCharacterInto(store *fakeStore, user, char string, fn func(*CharacterState) error) error {
	_, err := mutateCharacter(context.Background(), store, user, char, false, fn)
	return err
}

func TestMerchantInsufficientGoldBagFullBuybackLimitAndOCC(t *testing.T) {
	store := newFakeStore()
	buy := rpcMerchantBuy(store)
	sell := rpcMerchantSell(store)
	buyback := rpcMerchantBuyback(store)
	ctx := invCtx("u1")

	// Insufficient gold: state untouched, no audit/request record.
	seedMerchantChar(t, store, "u1", "poor", 5)
	before, _, _ := peekCharacter(context.Background(), store, "u1", "poor")
	if _, err := callRPC(t, buy, ctx, map[string]any{
		"character_id": "poor", "request_id": "poor-1", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 1,
	}); rpcCode(err) != 9 {
		t.Fatalf("insufficient gold code=%d (%v), want9", rpcCode(err), err)
	}
	after, _, _ := peekCharacter(context.Background(), store, "u1", "poor")
	if after.Gold != 5 || after.Revision != before.Revision || len(after.EconomyLog) != 0 {
		t.Fatalf("failed buy mutated state: gold=%d rev=%d/%d log=%d",
			after.Gold, before.Revision, after.Revision, len(after.EconomyLog))
	}

	// Bag full: starter kit fills 5 slots; buying a non-stackable armor piece
	// needs a free slot -> ErrNoRoom, gold untouched (all or nothing).
	seedMerchantChar(t, store, "u1", "full", 100)
	if err := mutateCharacterInto(store, "u1", "full", func(s *CharacterState) error {
		s.BagSlots = 5
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := callRPC(t, buy, ctx, map[string]any{
		"character_id": "full", "request_id": "full-1", "merchant_id": "vado_armorer",
		"item_def_id": "cloth_vest", "count": 1,
	}); rpcCode(err) != 9 {
		t.Fatalf("bag full code=%d (%v), want9", rpcCode(err), err)
	}
	fullCur, _, _ := peekCharacter(context.Background(), store, "u1", "full")
	if fullCur.Gold != 100 || fullCur.CountItem("cloth_vest") != 1 {
		t.Fatalf("bag full buy mutated state: gold=%d vest=%d", fullCur.Gold, fullCur.CountItem("cloth_vest"))
	}

	// Buyback: insufficient gold leaves the entry intact; capacity failure
	// leaves the entry and gold intact; only the last 10 entries are kept.
	seedMerchantChar(t, store, "u1", "trader", 100)
	if err := mutateCharacterInto(store, "u1", "trader", func(s *CharacterState) error {
		// add 11 unbound potion stacks? one stack sold unit by unit gives 11 entries
		return s.AddItemsWithBinding("potion_stamina", 11, false)
	}); err != nil {
		t.Fatal(err)
	}
	trader, _, _ := peekCharacter(context.Background(), store, "u1", "trader")
	uid := uidByDef(trader, "potion_stamina", boolPtr(false))
	var lastBB int64
	for i := 0; i < 11; i++ {
		r, err := callRPC(t, sell, ctx, map[string]any{
			"character_id": "trader", "request_id": "sell-many-" + string(rune('a'+i)),
			"merchant_id": "vado_provisioner", "item_uid": uid, "count": 1,
		})
		if err != nil {
			t.Fatalf("sell %d: %v", i, err)
		}
		lastBB = int64(r["buyback_id"].(float64))
	}
	trader, _, _ = peekCharacter(context.Background(), store, "u1", "trader")
	if len(trader.Buyback) != 10 || trader.Buyback[0].ID != 2 || trader.Buyback[9].ID != 11 {
		t.Fatalf("buyback cap = %d entries (%+v), want 10 with ids 2..11", len(trader.Buyback), trader.Buyback)
	}
	// Drain gold to test insufficient buyback.
	if err := mutateCharacterInto(store, "u1", "trader", func(s *CharacterState) error {
		s.Gold = 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := callRPC(t, buyback, ctx, map[string]any{
		"character_id": "trader", "request_id": "bb-poor", "merchant_id": "vado_provisioner",
		"buyback_id": lastBB, "count": 1,
	}); rpcCode(err) != 9 {
		t.Fatalf("buyback insufficient gold code=%d (%v), want9", rpcCode(err), err)
	}
	trader, _, _ = peekCharacter(context.Background(), store, "u1", "trader")
	if len(trader.Buyback) != 10 {
		t.Fatalf("failed buyback removed entry: %d", len(trader.Buyback))
	}

	// Concurrent buys with only enough gold for one: exactly one succeeds,
	// gold goes to zero and only one item is added.
	seedMerchantChar(t, store, "u1", "race", 6)
	var wg sync.WaitGroup
	results := make(chan map[string]any, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		id := "race-" + string(rune('a'+i))
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			r, e := callRPC(t, buy, ctx, map[string]any{
				"character_id": "race", "request_id": id, "merchant_id": "vado_provisioner",
				"item_def_id": "potion_health", "count": 1,
			})
			if e != nil {
				errs <- e
				return
			}
			results <- r
		}(id)
	}
	wg.Wait()
	close(results)
	close(errs)
	for e := range errs {
		if rpcCode(e) != 9 {
			t.Fatalf("concurrent buy unexpected error: %v (code %d)", e, rpcCode(e))
		}
	}
	successes := 0
	for r := range results {
		if r["duplicate"] == false {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent buys successes = %d, want 1", successes)
	}
	race, _, _ := peekCharacter(context.Background(), store, "u1", "race")
	if race.Gold != 0 || race.CountItem("potion_health") != 4 || len(race.EconomyLog) != 1 {
		t.Fatalf("race result: gold=%d potions=%d log=%d, want 0/4/1",
			race.Gold, race.CountItem("potion_health"), len(race.EconomyLog))
	}

	// Same request id concurrently: one applies, one reports duplicate, OCC
	// retry never double-charges.
	seedMerchantChar(t, store, "u1", "dupe", 100)
	wg = sync.WaitGroup{}
	resCh := make(chan map[string]any, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := callRPC(t, buy, ctx, map[string]any{
				"character_id": "dupe", "request_id": "same-buy", "merchant_id": "vado_provisioner",
				"item_def_id": "potion_health", "count": 1,
			})
			if e != nil {
				t.Errorf("duplicate request error: %v", e)
				return
			}
			resCh <- r
		}()
	}
	wg.Wait()
	close(resCh)
	applied, dup := 0, 0
	for r := range resCh {
		if r["duplicate"] == true {
			dup++
		} else {
			applied++
		}
	}
	if applied != 1 || dup != 1 {
		t.Fatalf("same request id applied=%d duplicate=%d, want 1/1", applied, dup)
	}
	dupe, _, _ := peekCharacter(context.Background(), store, "u1", "dupe")
	if dupe.Gold != 94 || dupe.CountItem("potion_health") != 4 || len(dupe.EconomyLog) != 1 {
		t.Fatalf("duplicate request result: gold=%d potions=%d log=%d",
			dupe.Gold, dupe.CountItem("potion_health"), len(dupe.EconomyLog))
	}

	// OCC conflict on buy retries and settles exactly once.
	seedMerchantChar(t, store, "u1", "occ", 100)
	store.mu.Lock()
	store.writeConflicts = 1
	store.mu.Unlock()
	if _, err := callRPC(t, buy, ctx, map[string]any{
		"character_id": "occ", "request_id": "occ-buy", "merchant_id": "vado_provisioner",
		"item_def_id": "potion_health", "count": 1,
	}); err != nil {
		t.Fatalf("occ buy: %v", err)
	}
	occ, _, _ := peekCharacter(context.Background(), store, "u1", "occ")
	if occ.Gold != 94 || occ.CountItem("potion_health") != 4 || len(occ.EconomyLog) != 1 {
		t.Fatalf("occ buy result: gold=%d potions=%d log=%d",
			occ.Gold, occ.CountItem("potion_health"), len(occ.EconomyLog))
	}
	_ = errors.Is
}

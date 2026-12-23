package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/heroiclabs/nakama-common/runtime"
)

func TestStarterKitAndItemDefinitions(t *testing.T) {
	st := NewCharacterState("u", "c", "Hero", 1)
	if len(st.Items) != 5 {
		t.Fatalf("starter items = %d, want 5", len(st.Items))
	}
	want := []struct {
		uid   int64
		def   string
		count int
		slot  int
	}{
		{1, "rusty_sword", 1, 0},
		{2, "cloth_vest", 1, 1},
		{3, "cloth_helm", 1, 2},
		{4, "potion_health", 3, 3},
		{5, "potion_stamina", 2, 4},
	}
	for i, w := range want {
		it := st.Items[i]
		if it.UID != w.uid || it.DefID != w.def || it.Count != w.count ||
			it.Container != ContainerBag || it.Slot != w.slot || !it.Bound {
			t.Fatalf("starter item %d = %+v, want %+v", i, it, w)
		}
	}
	if def := itemDefs["potion_health"]; def.Category != ItemCategoryConsumable ||
		def.MaxStack != 15 || !def.Destroyable || def.EquipSlot != SlotNone || def.CampRefill != 3 {
		t.Fatalf("potion_health def = %+v", def)
	}
	if def := itemDefs["potion_stamina"]; def.Category != ItemCategoryConsumable ||
		def.MaxStack != 15 || !def.Destroyable || def.CampRefill != 2 {
		t.Fatalf("potion_stamina def = %+v", def)
	}
	if def := itemDefs["cloth_vest"]; def.Category != ItemCategoryArmor || def.EquipSlot != SlotChest {
		t.Fatalf("cloth_vest def = %+v", def)
	}
}

func TestInventoryMoveMergeSplitDestroyEquipUnequip(t *testing.T) {
	st := NewCharacterState("u", "c", "Hero", 1)
	// MOVE potion stack from slot 3 to empty slot 5.
	if err := st.MoveItem(ContainerBag, 3, ContainerBag, 5, 4); err != nil {
		t.Fatalf("move potion: %v", err)
	}
	if it := st.ItemAt(ContainerBag, 5); it == nil || it.UID != 4 || it.Count != 3 {
		t.Fatalf("after move slot5 = %+v", it)
	}
	if st.ItemAt(ContainerBag, 3) != nil {
		t.Fatal("source slot not emptied")
	}
	// SPLIT 1 unit into empty slot 6 with a fresh uid (max 5 + 1 = 6).
	newUID, err := st.SplitItem(ContainerBag, 5, ContainerBag, 6, 1, 4)
	if err != nil || newUID != 6 {
		t.Fatalf("split: uid=%d err=%v", newUID, err)
	}
	if src := st.ItemAt(ContainerBag, 5); src == nil || src.Count != 2 {
		t.Fatalf("source after split = %+v", src)
	}
	if dst := st.ItemAt(ContainerBag, 6); dst == nil || dst.UID != 6 || dst.Count != 1 || dst.DefID != "potion_health" {
		t.Fatalf("split stack = %+v", dst)
	}
	// MOVE slot 6 onto slot 5 merges (max stack 15) and retires uid 6.
	if err := st.MoveItem(ContainerBag, 6, ContainerBag, 5, 6); err != nil {
		t.Fatalf("merge move: %v", err)
	}
	if st.ItemAt(ContainerBag, 6) != nil {
		t.Fatal("merged source still present")
	}
	if it := st.ItemAt(ContainerBag, 5); it == nil || it.UID != 4 || it.Count != 3 {
		t.Fatalf("merged stack = %+v", it)
	}
	// SPLIT/MOVE errors: invalid count, occupied target, stale uid, bad slot.
	if _, err := st.SplitItem(ContainerBag, 5, ContainerBag, 7, 3, 4); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("split full count: %v", err)
	}
	if _, err := st.SplitItem(ContainerBag, 5, ContainerBag, 5, 1, 4); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("split onto itself: %v", err)
	}
	if _, err := st.SplitItem(ContainerBag, 5, ContainerBag, 0, 1, 4); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("split to occupied slot: %v", err)
	}
	if _, err := st.SplitItem(ContainerBag, 5, ContainerEquipment, 1, 1, 4); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("split to equipment: %v", err)
	}
	if err := st.MoveItem(ContainerBag, 5, ContainerBag, 7, 999); !errors.Is(err, ErrStaleItem) {
		t.Fatalf("stale uid move: %v", err)
	}
	if err := st.MoveItem(ContainerBag, 99, ContainerBag, 7, 4); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("bad slot move: %v", err)
	}

	// EQUIP via MOVE: sword slot0 -> equipment weapon slot 1, armor slot1 -> chest slot3.
	if err := st.MoveItem(ContainerBag, 0, ContainerEquipment, SlotWeapon, 1); err != nil {
		t.Fatalf("equip sword: %v", err)
	}
	if it := st.ItemAt(ContainerEquipment, SlotWeapon); it == nil || it.DefID != "rusty_sword" || !it.Bound {
		t.Fatalf("equipped sword = %+v", it)
	}
	if err := st.MoveItem(ContainerBag, 1, ContainerEquipment, SlotChest, 2); err != nil {
		t.Fatalf("equip vest: %v", err)
	}
	// Wrong slot and level gates.
	if err := st.MoveItem(ContainerBag, 2, ContainerEquipment, SlotWeapon, 3); !errors.Is(err, ErrCannotEquip) {
		t.Fatalf("armor into weapon slot: %v", err)
	}
	if err := st.AddItems("bow_vado", 1); err != nil {
		t.Fatalf("add bow: %v", err)
	}
	var bowUID int64
	for _, it := range st.Items {
		if it.DefID == "bow_vado" {
			bowUID = it.UID
		}
	}
	if err := st.MoveItem(ContainerBag, 99, ContainerBag, 7, 1); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("expected bad source slot, got %v", err)
	}
	// Equip bow into the alternate weapon slot (7).
	var bowSlot int
	for _, it := range st.Items {
		if it.UID == bowUID {
			bowSlot = it.Slot
		}
	}
	if err := st.MoveItem(ContainerBag, bowSlot, ContainerEquipment, SlotWeaponAlt, bowUID); err != nil {
		t.Fatalf("equip bow alt: %v", err)
	}
	if st.ItemAt(ContainerEquipment, SlotWeaponAlt).DefID != "bow_vado" {
		t.Fatal("bow not in alternate slot")
	}
	// Swap primary and alternate weapons (both fit weapon slots).
	if err := st.MoveItem(ContainerEquipment, SlotWeapon, ContainerEquipment, SlotWeaponAlt, 1); err != nil {
		t.Fatalf("swap weapons: %v", err)
	}
	if st.ItemAt(ContainerEquipment, SlotWeapon).DefID != "bow_vado" ||
		st.ItemAt(ContainerEquipment, SlotWeaponAlt).DefID != "rusty_sword" {
		t.Fatalf("weapon swap wrong: %+v %+v", st.ItemAt(ContainerEquipment, SlotWeapon), st.ItemAt(ContainerEquipment, SlotWeaponAlt))
	}
	// UNEQUIP sword to the first free bag slot.
	freeSlot := st.firstFreeBagSlot()
	slot, err := st.Unequip(1)
	if err != nil || slot != freeSlot {
		t.Fatalf("unequip: slot=%d want=%d err=%v", slot, freeSlot, err)
	}
	if st.ItemAt(ContainerEquipment, SlotWeaponAlt) != nil || st.ItemAt(ContainerBag, slot).DefID != "rusty_sword" {
		t.Fatal("unequip did not move the sword to the bag")
	}
	// Level gate: royal_blade requires level 40.
	if err := st.AddItems("royal_blade", 1); err != nil {
		t.Fatal(err)
	}
	var royalSlot int
	for _, it := range st.Items {
		if it.DefID == "royal_blade" {
			royalSlot = it.Slot
		}
	}
	if err := st.MoveItem(ContainerBag, royalSlot, ContainerEquipment, SlotWeaponAlt, st.ItemAt(ContainerBag, royalSlot).UID); !errors.Is(err, ErrCannotEquip) {
		t.Fatalf("royal_blade equip at level1: %v", err)
	}

	// DESTROY: partial and whole stack; locked equipment/indestructible.
	destroyed, err := st.DestroyItem(ContainerBag, 5, 1, 4)
	if err != nil || destroyed != 1 || st.ItemAt(ContainerBag, 5).Count != 2 {
		t.Fatalf("partial destroy: n=%d err=%v stack=%+v", destroyed, err, st.ItemAt(ContainerBag, 5))
	}
	if _, err := st.DestroyItem(ContainerBag, 5, 5, 4); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("destroy more than stack: %v", err)
	}
	if _, err := st.DestroyItem(ContainerEquipment, SlotWeapon, 0, bowUID); !errors.Is(err, ErrLocked) {
		t.Fatalf("destroy equipped: %v", err)
	}
	swordSlot := slot
	if _, err := st.DestroyItem(ContainerBag, swordSlot, 0, 1); !errors.Is(err, ErrLocked) {
		t.Fatalf("destroy indestructible sword: %v", err)
	}
	destroyed, err = st.DestroyItem(ContainerBag, 5, 0, 4)
	if err != nil || destroyed != 2 || st.ItemAt(ContainerBag, 5) != nil {
		t.Fatalf("whole stack destroy: n=%d err=%v", destroyed, err)
	}
}

func TestInventoryAddCapacityMaxStackAndOldSave(t *testing.T) {
	st := NewCharacterState("u", "c", "Hero", 1)
	// Existing potion_health stack has 3; adding 14 fills it to 15 (+12) and
	// opens a new stack of 2 in the first free slot (slot 5).
	if err := st.AddItems("potion_health", 14); err != nil {
		t.Fatalf("add 14: %v", err)
	}
	if it := st.ItemAt(ContainerBag, 3); it.Count != 15 {
		t.Fatalf("stack not filled: %+v", it)
	}
	if it := st.ItemAt(ContainerBag, 5); it == nil || it.Count != 2 || it.DefID != "potion_health" {
		t.Fatalf("overflow stack = %+v", it)
	}
	// Bag full: 5 slots all occupied in a fresh state; a non-stackable item
	// cannot fit and the state is unchanged.
	full := NewCharacterState("u", "c2", "Hero", 1)
	full.BagSlots = 5
	before := len(full.Items)
	if err := full.AddItems("cloth_helm", 1); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("add to full bag: %v", err)
	}
	if len(full.Items) != before {
		t.Fatal("failed AddItems mutated the state")
	}
	// AddItems all-or-nothing when even overflow cannot fit.
	full2 := NewCharacterState("u", "c3", "Hero", 1)
	full2.BagSlots = 5
	if err := full2.AddItems("potion_health", 20); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("overflow with full bag: %v", err)
	}
	if full2.CountItem("potion_health") != 3 {
		t.Fatalf("failed AddItems changed count: %d", full2.CountItem("potion_health"))
	}
	// Max stack 15 per new stack: adding 31 potions to a state with empty bag
	// needs 3 slots (15+15+1); with 2 free slots it fails.
	empty := &CharacterState{Format: StateFormat, UserID: "u", CharacterID: "c", Level: 1, BagSlots: 2}
	if err := empty.AddItems("potion_stamina", 31); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("31 with 2 slots: %v", err)
	}
	if len(empty.Items) != 0 {
		t.Fatal("failed multi-stack add mutated state")
	}
	empty.BagSlots = 3
	if err := empty.AddItems("potion_stamina", 31); err != nil {
		t.Fatalf("31 with 3 slots: %v", err)
	}
	counts := []int{empty.ItemAt(ContainerBag, 0).Count, empty.ItemAt(ContainerBag, 1).Count, empty.ItemAt(ContainerBag, 2).Count}
	if counts[0] != 15 || counts[1] != 15 || counts[2] != 1 {
		t.Fatalf("stack counts = %v, want 15/15/1", counts)
	}
	// Old save: 3 items, Slot -1, no revision/requests. Normalize assigns bag
	// slots and leaves equipment untouched.
	old := &CharacterState{Format: StateFormat, UserID: "u", CharacterID: "old", Name: "Old", Realm: 1,
		Level: 1, BagSlots: 30,
		Items: []Item{
			{UID: 1, DefID: "rusty_sword", Count: 1, Container: ContainerBag, Slot: -1},
			{UID: 2, DefID: "cloth_vest", Count: 1, Container: ContainerBag, Slot: -1},
			{UID: 3, DefID: "cloth_helm", Count: 1, Container: ContainerBag, Slot: -1},
		}}
	old.Normalize()
	for i, it := range old.Items {
		if it.Slot != i {
			t.Fatalf("old save item %d slot = %d, want %d", i, it.Slot, i)
		}
	}
	if err := old.AddItems("potion_health", 3); err != nil {
		t.Fatalf("old save add potions: %v", err)
	}
	if old.ItemAt(ContainerBag, 3) == nil || old.ItemAt(ContainerBag, 3).DefID != "potion_health" {
		t.Fatalf("old save add slot3 = %+v", old.ItemAt(ContainerBag, 3))
	}
}

func invCtx(userID string) context.Context {
	return context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, userID)
}

func callRPC(t *testing.T, fn nakamaRpcFunc, ctx context.Context, payload any) (map[string]any, error) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	out, err := fn(ctx, silentLogger{}, nil, nil, string(raw))
	if err != nil {
		return nil, err
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("response: %v (%s)", err, out)
	}
	return resp, nil
}

func seedInventoryChar(t *testing.T, store *fakeStore, user, char string) *CharacterState {
	t.Helper()
	st, err := mutateCharacter(context.Background(), store, user, char, true, func(s *CharacterState) error {
		s.Name, s.Realm = "Inv", 1
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestInventoryOpRPCIdempotencyOCCAndErrors(t *testing.T) {
	store := newFakeStore()
	seedInventoryChar(t, store, "u1", "c1")
	fn := rpcInventoryOp(store)
	ctx := invCtx("u1")

	// MOVE via RPC: potion stack slot3 -> slot10 with request id.
	resp, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": InventoryOpMove, "request_id": "req-move-1",
		"from_container": 0, "from_slot": 3, "to_container": 0, "to_slot": 10,
		"count": 0, "expected_uid": 4,
	})
	if err != nil || resp["ok"] != true || resp["duplicate"] != false {
		t.Fatalf("move rpc: %v %v", resp, err)
	}
	rev1 := int64(resp["revision"].(float64))
	// Same request id again: duplicate, no mutation, no revision bump.
	resp2, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": InventoryOpMove, "request_id": "req-move-1",
		"from_container": 0, "from_slot": 3, "to_container": 0, "to_slot": 10,
		"count": 0, "expected_uid": 4,
	})
	if err != nil || resp2["duplicate"] != true {
		t.Fatalf("duplicate move: %v %v", resp2, err)
	}
	if int64(resp2["revision"].(float64)) != rev1 {
		t.Fatalf("duplicate bumped revision: %d -> %v", rev1, resp2["revision"])
	}

	// SPLIT with an injected OCC conflict: the mutation must retry and
	// produce exactly one new stack.
	store.mu.Lock()
	store.writeConflicts = 1
	store.mu.Unlock()
	resp, err = callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": InventoryOpSplit, "request_id": "req-split-1",
		"from_container": 0, "from_slot": 10, "to_container": 0, "to_slot": 11,
		"count": 1, "expected_uid": 4,
	})
	if err != nil || resp["ok"] != true || int64(resp["new_uid"].(float64)) != 6 {
		t.Fatalf("split rpc with conflict: %v %v", resp, err)
	}
	cur, _, _ := peekCharacter(context.Background(), store, "u1", "c1")
	if cur.ItemAt(ContainerBag, 10).Count != 2 || cur.ItemAt(ContainerBag, 11).Count != 1 {
		t.Fatalf("split persisted wrong: %+v / %+v", cur.ItemAt(ContainerBag, 10), cur.ItemAt(ContainerBag, 11))
	}

	// Errors map to RPC codes and never mutate.
	if _, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": InventoryOpMove, "from_container": 0, "from_slot": 10,
		"to_container": 0, "to_slot": 12, "count": 0, "expected_uid": 999,
	}); rpcCode(err) != 9 {
		t.Fatalf("stale uid code = %d (%v), want 9", rpcCode(err), err)
	}
	if _, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": InventoryOpSplit, "from_container": 0, "from_slot": 10,
		"to_container": 0, "to_slot": 11, "count": 1, "expected_uid": 4,
	}); rpcCode(err) != 9 {
		t.Fatalf("occupied split code = %d (%v), want 9", rpcCode(err), err)
	}
	if _, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": InventoryOpDestroy, "from_container": 0, "from_slot": 10,
		"count": 0, "expected_uid": 4,
	}); err != nil {
		// destroying the potion stack is allowed
		t.Fatalf("destroy potion: %v", err)
	}
	if _, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": InventoryOpDestroy, "from_container": 0, "from_slot": 11,
		"count": 1, "expected_uid": 6,
	}); err != nil {
		t.Fatalf("destroy split potion: %v", err)
	}
	if _, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": InventoryOpDestroy, "from_container": 0, "from_slot": 0,
		"count": 0, "expected_uid": 1,
	}); rpcCode(err) != 9 {
		t.Fatalf("destroy sword code = %d (%v), want 9", rpcCode(err), err)
	}
	if _, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": 99, "from_container": 0, "from_slot": 0,
	}); rpcCode(err) != 3 {
		t.Fatalf("bad op code = %d (%v), want 3", rpcCode(err), err)
	}
	if _, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "user_id": "other", "op": InventoryOpMove,
	}); rpcCode(err) != 7 {
		t.Fatalf("stolen user code = %d (%v), want 7", rpcCode(err), err)
	}

	// Unequip RPC: equip sword through inventory_op, then unequip_item.
	if _, err := callRPC(t, fn, ctx, map[string]any{
		"character_id": "c1", "op": InventoryOpMove, "request_id": "req-equip-1",
		"from_container": 0, "from_slot": 0, "to_container": 1, "to_slot": SlotWeapon,
		"count": 0, "expected_uid": 1,
	}); err != nil {
		t.Fatalf("equip via op: %v", err)
	}
	un, err := callRPC(t, rpcUnequipItem(store), ctx, map[string]any{
		"character_id": "c1", "item_uid": 1,
	})
	if err != nil || un["ok"] != true || int(un["slot"].(float64)) < 0 {
		t.Fatalf("unequip rpc: %v %v", un, err)
	}
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	if cur.ItemAt(ContainerEquipment, SlotWeapon) != nil {
		t.Fatal("unequip rpc left the sword equipped")
	}
	// Old save via RPC: legacy slot -1 is normalized and moved.
	oldJSON := `{"format":1,"user_id":"u-old","character_id":"c-old","name":"Old","realm":1,"xp_total":0,"level":1,"gold":0,"bag_slots":30,"items":[{"uid":1,"def_id":"rusty_sword","count":1,"container":0,"slot":-1},{"uid":2,"def_id":"cloth_vest","count":1,"container":0,"slot":-1},{"uid":3,"def_id":"cloth_helm","count":1,"container":0,"slot":-1}],"updated_at":1700000000}`
	if err := store.WriteCharacter(context.Background(), "u-old", "c-old", oldJSON, ""); err != nil {
		t.Fatal(err)
	}
	oldResp, err := callRPC(t, fn, invCtx("u-old"), map[string]any{
		"character_id": "c-old", "op": InventoryOpMove, "request_id": "old-move-1",
		"from_container": 0, "from_slot": 0, "to_container": 0, "to_slot": 5,
		"count": 0, "expected_uid": 1,
	})
	if err != nil || oldResp["ok"] != true {
		t.Fatalf("old save move: %v %v", oldResp, err)
	}
	oldCur, _, _ := peekCharacter(context.Background(), store, "u-old", "c-old")
	if oldCur.ItemAt(ContainerBag, 5) == nil || oldCur.ItemAt(ContainerBag, 5).UID != 1 {
		t.Fatalf("old save moved item = %+v", oldCur.ItemAt(ContainerBag, 5))
	}
}

func TestZoneConsumeItemIdempotencyConcurrencyAndRollback(t *testing.T) {
	key := []byte("consume-test-key")
	store := newFakeStore()
	st := seedInventoryChar(t, store, "u1", "c1")
	fn := rpcZoneConsumeItem(store, key)

	// Golden signature vector shared with the Go zone.
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "consume_item_v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Version int                `json:"version"`
		Key     string             `json:"key"`
		Request ConsumeItemRequest `json:"request"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if SignConsumeItem(golden.Request, []byte(golden.Key)) != golden.Request.Sig ||
		!VerifyConsumeItem(golden.Request, []byte(golden.Key)) {
		t.Fatal("consume golden signature mismatch")
	}

	req := ConsumeItemRequest{EventID: "consume:inst:cr1:10:0", UserID: "u1", CharacterID: "c1",
		ItemDefID: "potion_health", Count: 1}
	req.Sig = SignConsumeItem(req, key)
	resp, err := callRPC(t, fn, context.Background(), req)
	if err != nil || resp["applied"] != true || resp["duplicate"] != false ||
		int(resp["remaining"].(float64)) != 2 || int64(resp["revision"].(float64)) != st.Revision+1 {
		t.Fatalf("consume first: %v %v", resp, err)
	}
	rev := int64(resp["revision"].(float64))
	// Duplicate event id: no second decrement, no revision bump.
	resp, err = callRPC(t, fn, context.Background(), req)
	if err != nil || resp["applied"] != false || resp["duplicate"] != true ||
		int(resp["remaining"].(float64)) != 2 || int64(resp["revision"].(float64)) != rev {
		t.Fatalf("consume duplicate: %v %v", resp, err)
	}
	// Bad signature and non-consumable definitions are rejected.
	bad := req
	bad.EventID = "consume:other"
	bad.Sig = "bad"
	if _, err := callRPC(t, fn, context.Background(), bad); rpcCode(err) != 16 {
		t.Fatalf("bad consume sig code=%d (%v), want16", rpcCode(err), err)
	}
	nonConsumable := ConsumeItemRequest{EventID: "consume:sword", UserID: "u1", CharacterID: "c1",
		ItemDefID: "rusty_sword", Count: 1}
	nonConsumable.Sig = SignConsumeItem(nonConsumable, key)
	if _, err := callRPC(t, fn, context.Background(), nonConsumable); rpcCode(err) != 3 {
		t.Fatalf("non-consumable code=%d (%v), want3", rpcCode(err), err)
	}

	// Concurrent duplicate consume requests: exactly one applies, one is a
	// duplicate, and the stack loses exactly one unit.
	req2 := ConsumeItemRequest{EventID: "consume:inst:cr1:20:0", UserID: "u1", CharacterID: "c1",
		ItemDefID: "potion_health", Count: 1}
	req2.Sig = SignConsumeItem(req2, key)
	var wg sync.WaitGroup
	results := make(chan map[string]any, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := callRPC(t, fn, context.Background(), req2)
			if e != nil {
				errs <- e
				return
			}
			results <- r
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent consume error: %v", e)
	}
	applied, duplicates := 0, 0
	for r := range results {
		if r["applied"] == true {
			applied++
		}
		if r["duplicate"] == true {
			duplicates++
		}
	}
	if applied != 1 || duplicates != 1 {
		t.Fatalf("concurrent consume applied=%d duplicates=%d, want 1/1", applied, duplicates)
	}
	cur, _, _ := peekCharacter(context.Background(), store, "u1", "c1")
	if cur.CountItem("potion_health") != 1 {
		t.Fatalf("potion_health after two consumes = %d, want 1", cur.CountItem("potion_health"))
	}
	// Last unit consumed: the stack disappears and UID dies.
	req3 := ConsumeItemRequest{EventID: "consume:inst:cr1:30:0", UserID: "u1", CharacterID: "c1",
		ItemDefID: "potion_health", Count: 1}
	req3.Sig = SignConsumeItem(req3, key)
	if r, err := callRPC(t, fn, context.Background(), req3); err != nil || int(r["remaining"].(float64)) != 0 {
		t.Fatalf("last consume: %v %v", r, err)
	}
	cur, _, _ = peekCharacter(context.Background(), store, "u1", "c1")
	if cur.CountItem("potion_health") != 0 || cur.itemIndexByUID(4) >= 0 {
		t.Fatalf("empty stack survived: %+v", cur.Items)
	}
	// Consuming with no stock fails cleanly without mutation (the zone rolls
	// back its local effect).
	req4 := ConsumeItemRequest{EventID: "consume:inst:cr1:40:0", UserID: "u1", CharacterID: "c1",
		ItemDefID: "potion_health", Count: 1}
	req4.Sig = SignConsumeItem(req4, key)
	if _, err := callRPC(t, fn, context.Background(), req4); rpcCode(err) != 9 {
		t.Fatalf("empty stock code=%d (%v), want9", rpcCode(err), err)
	}
	after, _, _ := peekCharacter(context.Background(), store, "u1", "c1")
	if after.Revision != cur.Revision || after.CountItem("potion_health") != 0 {
		t.Fatalf("failed consume mutated state: rev %d->%d", cur.Revision, after.Revision)
	}
	// potion_stamina also consumes from its stack.
	req5 := ConsumeItemRequest{EventID: "consume:inst:cr1:50:1", UserID: "u1", CharacterID: "c1",
		ItemDefID: "potion_stamina", Count: 1}
	req5.Sig = SignConsumeItem(req5, key)
	if r, err := callRPC(t, fn, context.Background(), req5); err != nil || int(r["remaining"].(float64)) != 1 {
		t.Fatalf("stamina consume: %v %v", r, err)
	}
	// Snapshot reports authoritative consumable counts.
	snap := ComputeCombatSnapshot(after)
	if snap.Consumables[1] != 2 || snap.Consumables[0] != 0 {
		t.Fatalf("snapshot consumables after first consume = %v, want [0 2]", snap.Consumables)
	}
	t.Logf("zone consume: concurrent duplicate applied=1 duplicate=1; potion_health 2->1->0; no-stock rejected without mutation; potion_stamina remaining=1; snapshot consumables=%v", snap.Consumables)
}

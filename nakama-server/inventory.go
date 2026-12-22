package main

// M6-4 §I: authoritative inventory operations over the single-object
// CharacterState (original docs/items.md, progression.md §4 and
// scripts/shared/progression/inventory_ops.gd). The slice keeps the existing
// Item record (container 0 bag / 1 equipment, slot index) and adds the
// missing rules: bag slot indices and capacity, stacking, split, merge,
// move/swap, equip/unequip, destroy, UID allocation and bounded idempotency
// keys. Every operation validates before mutating (all or nothing) and runs
// inside mutateCharacter's OCC loop.

const (
	inventoryRequestsCap = 64
	consumedEventsCap    = 128
)

// normalizeInventorySlots assigns bag slots to legacy items (Slot < 0 or
// duplicated) and repairs equipment slots so older saves keep working.
func normalizeInventorySlots(s *CharacterState) {
	usedBag := map[int]bool{}
	for i := range s.Items {
		it := &s.Items[i]
		if it.Container != ContainerBag {
			continue
		}
		if it.Slot >= 0 && it.Slot < s.BagSlots && !usedBag[it.Slot] {
			usedBag[it.Slot] = true
			continue
		}
		assigned := -1
		for slot := 0; slot < s.BagSlots; slot++ {
			if !usedBag[slot] {
				assigned = slot
				break
			}
		}
		if assigned >= 0 {
			it.Slot = assigned
			usedBag[assigned] = true
		}
	}
	usedEq := map[int]bool{}
	for i := range s.Items {
		it := &s.Items[i]
		if it.Container != ContainerEquipment {
			continue
		}
		if it.Slot >= SlotWeapon && it.Slot <= SlotWeaponAlt && !usedEq[it.Slot] {
			usedEq[it.Slot] = true
			continue
		}
		def, ok := itemDefs[it.DefID]
		slot := SlotNone
		if ok {
			if def.EquipSlot == SlotWeapon {
				if !usedEq[SlotWeapon] {
					slot = SlotWeapon
				} else if !usedEq[SlotWeaponAlt] {
					slot = SlotWeaponAlt
				}
			} else if def.EquipSlot != SlotNone && !usedEq[def.EquipSlot] {
				slot = def.EquipSlot
			}
		}
		if slot != SlotNone {
			it.Slot = slot
			usedEq[slot] = true
		}
	}
}

// InventorySlotValid reports whether (container, slot) exists in the state.
func InventorySlotValid(s *CharacterState, container, slot int) bool {
	switch container {
	case ContainerBag:
		return slot >= 0 && slot < s.BagSlots
	case ContainerEquipment:
		return slot >= SlotWeapon && slot <= SlotWeaponAlt
	}
	return false
}

func (s *CharacterState) itemIndexAt(container, slot int) int {
	for i := range s.Items {
		if s.Items[i].Container == container && s.Items[i].Slot == slot {
			return i
		}
	}
	return -1
}

func (s *CharacterState) itemIndexByUID(uid int64) int {
	for i := range s.Items {
		if s.Items[i].UID == uid {
			return i
		}
	}
	return -1
}

// ItemAt returns the item in (container, slot) or nil.
func (s *CharacterState) ItemAt(container, slot int) *Item {
	if idx := s.itemIndexAt(container, slot); idx >= 0 {
		return &s.Items[idx]
	}
	return nil
}

// NextItemUID allocates a fresh instance uid (max existing + 1).
func (s *CharacterState) NextItemUID() int64 {
	var max int64
	for _, it := range s.Items {
		if it.UID > max {
			max = it.UID
		}
	}
	return max + 1
}

// firstFreeBagSlot returns the lowest free bag slot or -1.
func (s *CharacterState) firstFreeBagSlot() int {
	for slot := 0; slot < s.BagSlots; slot++ {
		if s.itemIndexAt(ContainerBag, slot) < 0 {
			return slot
		}
	}
	return -1
}

// fitsSlot reports whether def may be equipped in equipment slot.
func fitsSlot(def ItemDef, slot int) bool {
	switch def.Category {
	case ItemCategoryWeapon:
		return slot == SlotWeapon || slot == SlotWeaponAlt
	case ItemCategoryArmor:
		return def.EquipSlot != SlotNone && slot == def.EquipSlot
	}
	return false
}

func bindOnEquip(it *Item, def ItemDef) {
	if def.BindRule == BindRuleOnEquip || def.BindRule == BindRuleOnPickup {
		it.Bound = true
	}
}

// MoveItem performs MOVE (move, merge, swap, equip or unequip) between
// (fromContainer, fromSlot) and (toContainer, toSlot). expectedUID guards
// against stale client views.
func (s *CharacterState) MoveItem(fromContainer, fromSlot, toContainer, toSlot int, expectedUID int64) error {
	if !InventorySlotValid(s, fromContainer, fromSlot) || !InventorySlotValid(s, toContainer, toSlot) ||
		(fromContainer == toContainer && fromSlot == toSlot) {
		return ErrBadRequest
	}
	fromIdx := s.itemIndexAt(fromContainer, fromSlot)
	if fromIdx < 0 || s.Items[fromIdx].UID != expectedUID {
		return ErrStaleItem
	}
	def, ok := itemDefs[s.Items[fromIdx].DefID]
	if !ok {
		return ErrIllegalItem
	}
	toIdx := s.itemIndexAt(toContainer, toSlot)
	if toContainer == ContainerBag {
		if toIdx < 0 {
			s.Items[fromIdx].Container = ContainerBag
			s.Items[fromIdx].Slot = toSlot
			return nil
		}
		target := &s.Items[toIdx]
		if _, tOK := itemDefs[target.DefID]; tOK && target.DefID == s.Items[fromIdx].DefID && def.MaxStack > 1 &&
			target.Count < def.MaxStack && target.Bound == s.Items[fromIdx].Bound {
			room := def.MaxStack - target.Count
			moved := s.Items[fromIdx].Count
			if moved > room {
				moved = room
			}
			target.Count += moved
			s.Items[fromIdx].Count -= moved
			if s.Items[fromIdx].Count <= 0 {
				uid := s.Items[fromIdx].UID
				_ = uid
				s.Items = append(s.Items[:fromIdx], s.Items[fromIdx+1:]...)
			}
			return nil
		}
		// Swap the two items' positions.
		s.Items[fromIdx].Container, s.Items[toIdx].Container = ContainerBag, ContainerBag
		s.Items[fromIdx].Slot, s.Items[toIdx].Slot = toSlot, fromSlot
		return nil
	}
	if toContainer != ContainerEquipment {
		return ErrBadRequest
	}
	if !fitsSlot(def, toSlot) {
		return ErrCannotEquip
	}
	if def.RequiredLevel > s.Level {
		return ErrCannotEquip
	}
	if toIdx < 0 {
		s.Items[fromIdx].Container = ContainerEquipment
		s.Items[fromIdx].Slot = toSlot
		bindOnEquip(&s.Items[fromIdx], def)
		return nil
	}
	// Target occupied: swap; the target item must be allowed in the source
	// position when that is also equipment.
	target := &s.Items[toIdx]
	tDef, tOK := itemDefs[target.DefID]
	if !tOK {
		return ErrIllegalItem
	}
	if fromContainer == ContainerEquipment {
		if !fitsSlot(tDef, fromSlot) {
			return ErrCannotEquip
		}
		if tDef.RequiredLevel > s.Level {
			return ErrCannotEquip
		}
	}
	s.Items[fromIdx].Container = ContainerEquipment
	s.Items[fromIdx].Slot = toSlot
	bindOnEquip(&s.Items[fromIdx], def)
	s.Items[toIdx].Container = fromContainer
	s.Items[toIdx].Slot = fromSlot
	if fromContainer == ContainerEquipment {
		bindOnEquip(&s.Items[toIdx], tDef)
	}
	return nil
}

// SplitItem splits count units out of the source stack into the empty bag
// slot (toContainer must be the bag) with a new instance UID.
func (s *CharacterState) SplitItem(fromContainer, fromSlot, toContainer, toSlot, count int, expectedUID int64) (int64, error) {
	if toContainer != ContainerBag || !InventorySlotValid(s, fromContainer, fromSlot) ||
		!InventorySlotValid(s, toContainer, toSlot) || count < 1 ||
		(fromContainer == toContainer && fromSlot == toSlot) {
		return 0, ErrBadRequest
	}
	fromIdx := s.itemIndexAt(fromContainer, fromSlot)
	if fromIdx < 0 || s.Items[fromIdx].UID != expectedUID {
		return 0, ErrStaleItem
	}
	if count >= s.Items[fromIdx].Count {
		return 0, ErrBadRequest
	}
	if _, ok := itemDefs[s.Items[fromIdx].DefID]; !ok {
		return 0, ErrIllegalItem
	}
	if s.itemIndexAt(toContainer, toSlot) >= 0 {
		return 0, ErrNoRoom
	}
	newUID := s.NextItemUID()
	source := &s.Items[fromIdx]
	newItem := Item{
		UID: newUID, DefID: source.DefID, Count: count,
		Container: ContainerBag, Slot: toSlot, Bound: source.Bound,
	}
	source.Count -= count
	s.Items = append(s.Items, newItem)
	return newUID, nil
}

// DestroyItem removes count units (0 = the whole stack) from a bag item.
// Equipped items and indestructible definitions are locked.
func (s *CharacterState) DestroyItem(container, slot, count int, expectedUID int64) (int, error) {
	if !InventorySlotValid(s, container, slot) || count < 0 {
		return 0, ErrBadRequest
	}
	idx := s.itemIndexAt(container, slot)
	if idx < 0 || s.Items[idx].UID != expectedUID {
		return 0, ErrStaleItem
	}
	def, ok := itemDefs[s.Items[idx].DefID]
	if !ok {
		return 0, ErrIllegalItem
	}
	if container == ContainerEquipment || !def.Destroyable {
		return 0, ErrLocked
	}
	if count > s.Items[idx].Count {
		return 0, ErrBadRequest
	}
	destroyed := count
	if destroyed == 0 {
		destroyed = s.Items[idx].Count
	}
	s.Items[idx].Count -= destroyed
	if s.Items[idx].Count <= 0 {
		s.Items = append(s.Items[:idx], s.Items[idx+1:]...)
	}
	return destroyed, nil
}

// Unequip moves an equipped item back into the first free bag slot.
func (s *CharacterState) Unequip(uid int64) (int, error) {
	idx := s.itemIndexByUID(uid)
	if idx < 0 {
		return 0, ErrItemNotFound
	}
	if s.Items[idx].Container != ContainerEquipment {
		return 0, ErrBadRequest
	}
	slot := s.firstFreeBagSlot()
	if slot < 0 {
		return 0, ErrNoRoom
	}
	s.Items[idx].Container = ContainerBag
	s.Items[idx].Slot = slot
	return slot, nil
}

// AddItems adds count units of defID to the bag with the definition's
// binding rule (ON_PICKUP binds new items). See AddItemsWithBinding.
func (s *CharacterState) AddItems(defID string, count int) error {
	def, ok := itemDefs[defID]
	if !ok {
		return ErrIllegalItem
	}
	return s.AddItemsWithBinding(defID, count, def.BindRule == BindRuleOnPickup)
}

// AddItemsWithBinding adds count units of defID to the bag with an explicit
// binding: first into matching stacks with room (bag slot order), then into
// new stacks in free bag slots. All or nothing (ErrNoRoom when it does not
// fit). Merchant purchases pass bound=false (bought goods are unbound and
// can be sold back).
func (s *CharacterState) AddItemsWithBinding(defID string, count int, bound bool) error {
	def, ok := itemDefs[defID]
	if !ok {
		return ErrIllegalItem
	}
	if count < 1 {
		return ErrBadRequest
	}
	type addition struct {
		idx   int // existing item index or -1
		slot  int
		units int
	}
	var plan []addition
	left := count
	if def.MaxStack > 1 {
		for slot := 0; slot < s.BagSlots && left > 0; slot++ {
			idx := s.itemIndexAt(ContainerBag, slot)
			if idx < 0 {
				continue
			}
			it := &s.Items[idx]
			if it.DefID == defID && it.Bound == bound && it.Count < def.MaxStack {
				add := def.MaxStack - it.Count
				if add > left {
					add = left
				}
				plan = append(plan, addition{idx: idx, slot: slot, units: add})
				left -= add
			}
		}
	}
	for slot := 0; slot < s.BagSlots && left > 0; slot++ {
		if s.itemIndexAt(ContainerBag, slot) >= 0 {
			continue
		}
		add := left
		if add > def.MaxStack {
			add = def.MaxStack
		}
		plan = append(plan, addition{idx: -1, slot: slot, units: add})
		left -= add
	}
	if left > 0 {
		return ErrNoRoom
	}
	for _, step := range plan {
		if step.idx >= 0 {
			s.Items[step.idx].Count += step.units
			continue
		}
		s.Items = append(s.Items, Item{
			UID: s.NextItemUID(), DefID: defID, Count: step.units,
			Container: ContainerBag, Slot: step.slot, Bound: bound,
		})
	}
	return nil
}

// RemoveItems removes count units of defID: preferUID first when it matches,
// then bag slots ascending, then equipment. All or nothing (ErrStaleItem when
// there are not enough units).
func (s *CharacterState) RemoveItems(defID string, count int, preferUID int64) (int, error) {
	if count < 1 {
		return 0, ErrBadRequest
	}
	if _, ok := itemDefs[defID]; !ok {
		return 0, ErrIllegalItem
	}
	total := 0
	for _, it := range s.Items {
		if it.DefID == defID {
			total += it.Count
		}
	}
	if total < count {
		return 0, ErrStaleItem
	}
	var order []int
	if preferUID != 0 {
		if idx := s.itemIndexByUID(preferUID); idx >= 0 && s.Items[idx].DefID == defID {
			order = append(order, idx)
		}
	}
	for slot := 0; slot < s.BagSlots; slot++ {
		if idx := s.itemIndexAt(ContainerBag, slot); idx >= 0 && s.Items[idx].DefID == defID && !containsInt(order, idx) {
			order = append(order, idx)
		}
	}
	for slot := SlotWeapon; slot <= SlotWeaponAlt; slot++ {
		if idx := s.itemIndexAt(ContainerEquipment, slot); idx >= 0 && s.Items[idx].DefID == defID && !containsInt(order, idx) {
			order = append(order, idx)
		}
	}
	left := count
	for _, idx := range order {
		if left <= 0 {
			break
		}
		take := s.Items[idx].Count
		if take > left {
			take = left
		}
		s.Items[idx].Count -= take
		left -= take
	}
	if left > 0 {
		return 0, ErrStaleItem
	}
	kept := s.Items[:0]
	for _, it := range s.Items {
		if it.Count > 0 {
			kept = append(kept, it)
		}
	}
	s.Items = kept
	return count, nil
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// CountItem totals the units of defID in bag and equipment.
func (s *CharacterState) CountItem(defID string) int {
	total := 0
	for _, it := range s.Items {
		if it.DefID == defID {
			total += it.Count
		}
	}
	return total
}

// InventoryRequestSeen records a client request_id; returns false when the id
// was already applied (bounded list).
func (s *CharacterState) InventoryRequestSeen(id string) bool {
	if id == "" {
		return false
	}
	for _, k := range s.InventoryRequests {
		if k == id {
			return false
		}
	}
	s.InventoryRequests = append(s.InventoryRequests, id)
	if len(s.InventoryRequests) > inventoryRequestsCap {
		s.InventoryRequests = s.InventoryRequests[len(s.InventoryRequests)-inventoryRequestsCap:]
	}
	return true
}

// ConsumedEventSeen records a signed zone consumption event id; returns false
// on duplicates.
func (s *CharacterState) ConsumedEventSeen(id string) bool {
	if id == "" {
		return false
	}
	for _, k := range s.ConsumedEvents {
		if k == id {
			return false
		}
	}
	s.ConsumedEvents = append(s.ConsumedEvents, id)
	if len(s.ConsumedEvents) > consumedEventsCap {
		s.ConsumedEvents = s.ConsumedEvents[len(s.ConsumedEvents)-consumedEventsCap:]
	}
	return true
}

// RemoveFromBagUID removes count units from the bag stack uid for a merchant
// sale. Bound items, equipped items and items without value cannot be sold
// (base_value 0). Returns the removed definition and units.
func (s *CharacterState) RemoveFromBagUID(uid int64, count int) (Item, error) {
	var removed Item
	idx := s.itemIndexByUID(uid)
	if idx < 0 {
		return removed, ErrItemNotFound
	}
	it := &s.Items[idx]
	def, ok := itemDefs[it.DefID]
	if !ok {
		return removed, ErrIllegalItem
	}
	if it.Container != ContainerBag {
		return removed, ErrLocked
	}
	if count < 1 || count > it.Count {
		return removed, ErrBadRequest
	}
	if it.Bound {
		return removed, ErrBoundItem
	}
	if def.BaseValue <= 0 {
		return removed, ErrNotSellable
	}
	removed = *it
	it.Count -= count
	if it.Count <= 0 {
		s.Items = append(s.Items[:idx], s.Items[idx+1:]...)
	}
	removed.Count = count
	return removed, nil
}

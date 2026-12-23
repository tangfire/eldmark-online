package game

import "fmt"

// ConsumeEvent is one committed consumable waiting for Nakama confirmation.
type ConsumeEvent struct {
	EventID     string
	NetID       uint16
	UserID      string
	CharacterID string
	CharRef     string
	ItemDefID   string
	Slot        int
	Tick        uint32
}

type consumePreState struct {
	slot      int
	stamina   int
	exhausted bool
	ready     uint32
	charges   int
}

type pendingConsume struct {
	eventID   string
	netID     uint16
	itemDefID string
	slot      int
	tick      uint32
	pre       consumePreState
}

// SetConsumeSink installs the consumable confirmation sink (nil keeps the
// standalone immediate effect). The callback must be non-blocking.
func (w *World) SetConsumeSink(fn func(ConsumeEvent)) { w.onConsumeSink = fn }

// PendingConsumes reports how many consumptions await confirmation.
func (w *World) PendingConsumes() int { return len(w.pendingConsumes) }

// ConsumeCounters returns confirmed/rejected consumption counts.
func (w *World) ConsumeCounters() (confirmed, rejected int) {
	return w.consumeConfirmed, w.consumeRejected
}

// ConsumeStale counts confirmations for an event no longer pending (late
// duplicate after the entity left, or an unknown event id).
func (w *World) ConsumeStale() int { return w.consumeStale }

// dropPendingConsumesFor forgets every pending consumable of a removed body.
func (w *World) dropPendingConsumesFor(netID uint16) {
	for id, p := range w.pendingConsumes {
		if p != nil && p.netID == netID {
			delete(w.pendingConsumes, id)
		}
	}
	delete(w.consumePre, netID)
}

// pendingConsumeSlotsFor reports which consumable slots have an unresolved
// confirmation for the entity: snapshots must not clobber their optimistic
// local reservation until the confirmation resolves.
func (w *World) pendingConsumeSlotsFor(netID uint16) [2]bool {
	var slots [2]bool
	for _, p := range w.pendingConsumes {
		if p != nil && p.netID == netID && p.slot >= 0 && p.slot < 2 {
			slots[p.slot] = true
		}
	}
	return slots
}

// ConfirmConsume resolves a pending consumption from Nakama: accepted applies
// the potion effect once (potion_regen status or stamina restore); rejected
// restores the local charge and cooldown and applies nothing.
func (w *World) ConfirmConsume(eventID string, accepted, duplicate bool, tick uint32) bool {
	return w.ConfirmConsumeWithRevision(eventID, accepted, duplicate, 0, tick)
}

// ConfirmConsumeWithRevision is ConfirmConsume plus Nakama's committed state
// Revision. The revision becomes a floor: snapshots fetched before the
// consume (lower revision) can no longer overwrite its authoritative counts.
func (w *World) ConfirmConsumeWithRevision(eventID string, accepted, duplicate bool, revision int64, tick uint32) bool {
	p := w.pendingConsumes[eventID]
	if p == nil {
		w.consumeStale++
		return false
	}
	delete(w.pendingConsumes, eventID)
	e := w.entities[p.netID]
	if e == nil {
		w.consumeStale++
		return false
	}
	if accepted && revision > 0 && revision > e.consumeRevisionFloor {
		e.consumeRevisionFloor = revision
	}
	if !accepted {
		if e.Combat != nil {
			if cur := e.Combat.chargesOf(p.slot); cur < p.pre.charges {
				e.Combat.setCharges(p.slot, p.pre.charges)
			}
			e.Combat.ConsumableReadyTick = p.pre.ready
		}
		w.consumeRejected++
		return true
	}
	w.consumeConfirmed++
	if e.Dead || e.Combat == nil {
		return true
	}
	switch p.itemDefID {
	case "potion_health":
		w.ApplyStatus(e, StatusIDPotionRegen, e.NetID, tick, 0, 1, 0)
	case "potion_stamina":
		e.Combat.Stamina += abilityPotionStamina.StaminaRestore
		if e.Combat.Stamina > CombatStaminaMax {
			e.Combat.Stamina = CombatStaminaMax
		}
		if e.Combat.Exhausted && e.Combat.Stamina > CombatExhaustedExitThreshold {
			e.Combat.Exhausted = false
		}
	}
	return true
}

// M6-4 §G: minimal shared ability commit path. On the cast tick an ability
// with a self status (potion_regen for potion_health) or a self heal applies
// it once; the stamina restore and slot cooldown live in CombatState. Melee
// ability hits (shield_bash, shield_rush) resolve through resolveHits on
// their active window, projectile abilities fire through fireProjectiles.

func (w *World) processAbilityCommits(tick uint32) {
	for _, id := range w.order {
		e := w.entities[id]
		if e == nil || e.Dead || e.Combat == nil {
			continue
		}
		if e.Combat.Action != ActionAbility || e.Combat.Ability == nil {
			continue
		}
		ab := e.Combat.Ability
		if int(tick-e.Combat.ActionTick) != ab.CastTicks {
			continue
		}
		if ab.ConsumableIndex >= 0 && w.onConsumeSink != nil {
			slot := ab.ConsumableIndex
			itemDef := "potion_health"
			if slot == 1 {
				itemDef = "potion_stamina"
			}
			key := e.CharRef
			if key == "" {
				key = e.CharacterID
			}
			if key == "" {
				key = fmt.Sprintf("net%d", e.NetID)
			}
			eventID := fmt.Sprintf("consume:%s:%s:%d:%d", w.InstanceID, key, tick, slot)
			pre, ok := w.consumePre[e.NetID]
			if !ok {
				pre = consumePreState{
					slot: slot, stamina: e.Combat.Stamina, exhausted: e.Combat.Exhausted,
					ready: e.Combat.ConsumableReadyTick, charges: e.Combat.chargesOf(slot) + 1,
				}
			}
			delete(w.consumePre, e.NetID)
			w.pendingConsumes[eventID] = &pendingConsume{
				eventID: eventID, netID: e.NetID, itemDefID: itemDef, slot: slot, tick: tick, pre: pre,
			}
			w.onConsumeSink(ConsumeEvent{
				EventID: eventID, NetID: e.NetID, UserID: e.UserID,
				CharacterID: e.CharacterID, CharRef: e.CharRef,
				ItemDefID: itemDef, Slot: slot, Tick: tick,
			})
			continue
		}
		if ab.SelfStatusID != 0 {
			apps := ab.SelfStatusApplications
			if apps < 1 {
				apps = 1
			}
			w.ApplyStatus(e, ab.SelfStatusID, e.NetID, tick, 0, apps, 0)
		}
		if ab.SelfHeal > 0 {
			w.HealEntity(e, ab.SelfHeal, tick)
		}
	}
}

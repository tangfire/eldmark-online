package game

// CombatSnapshot is the authoritative player stat block fetched from Nakama
// (M6-4 §E). Identity fields scope the update to one character; Version is
// the persisted CharacterState.Revision and must never move backwards.
type CombatSnapshot struct {
	UserID        string
	CharacterID   string
	CharRef       string
	Version       int64
	PrimaryWeapon int    // Godot CombatCatalog weapon id; 0 = keep the default
	AltWeapon     int    // alternate weapon slot; 0 = none
	Consumables   [2]int // authoritative potion_health / potion_stamina counts
	Stats         CombatStats
}

// ApplyCombatSnapshot applies a fetched snapshot to the matching player
// entity. It never blocks and matches by (net id, user, character, charref)
// — never by display name. A snapshot older than the entity's current
// version (or a duplicate of a committed version > 0) is ignored so a late
// response cannot overwrite newer stats. Returns true when applied.
func (w *World) ApplyCombatSnapshot(netID uint16, snap CombatSnapshot) bool {
	e := w.entities[netID]
	if e == nil || e.Type != EntityPlayer {
		return false
	}
	if snap.UserID != "" && e.UserID != snap.UserID {
		return false
	}
	if snap.CharacterID != "" && e.CharacterID != snap.CharacterID {
		return false
	}
	if snap.CharRef != "" && e.CharRef != snap.CharRef {
		return false
	}
	if snap.Version < e.Stats.Version {
		return false
	}
	if snap.Version < e.consumeRevisionFloor {
		return false
	}
	if snap.Version == e.Stats.Version && e.Stats.Version > 0 {
		return false
	}
	e.Stats = snap.Stats
	e.Stats.Version = snap.Version
	if e.Stats.Level <= 0 {
		e.Stats.Level = 1
	}
	if e.Combat != nil {
		pending := w.pendingConsumeSlotsFor(netID)
		set := func(slot, n int) {
			if pending[slot] {
				// Keep the local reservation while Nakama's confirmation is
				// unresolved: the snapshot may predate the consume or be the
				// post-consume refresh; the next authoritative snapshot after
				// confirmation reconciles it.
				return
			}
			if n < 0 {
				n = 0
			}
			if n > 15 {
				n = 15
			}
			e.Combat.setCharges(slot, n)
		}
		set(0, snap.Consumables[0])
		set(1, snap.Consumables[1])
	}
	if snap.PrimaryWeapon != 0 {
		if primary := WeaponByCatalogID(uint16(snap.PrimaryWeapon)); primary != nil {
			var alt *WeaponDef
			if snap.AltWeapon != 0 && snap.AltWeapon != snap.PrimaryWeapon {
				alt = WeaponByCatalogID(uint16(snap.AltWeapon))
			}
			if e.Combat.Weapon != primary || e.Combat.AltWeapon != alt {
				e.Combat.SetDualWeapon(primary, alt)
			}
		}
	}
	return true
}

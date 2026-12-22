package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"

	"github.com/heroiclabs/nakama-common/runtime"
)

// M6-4 §E: authoritative combat snapshot.
//
// Nakama owns character level, equipment and the derived combat stats. The
// Go Zone fetches this snapshot out of its 60 Hz loop through an HMAC-signed
// server-to-server RPC (shared ZONE_TICKET_KEY, same trust boundary as
// settle_combat) and applies it to the player entity. The client never
// submits stats; equip_item and settle_combat remain the only mutation
// paths, and every committed mutation advances CharacterState.Revision so
// the zone can reject an older snapshot.

const (
	rpcIdCombatSnapshot      = "zone_combat_snapshot"
	CombatSnapshotFormat     = 1
	CombatBasePhysicalArmor  = 393 // reference medium armor at ilvl 52 (M6-4 §D)
	CombatBaseElementalArmor = 347
)

// combatWeaponCatalogIDs maps an ItemDef.RefID to the canonical weapon id of
// the Godot CombatCatalog (player_combat_v2.json: bow=1, sword_shield=6).
var combatWeaponCatalogIDs = map[string]int{
	"sword_shield": 6,
	"bow":          1,
}

// CombatStatsSnapshot is the minimal authoritative combat stat block derived
// from the saved character. Armor is the base reference armor plus the
// equipped pieces (slice compatibility: a character with no equipment keeps
// the pre-M6-4 damage numbers); resistances are permille by damage type.
type CombatStatsSnapshot struct {
	PhysicalArmor  int     `json:"physical_armor"`
	ElementalArmor int     `json:"elemental_armor"`
	Resistances    [6]int  `json:"resistances"`
	DamageScale    float64 `json:"damage_scale"`
	Level          int     `json:"level"`
}

// CombatSnapshot is the full zone-facing snapshot: identity, level/XP,
// state revision, equipped weapons (catalog ids, 0 = none) and stats.
type CombatSnapshot struct {
	Format        int    `json:"format"`
	UserID        string `json:"user_id"`
	CharacterID   string `json:"character_id"`
	CharRef       string `json:"char_ref"`
	Name          string `json:"name"`
	Realm         int    `json:"realm"`
	Level         int    `json:"level"`
	XPTotal       int64  `json:"xp_total"`
	Revision      int64  `json:"revision"`
	UpdatedAt     int64  `json:"updated_at"`
	PrimaryWeapon int    `json:"primary_weapon"`
	AltWeapon     int    `json:"alt_weapon"`
	// Consumables are the authoritative counts of the two consumable slots
	// (index 0 potion_health, index 1 potion_stamina), capped to the 4-bit
	// charge count the combat state can carry (15).
	Consumables [2]int              `json:"consumables"`
	Stats       CombatStatsSnapshot `json:"stats"`
}

// ComputeCombatSnapshot derives the combat snapshot from the persisted
// character state (level is always re-derived from XP through LevelForXP).
// Equipped items with an unknown definition or a level requirement above
// the character are ignored defensively.
func ComputeCombatSnapshot(st *CharacterState) CombatSnapshot {
	level := LevelForXP(st.XP)
	snap := CombatSnapshot{
		Format:      CombatSnapshotFormat,
		UserID:      st.UserID,
		CharacterID: st.CharacterID,
		CharRef:     st.CharRef,
		Name:        st.Name,
		Realm:       st.Realm,
		Level:       level,
		XPTotal:     st.XP,
		Revision:    st.Revision,
		UpdatedAt:   st.UpdatedAt,
		Stats: CombatStatsSnapshot{
			PhysicalArmor:  CombatBasePhysicalArmor,
			ElementalArmor: CombatBaseElementalArmor,
			DamageScale:    1.0,
			Level:          level,
		},
	}
	var consumables [2]int
	for _, it := range st.Items {
		switch it.DefID {
		case "potion_health":
			consumables[0] += it.Count
		case "potion_stamina":
			consumables[1] += it.Count
		}
		if it.Container != ContainerEquipment {
			continue
		}
		def, ok := itemDefs[it.DefID]
		if !ok || def.RequiredLevel > level {
			continue
		}
		if def.EquipSlot == SlotWeapon {
			id := combatWeaponCatalogIDs[def.RefID]
			if id == 0 {
				continue
			}
			if it.Slot == SlotWeaponAlt && snap.AltWeapon == 0 {
				snap.AltWeapon = id
				continue
			}
			if snap.PrimaryWeapon == 0 {
				snap.PrimaryWeapon = id
			} else if snap.AltWeapon == 0 {
				snap.AltWeapon = id
			}
			continue
		}
		snap.Stats.PhysicalArmor += def.PhysicalArmor
		snap.Stats.ElementalArmor += def.ElementalArmor
		for i := 0; i < len(snap.Stats.Resistances) && i < len(def.Resistances); i++ {
			snap.Stats.Resistances[i] += def.Resistances[i]
		}
	}
	for i := 0; i < 2; i++ {
		if consumables[i] > 15 {
			consumables[i] = 15
		}
	}
	snap.Consumables = consumables
	return snap
}

// CombatSnapshotRequest is the signed server-to-server fetch request.
type CombatSnapshotRequest struct {
	UserID      string `json:"user_id"`
	CharacterID string `json:"character_id"`
	CharRef     string `json:"char_ref"`
	Sig         string `json:"sig"`
}

func combatSnapshotSigInput(userID, characterID, charRef string) string {
	return "snap|" + userID + "|" + characterID + "|" + charRef
}

// SignCombatSnapshotRequest returns the base64url HMAC-SHA256 signature.
func SignCombatSnapshotRequest(req CombatSnapshotRequest, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(combatSnapshotSigInput(req.UserID, req.CharacterID, req.CharRef)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyCombatSnapshotRequest checks the request signature in constant time.
func VerifyCombatSnapshotRequest(req CombatSnapshotRequest, key []byte) bool {
	want := SignCombatSnapshotRequest(req, key)
	return hmac.Equal([]byte(want), []byte(req.Sig))
}

// rpcCombatSnapshot serves the authoritative snapshot to the Go Zone. The
// caller authenticates with the shared ticket key; the record is read
// without writing (peekCharacter), so fetching never bumps the revision.
func rpcCombatSnapshot(io storageIO, ticketKey []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		req := CombatSnapshotRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if req.UserID == "" || req.CharacterID == "" {
			return "", mapProgressionErr(ErrBadAmount)
		}
		if !VerifyCombatSnapshotRequest(req, ticketKey) {
			logger.Warn("zone_combat_snapshot bad signature user=%s char=%s", req.UserID, req.CharacterID)
			return "", mapProgressionErr(ErrBadSignature)
		}
		st, found, err := peekCharacter(ctx, io, req.UserID, req.CharacterID)
		if err != nil {
			return "", mapProgressionErr(err)
		}
		if !found {
			return "", mapProgressionErr(errCharacterNotFound)
		}
		if req.CharRef != "" && st.CharRef != req.CharRef {
			return "", mapProgressionErr(ErrForbiddenUser)
		}
		snap := ComputeCombatSnapshot(st)
		if snap.UserID == "" {
			snap.UserID = req.UserID
		}
		if snap.CharacterID == "" {
			snap.CharacterID = req.CharacterID
		}
		out, err := json.Marshal(snap)
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

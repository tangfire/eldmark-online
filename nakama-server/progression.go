package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

// Character progression and persistence rules for the M5-3 slice. The
// originals are eldmark-original/docs/advancement.md (60-level curve, XP
// sources), progression.md (wallet/inventory/save invariants S1-S9) and
// platform.md (storage envelope); the mapping and every simplification are
// recorded in eldmark-online/architecture/PROGRESSION_MIGRATION.md.
//
// Invariants kept from the original (progression.md §6):
//   - level is DERIVED from xp_total, never submitted by any caller;
//   - gold never goes negative and is clamped to the1e9 cap;
//   - the client submits intents only (equip, claim); every mutation runs
//     here, server-side, behind an OCC version check.

// StateFormat is the stored progress format; a newer format from a future
// build is rejected as stale instead of silently misread.
const StateFormat = 1

// Currency and sanity caps (progression.md §5: Gold cap 1e9; per-grant
// bounds defend against a compromised zone even though the HMAC already
// authenticates the caller).
const (
	GoldCap         int64 = 1_000_000_000
	MaxSettleXP     int64 = 5000
	MaxSettleGold   int64 = 10000
	StarterBagSlots       = 30
)

// MaxLevel is the advancement.md phase6-8 cap.
const MaxLevel = 60

// xpRate is r(L) from advancement.md: XP per hour at level L.
func xpRate(level int) float64 {
	return 6000 * (1 + 0.1*float64(level-1))
}

// XPToNext is xp_to_next(L) = round10(r(L) * m(L) / 60) with
// m(L) = 8 + 8.5*sqrt(L-1); ties round up (floor(x/10+0.5)*10).
// 0 at the cap.
func XPToNext(level int) int {
	if level >= MaxLevel || level < 1 {
		return 0
	}
	minutes := 8 + 8.5*math.Sqrt(float64(level-1))
	raw := xpRate(level) * minutes / 60
	return int(math.Floor(raw/10+0.5)) * 10
}

// LevelForXP walks the curve: the highest L whose cumulative requirement is
// still <= xp (level1 needs0). This is the ONLY place level comes from.
func LevelForXP(xp int64) int {
	if xp < 0 {
		return 1
	}
	level := 1
	var have int64
	for level < MaxLevel {
		next := int64(XPToNext(level))
		if have+next > xp {
			break
		}
		have += next
		level++
	}
	return level
}

// Item container codes (progression.md §4).
const (
	ContainerBag       = 0
	ContainerEquipment = 1
)

// Equipment slots (items.md: NONE/WEAPON/HEAD/CHEST/HANDS/LEGS/FEET).
// SlotWeaponAlt is the second weapon slot of the original equipment
// container (weapons 2 of the starter kit: sword and bow); a weapon item
// fills the primary slot first and the alternate slot second.
const (
	SlotNone      = 0
	SlotWeapon    = 1
	SlotHead      = 2
	SlotChest     = 3
	SlotHands     = 4
	SlotLegs      = 5
	SlotFeet      = 6
	SlotWeaponAlt = 7
)

// ItemDef is the small item registry of the slice (the original has the
// full data/tables; starter gear, the two starter weapons and the minimial
// M6-4 armor slice exist here).
//
// RefID maps an item to the original CombatCatalog reference: weapons use
// "sword_shield" / "bow" (resolved to catalog weapon ids by combat_snapshot.go).
// The armor values of cloth_vest/cloth_helm are the slice's reference armor
// at item level 52 (original items.md §3.2, light chest/head scaled by
// k(52)/k(60)); the full 90-piece armor table is not migrated.
type ItemDef struct {
	ID             string
	RefID          string
	Category       int
	EquipSlot      int
	RequiredLevel  int
	MaxStack       int
	BaseValue      int
	Starter        bool
	Destroyable    bool
	BindRule       int
	CampRefill     int
	PhysicalArmor  int
	ElementalArmor int
	Resistances    [6]int
}

// Item categories and binding rules (original item_definition.gd).
const (
	ItemCategoryWeapon     = 1
	ItemCategoryArmor      = 2
	ItemCategoryConsumable = 3

	BindRuleNone     = 0
	BindRuleOnEquip  = 1
	BindRuleOnPickup = 2
)

var itemDefs = map[string]ItemDef{
	"rusty_sword":       {ID: "rusty_sword", RefID: "sword_shield", Category: ItemCategoryWeapon, EquipSlot: SlotWeapon, RequiredLevel: 1, MaxStack: 1, Starter: true, BindRule: BindRuleOnPickup},
	"sword_shield_vado": {ID: "sword_shield_vado", RefID: "sword_shield", Category: ItemCategoryWeapon, EquipSlot: SlotWeapon, RequiredLevel: 1, MaxStack: 1, BindRule: BindRuleOnPickup},
	"bow_vado":          {ID: "bow_vado", RefID: "bow", Category: ItemCategoryWeapon, EquipSlot: SlotWeapon, RequiredLevel: 1, MaxStack: 1, BindRule: BindRuleOnPickup},
	"cloth_vest":        {ID: "cloth_vest", Category: ItemCategoryArmor, EquipSlot: SlotChest, RequiredLevel: 1, MaxStack: 1, BaseValue: 10, Starter: true, BindRule: BindRuleOnPickup, PhysicalArmor: 64, ElementalArmor: 102},
	"cloth_helm":        {ID: "cloth_helm", Category: ItemCategoryArmor, EquipSlot: SlotHead, RequiredLevel: 1, MaxStack: 1, BaseValue: 7, Starter: true, BindRule: BindRuleOnPickup, PhysicalArmor: 27, ElementalArmor: 44},
	"potion_health":     {ID: "potion_health", RefID: "potion_health", Category: ItemCategoryConsumable, EquipSlot: SlotNone, RequiredLevel: 1, MaxStack: 15, BaseValue: 6, Starter: true, Destroyable: true, BindRule: BindRuleOnPickup, CampRefill: 3},
	"potion_stamina":    {ID: "potion_stamina", RefID: "potion_stamina", Category: ItemCategoryConsumable, EquipSlot: SlotNone, RequiredLevel: 1, MaxStack: 15, BaseValue: 6, Starter: true, Destroyable: true, BindRule: BindRuleOnPickup, CampRefill: 2},
	// Illegal-by-example item: known definition but level requirement beyond
	// any slice character, used by the tests (items.md required_level<=40).
	"royal_blade": {ID: "royal_blade", RefID: "sword_shield", Category: ItemCategoryWeapon, EquipSlot: SlotWeapon, RequiredLevel: 40, MaxStack: 1},
}

// Item is one inventory instance (progression.md instance subset).
type Item struct {
	UID       int64  `json:"uid"`
	DefID     string `json:"def_id"`
	Count     int    `json:"count"`
	Container int    `json:"container"`
	Slot      int    `json:"slot"`
	Bound     bool   `json:"bound"`
}

// CharacterState is the persisted slice of a character (one Nakama storage
// object; the original splits it across characters/character_progress/
// item_instances/character_wallets tables).
type CharacterState struct {
	Format      int    `json:"format"`
	UserID      string `json:"user_id"`
	CharacterID string `json:"character_id"`
	Name        string `json:"name"`
	Realm       int    `json:"realm"`
	// CharRef is the server-generated GLOBAL character reference (M6-2A,
	// SOCIAL_MIGRATION §2): unique across accounts, the public social code,
	// carried in the zone ticket as the session key. It maps back to this
	// record's (user_id, character_id) through the charref:<ref> index;
	// empty until the first binding write.
	CharRef         string           `json:"char_ref,omitempty"`
	XP              int64            `json:"xp_total"` // the only XP truth
	Level           int              `json:"level"`    // derived on every load/mutate
	Gold            int64            `json:"gold"`
	BagSlots        int              `json:"bag_slots"`
	Items           []Item           `json:"items"`
	ClaimedRewards  []string         `json:"claimed_rewards"`            // claim idempotency keys
	SettledGrants   []string         `json:"settled_grants"`             // combat settle ids (bounded)
	Quests          QuestProgress    `json:"quests"`                     // M5-4 quest section (same OCC domain)
	HandoffSaves    []string         `json:"handoff_saves"`              // M6-1 save receipts (bounded idempotency keys)
	HandoffReceipts []HandoffReceipt `json:"handoff_receipts,omitempty"` // M6-1A immutable save receipts (bounded, lockstep with HandoffSaves)
	// Revision is the monotonic state version (M6-4 §E): incremented on
	// every committed OCC mutation, used by the zone combat snapshot to
	// reject stale snapshots. Old saves without the field start at 0.
	Revision int64 `json:"revision,omitempty"`
	// InventoryRequests/ConsumedEvents are bounded idempotency key lists for
	// client inventory operations and signed zone consumptions (M6-4 §I).
	InventoryRequests []string `json:"inventory_requests,omitempty"`
	ConsumedEvents    []string `json:"consumed_events,omitempty"`
	MerchantRequests  []string `json:"merchant_requests,omitempty"`
	// RequestFingerprints maps "<scope>:<id>" to the canonical request
	// parameters (M7-01 §C): a reused id with different parameters is
	// rejected instead of returning a duplicate success.
	RequestFingerprints map[string]string `json:"request_fingerprints,omitempty"`
	Buyback             []BuybackEntry    `json:"buyback,omitempty"`
	BuybackSeq          int64             `json:"buyback_seq,omitempty"`
	EconomyLog          []EconomyEntry    `json:"economy_log,omitempty"`
	UpdatedAt           int64             `json:"updated_at"`
}

// BuybackEntry is one sold stack remembered by the merchant (M6-4 §J): the
// last 10 entries are kept, at the unit selling price recorded when sold.
type BuybackEntry struct {
	ID        int64  `json:"id"`
	DefID     string `json:"def_id"`
	Count     int    `json:"count"`
	UnitPrice int64  `json:"unit_price"`
}

// EconomyEntry is the bounded audit trail of merchant operations.
type EconomyEntry struct {
	Reason    string `json:"reason"` // vendor_buy / vendor_sell / vendor_buyback
	DefID     string `json:"def_id"`
	Count     int    `json:"count"`
	GoldDelta int64  `json:"gold_delta"`
	RequestID string `json:"request_id,omitempty"`
}

// Runtime errors mapped to RPC error payloads.
var (
	ErrVersionConflict = errors.New("version conflict")
	ErrStaleState      = errors.New("stale character data")
	ErrForbiddenUser   = errors.New("user mismatch")
	ErrItemNotFound    = errors.New("item not in bag")
	ErrIllegalItem     = errors.New("illegal item definition")
	ErrCannotEquip     = errors.New("level or slot does not allow equipping")
	ErrAlreadyEquipped = errors.New("item already equipped")
	ErrBadAmount       = errors.New("amount out of range")
	ErrAlreadyClaimed  = errors.New("reward already claimed")
	ErrClaimNotEarned  = errors.New("reward not earned yet")
	ErrBadSignature    = errors.New("bad settle signature")
	// Identity errors (M6-2A): explicit, never a silent overwrite of a
	// persisted identity.
	ErrNoRoom              = errors.New("no room in the bag")
	ErrLocked              = errors.New("item cannot be removed")
	ErrStaleItem           = errors.New("item stack is stale")
	ErrBadRequest          = errors.New("invalid inventory request")
	ErrInsufficientGold    = errors.New("insufficient gold")
	ErrNotSellable         = errors.New("item cannot be sold")
	ErrBoundItem           = errors.New("bound item cannot be sold")
	ErrMerchantItem        = errors.New("item is not sold by this merchant")
	ErrBuybackNotFound     = errors.New("buyback entry not found")
	ErrIdempotencyConflict = errors.New("request id reused with different parameters")
	ErrRealmInvalid        = errors.New("realm is not open for this world")
	ErrRealmUnset          = errors.New("realm was never chosen for this character")
	ErrRealmConflict       = errors.New("character realm differs from the request")
	ErrNameConflict        = errors.New("character name differs from the request")
	ErrNameUnset           = errors.New("character name was never chosen for this character")
)

// NewCharacterState builds the default profile for a first read (creation
// intent): level1, no XP, no gold, starter bag with three items.
func NewCharacterState(userID, characterID, name string, realm int) *CharacterState {
	st := &CharacterState{
		Format:      StateFormat,
		UserID:      userID,
		CharacterID: characterID,
		Name:        name,
		Realm:       realm,
		Level:       1,
		BagSlots:    StarterBagSlots,
		UpdatedAt:   time.Now().Unix(),
	}
	st.Items = append(st.Items,
		Item{UID: 1, DefID: "rusty_sword", Count: 1, Container: ContainerBag, Slot: 0, Bound: true},
		Item{UID: 2, DefID: "cloth_vest", Count: 1, Container: ContainerBag, Slot: 1, Bound: true},
		Item{UID: 3, DefID: "cloth_helm", Count: 1, Container: ContainerBag, Slot: 2, Bound: true},
		Item{UID: 4, DefID: "potion_health", Count: 3, Container: ContainerBag, Slot: 3, Bound: true},
		Item{UID: 5, DefID: "potion_stamina", Count: 2, Container: ContainerBag, Slot: 4, Bound: true},
	)
	return st
}

// Normalize recomputes every derived field after a load or a mutation:
// level from XP, clamp gold, assign bag slots to legacy items, re-stamp
// UpdatedAt (S6/S8 style checks).
func (s *CharacterState) Normalize() {
	s.Level = LevelForXP(s.XP)
	if s.Gold < 0 {
		s.Gold = 0
	}
	if s.Gold > GoldCap {
		s.Gold = GoldCap
	}
	if s.BagSlots <= 0 {
		s.BagSlots = StarterBagSlots
	}
	normalizeInventorySlots(s)
	s.UpdatedAt = time.Now().Unix()
}

// CheckLoaded rejects data this build cannot trust: a format from a future
// build ("expired"/foreign character data) or another user's character.
func (s *CharacterState) CheckLoaded(sessionUser string) error {
	if s.Format > StateFormat {
		return ErrStaleState
	}
	if s.UserID != "" && s.UserID != sessionUser {
		return ErrForbiddenUser
	}
	return nil
}

// --- identity: realm, name, global character reference (M6-2A) ---

// OpenRealms are the realm codes this world accepts for creation and legacy
// completion (eldmark-original opens Vardheim + Solmarch for Vado; Askarra
// stays closed), as NetProtocol.Realm codes (1..3).
var OpenRealms = map[int]bool{1: true, 2: true}

// ValidateRealm reports whether realm may be persisted for a character.
func ValidateRealm(realm int) error {
	if !OpenRealms[realm] {
		return ErrRealmInvalid
	}
	return nil
}

// identityConflict reports payload-vs-persisted mismatches WITHOUT writing:
// an empty payload means "no opinion", a valid realm is checked against the
// open set, and a DIFFERENT persisted value is a hard conflict. Ordinary
// reads and zone switches never overwrite a stored identity (M6-2A §1.3).
func identityConflict(s *CharacterState, name string, realm int) error {
	if name != "" && s.Name != "" && s.Name != name {
		return ErrNameConflict
	}
	if realm != 0 {
		if err := ValidateRealm(realm); err != nil {
			return err
		}
		if s.Realm != 0 && s.Realm != realm {
			return ErrRealmConflict
		}
	}
	return nil
}

// applyIdentityIntent applies the client's first-time/completion intent
// inside an OCC mutation: conflict-check first, then fill a legacy blank
// exactly once (name or realm), keeping every persisted value.
func applyIdentityIntent(s *CharacterState, name string, realm int) error {
	if err := identityConflict(s, name, realm); err != nil {
		return err
	}
	if name != "" && s.Name == "" {
		s.Name = name
	}
	if realm != 0 && s.Realm == 0 {
		s.Realm = realm // one-time legacy completion / creation
	}
	return nil
}

// newCharRef mints the global character reference: "cr_" plus base32 of10
// random bytes —80 collision bits in the unambiguous RFC4648 alphabet
// (no I/L/O/U confusion), readable as the public social code.
func newCharRef() (string, error) {
	var raw [10]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "cr_" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:]), nil
}

// bindCharRef fills CharRef once; every later write keeps it (idempotent
// under OCC retries: the loser re-reads the winner's committed ref).
func bindCharRef(s *CharacterState) error {
	if s.CharRef != "" {
		return nil
	}
	ref, err := newCharRef()
	if err != nil {
		return err
	}
	s.CharRef = ref
	return nil
}

// AddXP applies a server-computed grant and re-derives the level; XP beyond
// the cap stops accumulating (original: veteran seals — not in the slice).
func (s *CharacterState) AddXP(amount int64) error {
	if amount < 0 || amount > MaxSettleXP {
		return ErrBadAmount
	}
	s.XP += amount
	if s.XP > int64(totalXPAtCap()) {
		s.XP = int64(totalXPAtCap())
	}
	s.Level = LevelForXP(s.XP)
	return nil
}

// AddGold applies a gain with the non-negative/cap rules: an amount that
// would break them is refused as a whole (progression.md §5).
func (s *CharacterState) AddGold(amount int64) error {
	if amount < 0 {
		if s.Gold+amount < 0 {
			return ErrBadAmount
		}
		s.Gold += amount
		return nil
	}
	if s.Gold+amount > GoldCap {
		s.Gold = GoldCap
		return nil
	}
	s.Gold += amount
	return nil
}

// totalXPAtCap is the cumulative XP of the60-level curve.
func totalXPAtCap() int {
	total := 0
	for l := 1; l < MaxLevel; l++ {
		total += XPToNext(l)
	}
	return total
}

// slotOccupied reports whether the equipment container holds an item in slot.
func (s *CharacterState) slotOccupied(slot int) bool {
	for _, it := range s.Items {
		if it.Container == ContainerEquipment && it.Slot == slot {
			return true
		}
	}
	return false
}

// Equip moves the bag item uid into its equipment slot with the ordered
// validation of progression.md §4 (illegal -> level -> slot -> already).
// Weapons fill the primary weapon slot first and the alternate slot second;
// armor pieces require their own slot to be free.
func (s *CharacterState) Equip(uid int64) error {
	idx := -1
	for i, it := range s.Items {
		if it.UID == uid {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrItemNotFound
	}
	if s.Items[idx].Container == ContainerEquipment {
		return ErrAlreadyEquipped
	}
	def, ok := itemDefs[s.Items[idx].DefID]
	if !ok {
		return ErrIllegalItem
	}
	if def.EquipSlot == SlotNone {
		return ErrIllegalItem
	}
	if def.RequiredLevel > s.Level {
		return ErrCannotEquip
	}
	slot := def.EquipSlot
	if def.EquipSlot == SlotWeapon {
		switch {
		case !s.slotOccupied(SlotWeapon):
			slot = SlotWeapon
		case !s.slotOccupied(SlotWeaponAlt):
			slot = SlotWeaponAlt
		default:
			return ErrCannotEquip
		}
	} else if s.slotOccupied(slot) {
		return ErrCannotEquip
	}
	s.Items[idx].Container = ContainerEquipment
	s.Items[idx].Slot = slot
	if def.BindRule == BindRuleOnEquip || def.BindRule == BindRuleOnPickup {
		s.Items[idx].Bound = true
	}
	return nil
}

// Equipped reports whether defID currently sits in the equipment container.
func (s *CharacterState) Equipped(defID string) bool {
	for _, it := range s.Items {
		if it.DefID == defID && it.Container == ContainerEquipment {
			return true
		}
	}
	return false
}

// ClaimReward applies an idempotent claim: key must be unclaimed and the
// claim must be earned (level claim <= current level; daily always earned).
// Returns the XP granted (0 for duplicates).
func (s *CharacterState) ClaimReward(key string, xp int64) (int64, error) {
	for _, k := range s.ClaimedRewards {
		if k == key {
			return 0, ErrAlreadyClaimed
		}
	}
	if xp < 0 || xp > MaxSettleXP {
		return 0, ErrBadAmount
	}
	if err := s.AddXP(xp); err != nil {
		return 0, err
	}
	s.ClaimedRewards = append(s.ClaimedRewards, key)
	return xp, nil
}

// DailyXP is the daily commission of advancement.md (0.06 * r(L)); the gold
// value of the original's daily tables is not migrated (documented).
func DailyXP(level int) int64 {
	if level < 1 {
		level = 1
	}
	return int64(math.Round(0.06 * xpRate(level)))
}

// SettleGrant is the zone -> Nakama combat reward grant (HMAC signed with
// the shared ZONE_TICKET_KEY; the client never sends one).
type SettleGrant struct {
	GrantID     string `json:"grant_id"`
	CharacterID string `json:"character_id"`
	UserID      string `json:"user_id"`
	XP          int64  `json:"xp"`
	Gold        int64  `json:"gold"`
	Sig         string `json:"sig"`
}

// settleSigInput is the canonical signed string (field order fixed).
func settleSigInput(g SettleGrant) string {
	return fmt.Sprintf("%s|%s|%s|%d|%d", g.GrantID, g.CharacterID, g.UserID, g.XP, g.Gold)
}

// SignSettle produces the base64url HMAC-SHA256 of the grant (zone side and
// tests share this helper through the same package layout).
func SignSettle(g SettleGrant, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(settleSigInput(g)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifySettle checks the signature in constant time via hmac.Equal.
func VerifySettle(g SettleGrant, key []byte) bool {
	want := SignSettle(g, key)
	return hmac.Equal([]byte(want), []byte(g.Sig))
}

// MarshalSettle wraps the grant as the JSON-string body Nakama's HTTP RPC
// endpoint expects (the payload field is a string).
func MarshalSettle(g SettleGrant) ([]byte, error) {
	inner, err := json.Marshal(g)
	if err != nil {
		return nil, err
	}
	return json.Marshal(string(inner))
}

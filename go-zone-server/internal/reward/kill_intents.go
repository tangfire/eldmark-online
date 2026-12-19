package reward

// Kill reward intents: the frozen per-recipient grants and the shared
// quest event of ONE NPC kill (M6-2C.1c). The zone computes eligibility
// (internal/game contribution), maps each CharRef to its legacy storage
// identity, and this file turns the frozen list into the signed payloads
// Nakama already settles (settle_combat grants + the kill_npc
// GameplayEvent) — no new paymaster, no new event type.
//
// Idempotency keys (a retry MUST reuse the same keys and the same frozen
// list):
//   - event id: "kill:<npc_life>:<tick>" where npc_life is
//     zone#net_id#generation — a respawn bumps the generation, and the
//     zone instance id is required to be unique per process boot so a
//     restarted process cannot collide with its own past (documented
//     contract for the M6-2C.2 wiring).
//   - grant id: "<event_id>:<character_id>" — one key per recipient per
//     kill; Nakama's settle_combat dedups on it (appendSettled).
//   - quest event: the event id itself, deduped per character inside
//     QuestProgress.AppliedEvents.
//
// CharRef is the GLOBAL character key; UserID/CharacterID are the LEGACY
// storage keys the settlement writes. An empty legacy identity is an
// explicit error — an unknown mapping must never silently drop or
// misdirect a reward.

import (
	"errors"
	"fmt"
	"strconv"
)

// KillMember is one eligible character's frozen reward line: the global
// key, the legacy storage identity, and the already-level-modified
// amounts the zone computed (gray members carry XP0 and Gray=true — they
// still take the kill credit).
type KillMember struct {
	CharRef     string `json:"char_ref"`
	UserID      string `json:"user_id"`
	CharacterID string `json:"character_id"`
	XP          int64  `json:"xp"`
	Gold        int64  `json:"gold"`
	Gray        bool   `json:"gray"`
}

// ErrUnknownIdentity: an eligible character without legacy storage keys
// (or without any identity at all). Explicit, never a silent skip.
var ErrUnknownIdentity = errors.New("kill reward: unknown CharRef to user/character mapping")

// ErrNoRecipients: nothing to pay (the caller should not settle at all).
var ErrNoRecipients = errors.New("kill reward: no recipients")

// KillEventID is the stable kill identity: NPC life (zone instance +
// net id + generation) plus the kill tick. Respawn, another instance and
// a process restart (with a fresh instance id) all produce different ids.
func KillEventID(npcLife string, tick uint64) string {
	return "kill:" + npcLife + ":" + strconv.FormatUint(tick, 10)
}

// GrantIDFor is the per-recipient idempotency key of one kill, keyed by
// the GLOBAL CharRef (M6-2C-NIGHT-02 H6): two accounts may legitimately
// share one legacy CharacterID, so the storage record identity
// (UserID, CharacterID) — never a bare CharacterID — must not merge
// payees, and each CharRef gets its own key. CharRef is globally unique
// and stable (M6-2A), which the legacy key is not.
func GrantIDFor(eventID, charRef string) string {
	return eventID + ":" + charRef
}

// KillIntentSet is the zone → Nakama payload of one kill, and the shape
// of the shared golden vector (testdata/kill_rewards_v1.json): the frozen
// member list, one signed grant per member and one signed kill_npc event
// for the quest objectives. Members keep the caller's stable order (the
// zone passes the sorted Eligible list).
type KillIntentSet struct {
	Version int           `json:"version"`
	EventID string        `json:"event_id"`
	NpcName string        `json:"npc_name"`
	Members []KillMember  `json:"members"`
	Grants  []Grant       `json:"grants"`
	Event   GameplayEvent `json:"quest_event"`
}

// BuildKillIntents validates the frozen list and signs everything with
// the shared zone key. Order is preserved and the identity rules are
// explicit (M6-2C-NIGHT-02 H6):
//   - a missing CharRef or a missing legacy (UserID, CharacterID) is an
//     unknown-mapping error — never a silent skip;
//   - the same CharRef twice is a duplicate recipient;
//   - two DIFFERENT CharRefs pointing at ONE storage record (same user +
//     character) is an error — one record cannot be paid twice under one
//     kill;
//   - two accounts sharing ONE legacy CharacterID (different users) are
//     DISTINCT payees and must both be paid — dedup never uses a bare
//     CharacterID.
func BuildKillIntents(npcLife, npcName string, tick uint64,
	members []KillMember, key []byte) (KillIntentSet, error) {
	var set KillIntentSet
	if len(members) == 0 {
		return set, ErrNoRecipients
	}
	seenRef := make(map[string]bool, len(members))
	seenRecord := make(map[[2]string]string, len(members)) // record → first ref
	for _, m := range members {
		if m.CharRef == "" {
			return KillIntentSet{}, fmt.Errorf("%w: missing char ref (user=%q character=%q)",
				ErrUnknownIdentity, m.UserID, m.CharacterID)
		}
		if m.UserID == "" || m.CharacterID == "" {
			return KillIntentSet{}, fmt.Errorf("%w: char=%q user=%q character=%q",
				ErrUnknownIdentity, m.CharRef, m.UserID, m.CharacterID)
		}
		if seenRef[m.CharRef] {
			return KillIntentSet{}, fmt.Errorf("kill reward: duplicate recipient ref %q", m.CharRef)
		}
		record := [2]string{m.UserID, m.CharacterID}
		if first, dup := seenRecord[record]; dup {
			return KillIntentSet{}, fmt.Errorf(
				"kill reward: recipients %q and %q map to one storage record (%s/%s)",
				first, m.CharRef, m.UserID, m.CharacterID)
		}
		seenRef[m.CharRef] = true
		seenRecord[record] = m.CharRef
	}

	set.Version = 1
	set.EventID = KillEventID(npcLife, tick)
	set.NpcName = npcName
	set.Members = append([]KillMember(nil), members...)
	set.Grants = make([]Grant, len(members))
	subjects := make([]EventSubject, len(members))
	for i, m := range members {
		g := Grant{
			GrantID:     GrantIDFor(set.EventID, m.CharRef),
			CharacterID: m.CharacterID,
			UserID:      m.UserID,
			XP:          m.XP,
			Gold:        m.Gold,
		}
		g.Sig = Sign(g, key)
		set.Grants[i] = g
		subjects[i] = EventSubject{UserID: m.UserID, CharacterID: m.CharacterID}
	}
	set.Event = GameplayEvent{
		EventID:      set.EventID,
		Type:         "kill_npc",
		Target:       npcName,
		Participants: subjects,
	}
	set.Event.Sig = SignGameplay(set.Event, key)
	return set, nil
}

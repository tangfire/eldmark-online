package game

// KillRewardIntents is the testable core of the zone's settle sink
// (M6-2C-NIGHT-02 N): frozen eligibility (contribution + party
// extension against the roster snapshot the heartbeat synced) →
// explicit identity mapping → signed per-recipient intents. main.go
// only chooses the settlement ENTRY (the -party-rewards switch: exactly
// one of the original single-killer path and this chain may run) and
// submits the result.
//
// Failure is explicit and total: an unevaluable kill or an unknown
// identity aborts with an error — never a partial payment, never a
// fabricated default level. THE ZONE HAS NO PLAYER-LEVEL SOURCE (traced
// M6-2C-03 §4.1: no join/auth field, no entity field — the level lives
// only in Nakama's CharacterState), so CreditRequest.Levels is
// deliberately absent: unknown = neutral (no modifier, no grey), pinned
// by TestKillRewardLevelsAbsentIsNeutral — the documented degradation
// of PARTY_MIGRATION §9.2. Enabling -party-rewards therefore pays the
// BASE rates for everyone until a real level source crosses the wire;
// grey names and level-scaled XP activate only with real levels.

import (
	"fmt"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/reward"
)

// KillRewardIntents evaluates one kill and builds its signed intents.
// rosters are the authoritative party snapshots ([][]string, full
// cross-zone membership); baseXP/baseGold come from reward.ForVictim.
func (w *World) KillRewardIntents(victim *Entity, tick uint32, rosters [][]string,
	baseXP, baseGold int, key []byte) (reward.KillIntentSet, error) {
	if victim == nil || victim.Npc == nil {
		return reward.KillIntentSet{}, fmt.Errorf("kill intents: not an NPC victim")
	}
	res, ok := w.NPCKillCredit(victim, tick, CreditRequest{
		BaseXP: baseXP, BaseGold: baseGold, Parties: rosters,
	})
	if !ok {
		return reward.KillIntentSet{}, fmt.Errorf("kill intents: kill %s@%d not evaluable",
			victim.Name, tick)
	}
	members, err := w.KillMembers(res)
	if err != nil {
		return reward.KillIntentSet{}, err // explicit: no partial list, no payment
	}
	return reward.BuildKillIntents(res.Life.String(), victim.Name,
		uint64(tick), members, key)
}

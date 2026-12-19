package game

// KillMembers maps a frozen CreditResult onto the reward package's
// per-recipient lines (M6-2C.1c): every eligible CharRef is resolved
// through THIS zone's player entities to the legacy (UserID, CharacterID)
// keys the settlement RPC writes. A missing entity or missing legacy
// identity is an explicit error — an unknown mapping must never silently
// drop or misdirect a reward (the caller aborts the whole kill's
// settlement instead of paying a partial list it cannot explain).

import (
	"fmt"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/reward"
)

// KillMembers builds the frozen recipient list of one kill. The order is
// the CreditResult's (sorted, stable); Gray flags come from the same
// result.
func (w *World) KillMembers(res CreditResult) ([]reward.KillMember, error) {
	gray := make(map[string]bool, len(res.Gray))
	for _, ref := range res.Gray {
		gray[ref] = true
	}
	out := make([]reward.KillMember, 0, len(res.Eligible))
	for _, ref := range res.Eligible {
		e := w.entityByCharRef(ref)
		if e == nil {
			return nil, fmt.Errorf("kill %s: eligible %q has no entity in zone %q",
				res.Life, ref, w.InstanceID)
		}
		if e.UserID == "" || e.CharacterID == "" {
			return nil, fmt.Errorf("kill %s: eligible %q has no legacy identity (user=%q character=%q)",
				res.Life, ref, e.UserID, e.CharacterID)
		}
		out = append(out, reward.KillMember{
			CharRef:     ref,
			UserID:      e.UserID,
			CharacterID: e.CharacterID,
			XP:          int64(res.XP[ref]),
			Gold:        int64(res.Gold[ref]),
			Gray:        gray[ref],
		})
	}
	return out, nil
}

// entityByCharRef resolves a global character key to this zone's player
// entity (linear over the roster — the party/kill path is not hot).
func (w *World) entityByCharRef(ref string) *Entity {
	if ref == "" {
		return nil
	}
	for _, id := range w.order {
		e := w.entities[id]
		if e.CharRef == ref {
			return e
		}
	}
	return nil
}

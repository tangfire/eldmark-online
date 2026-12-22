package game

import (
	"fmt"
	"io"
	"log/slog"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/reward"
)

// InstallKillRewardSink wires the production NPC-kill settlement (main.go,
// M6-3C §F): exactly ONE entry — the original single-killer path
// (partyRewards false, the default) or the opt-in contribution/party chain
// (-party-rewards) — never both, so nothing is ever paid twice. The settler
// posts asynchronously (never on the tick goroutine).
//
// rosters returns the authoritative party snapshots at kill time (the
// heartbeat-synced rosters of the control reporter); nil = no party data
// (the solo contributor path only).
func (w *World) InstallKillRewardSink(settler *reward.Settler, zoneID string, partyRewards bool,
	rosters func() [][]string, log *slog.Logger) {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	w.SetNPCKillSink(func(killer, victim *Entity, tick uint32) {
		xp, gold, pays := reward.ForVictim(victim.Name)
		if !partyRewards {
			// the ORIGINAL path, byte-for-byte (default = safe)
			if pays {
				settler.Submit(reward.Grant{
					GrantID:     fmt.Sprintf("kill:%s:%d:%d", zoneID, tick, victim.NetID),
					CharacterID: killer.CharacterID,
					UserID:      killer.UserID,
					XP:          int64(xp),
					Gold:        int64(gold),
				})
			}
			settler.SubmitGameplay(reward.GameplayEvent{
				EventID: fmt.Sprintf("kill:%s:%d:%d", zoneID, tick, victim.NetID),
				Type:    "kill_npc",
				Target:  victim.Name,
				Participants: []reward.EventSubject{
					{UserID: killer.UserID, CharacterID: killer.CharacterID},
				},
			})
			return
		}
		var r [][]string
		if rosters != nil {
			r = rosters()
		}
		set, err := w.KillRewardIntents(victim, tick, r, xp, gold, settler.TicketKey)
		if err != nil {
			// explicit, total abort: unknown identity or an unevaluable
			// kill — no partial payment, nothing fabricated.
			log.Error("party kill intents aborted", "err", err,
				"victim", victim.Name, "tick", tick)
			return
		}
		if pays {
			for _, g := range set.Grants {
				settler.Submit(g)
			}
		}
		settler.SubmitGameplay(set.Event)
	})
}

package game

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

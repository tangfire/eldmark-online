package game

import (
	"math"

	"github.com/tangfire/tickfire/protocol"
)

// M6-4 §G: server status effects (original scripts/server/status_system.gd).
// Each entity carries up to 8 active effects (one per status id, sorted by
// id). Applying an existing effect renews it according to its stacking rule
// (REFRESH / STACK / STRONGEST); movement statuses occupy the two movement
// slots of CombatState so slow/root change the simulated speed. Pulses fire
// exactly at anchor + k*pulse_ticks while <= until; expiry removes the
// effect on s >= until (the last pulse and expiry share the expiry tick).

const (
	CombatMaxEffectsPerEntity = 8
	CombatMaxFortify          = 0.6
	CombatMaxVulnerable       = 0.5
	CombatMaxWeaken           = 0.6
	CombatMaxHealingDown      = 1.0
	CombatMaxLifesteal        = 0.5

	StatusStackingRefresh   = 0
	StatusStackingStack     = 1
	StatusStackingStrongest = 2

	// CombatSource kinds (original combat_source.gd): attack id, ability
	// (1<<14)|id, status (2<<14)|id.
	CombatSourceAbilityBase uint32 = 1 << 14
	CombatSourceStatusBase  uint32 = 2 << 14
)

// ActiveEffect is one live status effect on an entity.
type ActiveEffect struct {
	StatusID   uint8
	SourceID   uint16
	AnchorTick uint32
	UntilTick  uint32
	Stacks     int
	Magnitude  float64
	Status     *StatusDef
}

// StatusCounters are cumulative status counters for tests/metrics.
type StatusCounters struct {
	Applied int
	Removed int
	Pulses  int
	Healed  int
}

// ApplyStatus applies statusID to target at tick with the original stacking
// rules. durationTicks <= 0 uses the status data; applications >= 1;
// magnitude > 0 overrides the status magnitude. Returns false on a dead or
// missing target or an unknown status.
func (w *World) ApplyStatus(target *Entity, statusID uint8, sourceID uint16, tick uint32,
	durationTicks, applications int, magnitude float64) bool {
	if target == nil || target.Dead {
		return false
	}
	status := StatusByID(statusID)
	if status == nil {
		return false
	}
	duration := durationTicks
	if duration <= 0 {
		duration = status.DurationTicks
	}
	if duration <= 0 {
		return false
	}
	if applications < 1 {
		applications = 1
	}
	until := tick + uint32(duration)
	strength := status.Magnitude
	if strength < 0 {
		strength = -strength
	}
	if magnitude > 0 {
		strength = math.Abs(magnitude)
	}
	idx := -1
	for i := range target.Effects {
		if target.Effects[i].StatusID == statusID {
			idx = i
			break
		}
	}
	if idx < 0 {
		if len(target.Effects) >= CombatMaxEffectsPerEntity {
			earliest := 0
			for i := 1; i < len(target.Effects); i++ {
				if target.Effects[i].UntilTick < target.Effects[earliest].UntilTick {
					earliest = i
				}
			}
			w.removeEffectAt(target, earliest)
		}
		effect := ActiveEffect{
			StatusID: statusID, SourceID: sourceID, AnchorTick: tick,
			UntilTick: until, Stacks: 1, Magnitude: strength, Status: status,
		}
		if status.Stacking == StatusStackingStack {
			maxStacks := status.MaxStacks
			if maxStacks < 1 {
				maxStacks = 1
			}
			effect.Stacks = clampInt(applications, 1, maxStacks)
		}
		// Insert sorted by status id.
		pos := len(target.Effects)
		for i := range target.Effects {
			if target.Effects[i].StatusID > statusID {
				pos = i
				break
			}
		}
		target.Effects = append(target.Effects, ActiveEffect{})
		copy(target.Effects[pos+1:], target.Effects[pos:])
		target.Effects[pos] = effect
		idx = pos
	} else {
		effect := &target.Effects[idx]
		switch status.Stacking {
		case StatusStackingStack:
			maxStacks := status.MaxStacks
			if maxStacks < 1 {
				maxStacks = 1
			}
			effect.Stacks = minInt(effect.Stacks+applications, maxStacks)
			effect.SourceID = sourceID
			if strength > effect.Magnitude {
				effect.Magnitude = strength
			}
		case StatusStackingStrongest:
			if until > effect.UntilTick {
				effect.SourceID = sourceID
			}
			if strength > effect.Magnitude {
				effect.Magnitude = strength
			}
		default:
			effect.SourceID = sourceID
			effect.Magnitude = strength
		}
		if until > effect.UntilTick {
			effect.UntilTick = until
		}
	}
	if status.IsMovement() && target.Combat != nil {
		target.Combat.ImposeMoveEffect(statusID, target.Effects[idx].UntilTick)
	}
	w.statusCounters.Applied++
	return true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (w *World) removeEffectAt(target *Entity, index int) {
	if index < 0 || index >= len(target.Effects) {
		return
	}
	effect := target.Effects[index]
	target.Effects = append(target.Effects[:index], target.Effects[index+1:]...)
	w.statusCounters.Removed++
	if effect.Status != nil && effect.Status.IsMovement() && target.Combat != nil {
		target.Combat.RemoveMoveEffect(effect.StatusID)
	}
}

// ClearStatuses removes every effect on target without events (death,
// respawn, entity removal) and empties its movement slots.
func (w *World) ClearStatuses(target *Entity) {
	if target == nil {
		return
	}
	if len(target.Effects) == 0 {
		if target.Combat != nil {
			target.Combat.ClearMoveEffects()
		}
		return
	}
	removed := len(target.Effects)
	target.Effects = nil
	if target.Combat != nil {
		target.Combat.ClearMoveEffects()
	}
	w.statusCounters.Removed += removed
}

// forgetStatusAuthor removes the effects applied by a removed entity from
// everyone else (status_system.forget_author).
func (w *World) forgetStatusAuthor(authorID uint16) {
	if authorID == 0 {
		return
	}
	for _, id := range w.order {
		if id == authorID {
			continue
		}
		target := w.entities[id]
		if target == nil || len(target.Effects) == 0 {
			continue
		}
		kept := target.Effects[:0]
		for _, effect := range target.Effects {
			if effect.SourceID == authorID {
				w.statusCounters.Removed++
				if effect.Status != nil && effect.Status.IsMovement() && target.Combat != nil {
					target.Combat.RemoveMoveEffect(effect.StatusID)
				}
				continue
			}
			kept = append(kept, effect)
		}
		target.Effects = kept
	}
}

// FindStatus returns the active effect of statusID on target (nil if none).
func FindStatus(target *Entity, statusID uint8) *ActiveEffect {
	if target == nil {
		return nil
	}
	for i := range target.Effects {
		if target.Effects[i].StatusID == statusID {
			return &target.Effects[i]
		}
	}
	return nil
}

// StatusCounters returns the cumulative status counters.
func (w *World) StatusCounters() StatusCounters { return w.statusCounters }

// StepStatuses is step 6 of the tick: exact pulses first, then expiry.
func (w *World) StepStatuses(tick uint32) {
	any := false
	for _, id := range w.order {
		if e := w.entities[id]; e != nil && len(e.Effects) > 0 {
			any = true
			break
		}
	}
	if !any {
		return
	}
	type pulse struct {
		target *Entity
		effect ActiveEffect
		status *StatusDef
	}
	var pulses []pulse
	// First walk: gather pulses of everyone (a pulse that kills midway does
	// not change the list being walked).
	for _, id := range w.order {
		target := w.entities[id]
		if target == nil || len(target.Effects) == 0 {
			continue
		}
		for _, effect := range target.Effects {
			st := effect.Status
			if st == nil || st.PulseAmount <= 0 ||
				(st.Kind != StatusKindBleed && st.Kind != StatusKindHealOverTime) {
				continue
			}
			if tick > effect.UntilTick || tick <= effect.AnchorTick || st.PulseTicks <= 0 {
				continue
			}
			if int(tick-effect.AnchorTick)%st.PulseTicks != 0 {
				continue
			}
			pulses = append(pulses, pulse{target: target, effect: effect, status: st})
		}
	}
	for _, p := range pulses {
		if p.target.Dead {
			continue
		}
		w.statusCounters.Pulses++
		amount := p.status.PulseAmount * p.effect.Stacks
		if p.status.Kind == StatusKindBleed {
			w.applyPulseDamage(p.target, p.effect.SourceID, p.status, amount, tick)
		} else {
			w.HealEntity(p.target, amount, tick)
		}
	}
	// Expiry (the last pulse and the expiry share a tick: pulse first).
	for _, id := range w.order {
		target := w.entities[id]
		if target == nil || len(target.Effects) == 0 {
			continue
		}
		if target.Dead {
			w.ClearStatuses(target)
			continue
		}
		for i := len(target.Effects) - 1; i >= 0; i-- {
			if tick >= target.Effects[i].UntilTick {
				// The movement slot already expired in this tick's simulation.
				w.removeEffectAt(target, i)
			}
		}
	}
}

func (w *World) applyPulseDamage(target *Entity, sourceID uint16, st *StatusDef, amount int, tick uint32) {
	if target == nil || target.Dead || amount <= 0 {
		return
	}
	var author *Entity
	if sourceID != 0 {
		author = w.entities[sourceID]
	}
	scale := w.statusDamageTakenScale(target)
	if author != nil {
		scale *= w.statusDamageScale(author)
	}
	armor := ArmorClassOf(st.DamageType, target.Stats.PhysicalArmor, target.Stats.ElementalArmor)
	armorRef := CombatArmorReference
	if IsElementalDamage(st.DamageType) {
		armorRef = CombatArmorReferenceElemental
	}
	resistance := 0
	if int(st.DamageType) < len(target.Stats.Resistances) {
		resistance = target.Stats.Resistances[st.DamageType]
	}
	result := ComputeDamageFull(DamageInput{
		BaseDamage: amount, DamageScale: scale, Armor: armor, ArmorRef: armorRef,
		Resistance: resistance,
	})
	floor := 0
	if target.Type == EntityDummy {
		floor = 1
	}
	healthBefore := target.Health
	applied := healthBefore - floor
	if applied < 0 {
		applied = 0
	}
	if applied > result.Damage {
		applied = result.Damage
	}
	target.Health -= result.Damage
	if target.Type == EntityDummy && target.Health < floor {
		target.Health = floor
	}
	target.LastDamagedTick = tick
	lethal := target.Type != EntityDummy && target.Health <= 0 && !target.Dead
	flags := uint8(0)
	if lethal {
		flags |= HitFlagLethal
	}
	shown := applied
	if target.Type == EntityDummy {
		shown = result.Damage
	}
	if target.DamageFrom == nil {
		target.DamageFrom = make(map[uint16]uint32)
	}
	target.DamageFrom[sourceID] += uint32(applied)
	if target.Npc != nil && author != nil {
		target.Npc.NoteDamage(sourceID, uint32(applied), horizontalDist(target.Char.Pos, author.Char.Pos))
		w.recordContributionDamage(tick, target.NetID, author.CharRef, uint32(applied))
	}
	w.emit(EventBody{
		Tick: tick, Kind: protocol.EventHit, Attacker: sourceID, Target: target.NetID,
		Amount: uint16(shown), DamageType: st.DamageType, HitFlags: flags,
		AttackID: CombatSourceStatusBase + uint32(st.ID),
	})
	if lethal {
		target.Dead = true
		target.DeathTick = tick
		respawnDelay := RespawnDelayTicks
		if target.Npc != nil {
			respawnDelay = target.Npc.Def.RespawnTicks
		}
		target.RespawnTick = tick + uint32(respawnDelay)
		target.Combat.ImposeDeath(tick)
		w.ClearStatuses(target)
		if target.Npc != nil {
			target.Npc.onDeath(tick, w)
		}
		w.deaths.Add(1)
		if target.Type == EntityNpc {
			w.npcDeaths.Add(1)
		} else if target.Type == EntityPlayer {
			w.playerDeaths.Add(1)
		}
		w.emit(EventBody{Tick: tick, Kind: protocol.EventDeath, Target: target.NetID, Killer: sourceID})
		if sourceID != 0 {
			w.emit(EventBody{Tick: tick, Kind: protocol.EventKill, Target: target.NetID, Killer: sourceID})
		}
		if author != nil {
			w.noteDefenderDeath(target, author, tick)
			if w.onNPCKill != nil && target.Npc != nil && author.Type == EntityPlayer {
				w.onNPCKill(author, target, tick)
			}
		}
	}
}

// HealEntity restores health up to the maximum, scaled by HEALING_DOWN.
// Returns the amount actually healed.
func (w *World) HealEntity(target *Entity, amount int, tick uint32) int {
	if target == nil || target.Dead || amount <= 0 {
		return 0
	}
	scale := w.statusHealingScale(target)
	if scale < 1 {
		amount = int(math.Round(float64(amount) * scale))
	}
	if amount <= 0 {
		return 0
	}
	room := target.MaxHealth - target.Health
	if room <= 0 {
		return 0
	}
	if amount > room {
		amount = room
	}
	target.Health += amount
	w.statusCounters.Healed += amount
	return amount
}

func (w *World) statusSumMagnitude(e *Entity, kind int) float64 {
	if e == nil {
		return 0
	}
	total := 0.0
	for _, effect := range e.Effects {
		if effect.Status != nil && effect.Status.Kind == kind {
			total += effect.Magnitude * float64(effect.Stacks)
		}
	}
	return total
}

// statusDamageScale is status_system.damage_scale.
func (w *World) statusDamageScale(e *Entity) float64 {
	if e == nil || len(e.Effects) == 0 {
		return 1.0
	}
	weaken := math.Min(w.statusSumMagnitude(e, StatusKindWeakened), CombatMaxWeaken)
	return (1.0 + w.statusSumMagnitude(e, 4)) * (1.0 - weaken)
}

// statusDamageTakenScale is status_system.damage_taken_scale.
func (w *World) statusDamageTakenScale(e *Entity) float64 {
	if e == nil || len(e.Effects) == 0 {
		return 1.0
	}
	vuln := math.Min(w.statusSumMagnitude(e, StatusKindVulnerable), CombatMaxVulnerable)
	fort := math.Min(w.statusSumMagnitude(e, StatusKindFortify), CombatMaxFortify)
	return (1.0 + vuln) * (1.0 - fort)
}

// statusHealingScale is status_system.healing_scale (WOUNDED = kind 9).
func (w *World) statusHealingScale(e *Entity) float64 {
	if e == nil || len(e.Effects) == 0 {
		return 1.0
	}
	return 1.0 - math.Min(w.statusSumMagnitude(e, StatusKindWounded), CombatMaxHealingDown)
}

// statusLifestealFraction is status_system.lifesteal_fraction.
func (w *World) statusLifestealFraction(e *Entity) float64 {
	if e == nil || len(e.Effects) == 0 {
		return 0
	}
	return math.Min(w.statusSumMagnitude(e, StatusKindLifesteal), CombatMaxLifesteal)
}

func (w *World) statusUnstoppable(e *Entity) bool {
	if e == nil {
		return false
	}
	for _, effect := range e.Effects {
		if effect.Status != nil && effect.Status.Kind == StatusKindUnstoppable {
			return true
		}
	}
	return false
}

// statusMitigationPenalty is status_system.mitigation_penalty.
func (w *World) statusMitigationPenalty(e *Entity) float64 {
	if e == nil || len(e.Effects) == 0 {
		return 0
	}
	return w.statusSumMagnitude(e, 5)
}

// stealLife heals attacker for its LIFESTEAL fraction of damageDealt.
func (w *World) stealLife(attacker *Entity, damageDealt int, tick uint32) int {
	if attacker == nil || damageDealt <= 0 || len(attacker.Effects) == 0 {
		return 0
	}
	fraction := w.statusLifestealFraction(attacker)
	if fraction <= 0 {
		return 0
	}
	amount := int(math.Round(float64(damageDealt) * fraction))
	if amount < 1 {
		amount = 1
	}
	return w.HealEntity(attacker, amount, tick)
}

package game

import (
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

func statusTestWorld() (*World, *Entity) {
	w := NewWorld(DefaultArena())
	p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	w.DrainEvents()
	return w, p
}

func TestStatusSlowRootRealMovementAndExpiry(t *testing.T) {
	w := NewWorld(DefaultArena())
	slow := w.SpawnPlayer("Slow", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	free := w.SpawnPlayer("Free", SideVardheim, Vec3{5, 0, 0}, 0, 0)
	w.DrainEvents()
	if !w.ApplyStatus(slow, StatusIDSlowed, free.NetID, 1, 180, 1, 0) {
		t.Fatal("slowed not applied")
	}
	eff := FindStatus(slow, StatusIDSlowed)
	if eff == nil || eff.UntilTick != 181 || eff.Stacks != 1 || eff.SourceID != free.NetID {
		t.Fatalf("slowed effect = %+v", eff)
	}
	if slow.Combat.MoveSpeedFactor() != 0.6 || slow.Combat.MoveEffectIDs[0] != StatusIDSlowed {
		t.Fatalf("slow movement slots = %v factor=%.2f", slow.Combat.MoveEffectIDs, slow.Combat.MoveSpeedFactor())
	}
	// Both walk forward for 60 ticks: the slowed one is ~60% as fast.
	for tick := uint32(1); tick <= 60; tick++ {
		in := map[uint16]Input{
			slow.NetID: {Tick: tick, MoveY: 127, Yaw: 0},
			free.NetID: {Tick: tick, MoveY: 127, Yaw: 0},
		}
		w.Step(tick, in)
	}
	slowDist := -slow.Char.Pos.Z
	freeDist := -free.Char.Pos.Z
	if slowDist <= 0 || freeDist <= 0 {
		t.Fatalf("no movement: slow=%.3f free=%.3f", slowDist, freeDist)
	}
	ratio := slowDist / freeDist
	if ratio < 0.52 || ratio > 0.68 {
		t.Fatalf("slow movement ratio = %.3f (slow %.3f free %.3f), want ~0.6", ratio, slowDist, freeDist)
	}
	// The status is still active at tick 180 and expires on tick 181 (until
	// exclusive): the slot is already empty for that tick's movement.
	for tick := uint32(61); tick <= 180; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	if FindStatus(slow, StatusIDSlowed) == nil || slow.Combat.MoveSpeedFactor() != 0.6 {
		t.Fatalf("slow expired early: %+v", FindStatus(slow, StatusIDSlowed))
	}
	w.Step(181, map[uint16]Input{})
	if FindStatus(slow, StatusIDSlowed) != nil || slow.Combat.MoveSpeedFactor() != 1.0 ||
		slow.Combat.MoveEffectIDs[0] != 0 {
		t.Fatalf("slow did not expire at 181: %+v slots=%v", FindStatus(slow, StatusIDSlowed), slow.Combat.MoveEffectIDs)
	}
	if w.StatusCounters().Removed < 1 {
		t.Fatalf("removed counter = %d", w.StatusCounters().Removed)
	}

	// Root: move_speed_scale 0 stops ground movement completely.
	w2 := NewWorld(DefaultArena())
	r := w2.SpawnPlayer("Rooted", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	if !w2.ApplyStatus(r, StatusIDRooted, 1, 1, 0, 1, 0) {
		t.Fatal("rooted not applied")
	}
	for tick := uint32(1); tick <= 30; tick++ {
		w2.Step(tick, map[uint16]Input{r.NetID: {Tick: tick, MoveY: 127, Yaw: 0}})
	}
	if math.Hypot(r.Char.Pos.X, r.Char.Pos.Z) > 0.01 {
		t.Fatalf("rooted character moved: %+v", r.Char.Pos)
	}
	out := r.Combat.Step(Input{Tick: 31, MoveY: 127}, true, 31, 0)
	if out.SpeedFactor != 0 || !out.Rooted || out.AllowJump {
		t.Fatalf("root output = %+v", out)
	}
}

func TestStatusStackingRefreshStrongestAndMaxEffects(t *testing.T) {
	w, p := statusTestWorld()
	// STACK (bleed): applications add stacks up to max_stacks 3; latest
	// source wins; the anchor stays at the first application.
	w.ApplyStatus(p, StatusIDBleed, 10, 0, 0, 2, 0)
	e := FindStatus(p, StatusIDBleed)
	if e == nil || e.Stacks != 2 || e.UntilTick != 360 || e.AnchorTick != 0 {
		t.Fatalf("bleed after 2 apps = %+v", e)
	}
	w.ApplyStatus(p, StatusIDBleed, 11, 10, 0, 2, 0)
	e = FindStatus(p, StatusIDBleed)
	if e.Stacks != 3 || e.UntilTick != 370 || e.AnchorTick != 0 || e.SourceID != 11 {
		t.Fatalf("bleed stacked = %+v", e)
	}
	w.ApplyStatus(p, StatusIDBleed, 12, 20, 0, 5, 0)
	e = FindStatus(p, StatusIDBleed)
	if e.Stacks != 3 || e.UntilTick != 380 || e.SourceID != 12 {
		t.Fatalf("bleed cap = %+v", e)
	}

	// REFRESH (lifesteal): extends end and passes the source, anchor fixed.
	w.ApplyStatus(p, StatusIDLifesteal, 20, 0, 100, 1, 0)
	w.ApplyStatus(p, StatusIDLifesteal, 21, 40, 200, 1, 0)
	e = FindStatus(p, StatusIDLifesteal)
	if e.UntilTick != 240 || e.AnchorTick != 0 || e.SourceID != 21 || e.Stacks != 1 {
		t.Fatalf("lifesteal refresh = %+v", e)
	}

	// STRONGEST (slowed): longer end wins its author; a shorter reapplication
	// keeps the existing source and the longer end.
	w.ApplyStatus(p, StatusIDSlowed, 30, 0, 100, 1, 0)
	w.ApplyStatus(p, StatusIDSlowed, 31, 50, 200, 1, 0) // until 250 > 100
	e = FindStatus(p, StatusIDSlowed)
	if e.UntilTick != 250 || e.SourceID != 31 || e.AnchorTick != 0 {
		t.Fatalf("slowed strongest longer = %+v", e)
	}
	w.ApplyStatus(p, StatusIDSlowed, 32, 60, 10, 1, 0) // until 70 < 250
	e = FindStatus(p, StatusIDSlowed)
	if e.UntilTick != 250 || e.SourceID != 31 {
		t.Fatalf("slowed strongest shorter = %+v", e)
	}

	// At most 8 effects: a new one replaces the one ending soonest.
	w2, p2 := statusTestWorld()
	for i := 0; i < CombatMaxEffectsPerEntity; i++ {
		if !w2.ApplyStatus(p2, uint8(i+1), 1, 0, (i+1)*100, 1, 0) {
			t.Fatalf("apply %d failed", i+1)
		}
	}
	if len(p2.Effects) != 8 {
		t.Fatalf("effects = %d, want 8", len(p2.Effects))
	}
	if !w2.ApplyStatus(p2, 9, 1, 0, 50, 1, 0) {
		t.Fatal("9th apply failed")
	}
	if len(p2.Effects) != 8 {
		t.Fatalf("effects after 9th = %d, want 8", len(p2.Effects))
	}
	if FindStatus(p2, 1) != nil || FindStatus(p2, 9) == nil {
		t.Fatalf("earliest-ending effect (id1) was not the one replaced: %+v", p2.Effects)
	}
	// Sorted by status id.
	for i := 1; i < len(p2.Effects); i++ {
		if p2.Effects[i-1].StatusID >= p2.Effects[i].StatusID {
			t.Fatalf("effects not sorted: %+v", p2.Effects)
		}
	}
}

func TestStatusPulsesBleedHealDeathCleanupAndForgetAuthor(t *testing.T) {
	w := NewWorld(DefaultArena())
	author := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	target := w.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -2}, math.Pi, 0)
	target.MaxHealth, target.Health = 1000, 1000
	w.DrainEvents()

	// Bleed: STACK 2 applications, pulse every 60 ticks, 15 per stack (30).
	w.ApplyStatus(target, StatusIDBleed, author.NetID, 0, 0, 2, 0)
	w.StepStatuses(59)
	if len(w.DrainEvents()) != 0 {
		t.Fatal("pulse fired before anchor + pulse_ticks")
	}
	w.StepStatuses(60)
	evs := w.DrainEvents()
	if len(evs) != 1 || evs[0].Kind != protocol.EventHit || evs[0].Attacker != author.NetID ||
		evs[0].Target != target.NetID || evs[0].Amount != 30 || evs[0].DamageType != 0 ||
		evs[0].AttackID != CombatSourceStatusBase+uint32(StatusIDBleed) || evs[0].HitFlags != 0 {
		t.Fatalf("bleed pulse 60 = %+v", evs)
	}
	if target.Health != 970 {
		t.Fatalf("health after pulse 60 = %d, want 970", target.Health)
	}
	w.StepStatuses(120)
	if target.Health != 940 {
		t.Fatalf("health after pulse 120 = %d, want 940", target.Health)
	}
	w.DrainEvents()
	// Reapply at tick 130 with the same end (360): the anchor stays at 0
	// (pulses still at 180, 240...) and the stack reaches 3.
	w.ApplyStatus(target, StatusIDBleed, author.NetID, 130, 230, 1, 0)
	w.StepStatuses(180)
	if target.Health != 895 {
		t.Fatalf("health after pulse 180 = %d, want 895 (30 + 30 + 45, anchor preserved)", target.Health)
	}
	// Six pulses (60..360), the last one shares the expiry tick 360.
	for _, tick := range []uint32{240, 300, 360} {
		w.StepStatuses(tick)
	}
	if target.Health != 760 {
		t.Fatalf("health after 6 bleed pulses = %d, want 760", target.Health)
	}
	if FindStatus(target, StatusIDBleed) != nil {
		t.Fatal("bleed did not expire at until")
	}
	if w.StatusCounters().Pulses != 6 {
		t.Fatalf("pulses = %d, want 6", w.StatusCounters().Pulses)
	}
	w.DrainEvents()

	// Bleed pulse kills: HIT with LETHAL, DEATH and KILL, effects cleared.
	w2 := NewWorld(DefaultArena())
	a2 := w2.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	t2 := w2.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -2}, math.Pi, 0)
	t2.MaxHealth, t2.Health = 100, 10
	w2.DrainEvents()
	w2.ApplyStatus(t2, StatusIDBleed, a2.NetID, 0, 0, 1, 0)
	w2.StepStatuses(60)
	evs2 := w2.DrainEvents()
	var hit, death, kill *EventBody
	for i := range evs2 {
		switch evs2[i].Kind {
		case protocol.EventHit:
			hit = &evs2[i]
		case protocol.EventDeath:
			death = &evs2[i]
		case protocol.EventKill:
			kill = &evs2[i]
		}
	}
	if hit == nil || hit.HitFlags&HitFlagLethal == 0 || hit.Amount != 10 || death == nil || kill == nil {
		t.Fatalf("lethal bleed events = %+v", evs2)
	}
	if !t2.Dead || len(t2.Effects) != 0 || t2.Combat.MoveEffectIDs[0] != 0 {
		t.Fatalf("dead target state: dead=%v effects=%+v slots=%v", t2.Dead, t2.Effects, t2.Combat.MoveEffectIDs)
	}

	// Heal over time (potion_regen: 180 ticks, pulse 30, 50 per pulse) caps
	// at MaxHealth and heals only the room available.
	w3 := NewWorld(DefaultArena())
	h := w3.SpawnPlayer("H", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	h.MaxHealth, h.Health = 100, 40
	w3.ApplyStatus(h, StatusIDPotionRegen, h.NetID, 0, 0, 1, 0)
	w3.StepStatuses(30)
	if h.Health != 90 {
		t.Fatalf("heal pulse 30: health=%d, want 90", h.Health)
	}
	w3.StepStatuses(60)
	if h.Health != 100 {
		t.Fatalf("heal pulse 60: health=%d, want 100 (capped)", h.Health)
	}
	w3.StepStatuses(180)
	if FindStatus(h, StatusIDPotionRegen) != nil {
		t.Fatal("potion_regen did not expire at 180")
	}
	if w3.StatusCounters().Healed != 60 {
		t.Fatalf("healed counter = %d, want 60", w3.StatusCounters().Healed)
	}
	// WOUNDED reduces healing received by its magnitude.
	h.MaxHealth, h.Health = 1000, 0
	w3.ApplyStatus(h, StatusIDWounded, 1, 0, 0, 1, 0)
	if got := w3.HealEntity(h, 100, 10); got != 70 || h.Health != 70 {
		t.Fatalf("wounded heal = %d health=%d, want 70/70", got, h.Health)
	}

	// Removing the author removes the effects it applied and their movement
	// slots (status_system.forget_author).
	w4 := NewWorld(DefaultArena())
	au := w4.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	tg := w4.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -2}, math.Pi, 0)
	w4.ApplyStatus(tg, StatusIDSlowed, au.NetID, 0, 0, 1, 0)
	if tg.Combat.MoveSpeedFactor() != 0.6 {
		t.Fatal("slow not active before author removal")
	}
	w4.RemoveEntity(au.NetID, protocol.DespawnLeave)
	if FindStatus(tg, StatusIDSlowed) != nil || tg.Combat.MoveSpeedFactor() != 1.0 ||
		tg.Combat.MoveEffectIDs[0] != 0 {
		t.Fatalf("forget_author left slow: effects=%+v slots=%v", tg.Effects, tg.Combat.MoveEffectIDs)
	}

	// Respawn clears the effects and movement slots too.
	w5 := NewWorld(DefaultArena())
	r := w5.SpawnPlayer("R", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	w5.ApplyStatus(r, StatusIDSlowed, 1, 0, 0, 1, 0)
	w5.ApplyStatus(r, StatusIDBleed, 1, 0, 0, 1, 0)
	r.Dead = true
	r.DeathTick = 1
	w5.respawnBody(r, r.NetID, 2)
	if len(r.Effects) != 0 || r.Combat.MoveEffectIDs[0] != 0 || r.Combat.MoveSpeedFactor() != 1.0 {
		t.Fatalf("respawn kept statuses: %+v slots=%v", r.Effects, r.Combat.MoveEffectIDs)
	}
}

func TestStatusDamageModifiersLifestealAndUnstoppable(t *testing.T) {
	hit := func(w *World, atk, tgt *Entity, tick uint32) int {
		w.DrainEvents()
		w.applyHitAt(atk, tgt, LightCombo[0], tick, atk.Char.Pos, tgt.Char.Pos, tgt.Char.Yaw)
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Target == tgt.NetID {
				return int(ev.Amount)
			}
		}
		return -1
	}
	newPair := func() (*World, *Entity, *Entity) {
		w := NewWorld(DefaultArena())
		a := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
		t := w.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -2}, math.Pi, 0)
		t.MaxHealth, t.Health = 100_000, 100_000
		w.DrainEvents()
		return w, a, t
	}
	// VULNERABLE +10% damage taken: 90 * 1.1 = 99.
	w, a, tgt := newPair()
	w.ApplyStatus(tgt, StatusIDVulnerable, a.NetID, 1, 0, 1, 0)
	if dmg := hit(w, a, tgt, 2); dmg != 99 {
		t.Fatalf("vulnerable hit = %d, want 99", dmg)
	}
	// FORTIFY -15% on top: 90 * 1.1 * 0.85 = 84.15 -> 84.
	w.ApplyStatus(tgt, StatusIDFortified, a.NetID, 3, 0, 1, 0)
	if dmg := hit(w, a, tgt, 4); dmg != 84 {
		t.Fatalf("vulnerable+fortified hit = %d, want 84", dmg)
	}
	// WEAKENED on the attacker -15%: 90 * 0.85 * 1.1 * 0.85 = 71.5275 -> 72.
	w.ApplyStatus(a, StatusIDWeakened, a.NetID, 5, 0, 1, 0)
	if dmg := hit(w, a, tgt, 6); dmg != 72 {
		t.Fatalf("weakened hit = %d, want 72", dmg)
	}
	if math.Abs(w.statusDamageScale(a)-0.85) > 1e-9 ||
		math.Abs(w.statusDamageTakenScale(tgt)-1.1*0.85) > 1e-9 {
		t.Fatalf("scales: attacker=%.4f taken=%.4f", w.statusDamageScale(a), w.statusDamageTakenScale(tgt))
	}

	// LIFESTEAL 25%: a 90 hit heals round(22.5) = 23 (attacker 50 -> 73).
	w2, a2, t2 := newPair()
	a2.MaxHealth, a2.Health = 100, 50
	w2.ApplyStatus(a2, StatusIDLifesteal, a2.NetID, 1, 0, 1, 0)
	if dmg := hit(w2, a2, t2, 2); dmg != 90 {
		t.Fatalf("lifesteal base hit = %d, want 90", dmg)
	}
	if a2.Health != 73 {
		t.Fatalf("lifesteal heal: health=%d, want 73", a2.Health)
	}

	// UNSTOPPABLE ignores stagger/knockback; control without it staggers.
	heavy := *LightCombo[0]
	heavy.StaggerTicks = 24
	heavy.KnockbackSpeed = 6
	w3, a3, t3 := newPair()
	w3.DrainEvents()
	w3.applyHitAt(a3, t3, &heavy, 2, a3.Char.Pos, t3.Char.Pos, t3.Char.Yaw)
	if t3.Combat.Action != ActionStagger {
		t.Fatalf("control stagger action = %v, want STAGGER", t3.Combat.Action)
	}
	w4, a4, t4 := newPair()
	w4.ApplyStatus(t4, StatusIDUnstoppable, 1, 1, 0, 1, 0)
	w4.DrainEvents()
	w4.applyHitAt(a4, t4, &heavy, 2, a4.Char.Pos, t4.Char.Pos, t4.Char.Yaw)
	if t4.Combat.Action == ActionStagger || t4.Health != 100_000-90 {
		t.Fatalf("unstoppable target: action=%v health=%d", t4.Combat.Action, t4.Health)
	}
}

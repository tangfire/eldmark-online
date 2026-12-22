package game

import (
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

func TestBowSlowingShotRealInputSlowMovementExpiryAndCooldown(t *testing.T) {
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	target := w.SpawnPlayer("Target", SideSolmarch, Vec3{0, 0, -6}, math.Pi, 0)
	target.MaxHealth, target.Health = 1000, 1000
	w.DrainEvents()
	aimYaw, aimPitch := aimAt(shooter.Char.Pos, Vec3{0, 0.9, -6})

	var spawns, hits []EventBody
	hitTick := uint32(0)
	casts := []uint32{}
	for tick := uint32(1); tick <= 770; tick++ {
		in := map[uint16]Input{}
		btn := uint16(0)
		if tick == 1 || tick == 110 || tick == 742 {
			btn = btnAbility2 // slot 1 = bow_slowing_shot
		}
		in[shooter.NetID] = Input{Tick: tick, Buttons: btn, Yaw: aimYaw, Pitch: aimPitch}
		if tick >= 31 && tick <= 60 {
			// The slowed target runs left (-X) once the arrow has landed.
			in[target.NetID] = Input{Tick: tick, MoveX: 127, Yaw: quantizeYaw(math.Pi)}
		}
		w.Step(tick, in)
		if shooter.Combat.Action == ActionAbility && shooter.Combat.ActionTick == tick && btn == btnAbility2 {
			casts = append(casts, tick)
		}
		for _, ev := range w.DrainEvents() {
			switch {
			case ev.Kind == protocol.EventSpawn && ev.Name == ProjectileEventName:
				spawns = append(spawns, ev)
			case ev.Kind == protocol.EventHit && ev.Attacker == shooter.NetID && ev.Target == target.NetID:
				hits = append(hits, ev)
				if hitTick == 0 {
					hitTick = tick
				}
			}
		}
		if tick == 59 {
			if FindStatus(target, StatusIDSlowed) == nil {
				t.Fatal("target lost slowed before the hit")
			}
		}
	}
	if len(spawns) < 1 || len(hits) < 1 {
		t.Fatalf("spawns=%d hits=%d", len(spawns), len(hits))
	}
	if spawns[0].Tick != 22 {
		t.Fatalf("first slowing shot spawn tick = %d, want commit tick 22", spawns[0].Tick)
	}
	h := hits[0]
	if h.AttackID != 16386 || h.Amount != 60 || h.DamageType != 1 || h.HitFlags != 0 {
		t.Fatalf("slowing shot hit = %+v", h)
	}
	if target.Health != 1000-60 {
		t.Fatalf("target health = %d, want 940", target.Health)
	}
	// The slowed effect was applied on impact with the arrow's author as
	// source and stayed active until hitTick + 180; by tick 770 it expired.
	if FindStatus(target, StatusIDSlowed) != nil || target.Combat.MoveSpeedFactor() != 1.0 {
		t.Fatalf("slowed did not expire by tick 770: %+v factor=%.2f",
			FindStatus(target, StatusIDSlowed), target.Combat.MoveSpeedFactor())
	}
	// Cooldown: the second press at tick 110 was refused; tick 742
	// (commit 22 + 720) started the next cast.
	if len(casts) != 2 || casts[0] != 1 || casts[1] != 742 {
		t.Fatalf("casts = %v, want [1 742] (110 refused inside cooldown)", casts)
	}
	if len(spawns) != 2 || spawns[1].Tick != 742+21 {
		t.Fatalf("second cast spawns = %+v, want second spawn at 763", spawns)
	}
	t.Logf("bow_slowing_shot: hitTick=%d amount=%d casts=%v spawns=%d/%d",
		hitTick, h.Amount, casts, spawns[0].Tick, spawns[1].Tick)

	// --- Actual movement speed under the real slow: compare a target slowed
	// through the real shot with a control target moving for the same 30
	// ticks. Also check the exact expiry boundary (present at until-1,
	// removed at until).
	w2 := NewWorld(DefaultArena())
	sh := w2.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	sh.Combat.SetWeapon(BowWeapon())
	tg := w2.SpawnPlayer("Target", SideSolmarch, Vec3{0, 0, -6}, math.Pi, 0)
	tg.MaxHealth, tg.Health = 1000, 1000
	w2.DrainEvents()
	var tgHit uint32
	for tick := uint32(1); tick <= 200 && tgHit == 0; tick++ {
		in := map[uint16]Input{}
		btn := uint16(0)
		if tick == 1 {
			btn = btnAbility2
		}
		in[sh.NetID] = Input{Tick: tick, Buttons: btn, Yaw: aimYaw, Pitch: aimPitch}
		w2.Step(tick, in)
		for _, ev := range w2.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Target == tg.NetID && ev.Attacker == sh.NetID {
				tgHit = tick
			}
		}
	}
	if tgHit == 0 {
		t.Fatal("slowing shot never hit")
	}
	until := tgHit + 180
	// Move both targets for 40 ticks starting right after the hit.
	wctl := NewWorld(DefaultArena())
	ctl := wctl.SpawnPlayer("Control", SideSolmarch, Vec3{0, 0, -6}, math.Pi, 0)
	startSlow := tg.Char.Pos
	startCtl := ctl.Char.Pos
	for i := uint32(1); i <= 40; i++ {
		tick := tgHit + i
		in := map[uint16]Input{tg.NetID: {Tick: tick, MoveX: 127, Yaw: quantizeYaw(math.Pi)}}
		w2.Step(tick, in)
		wctl.Step(i, map[uint16]Input{ctl.NetID: {Tick: i, MoveX: 127, Yaw: quantizeYaw(math.Pi)}})
	}
	slowDist := tg.Char.Pos.Sub(startSlow).Length()
	ctlDist := ctl.Char.Pos.Sub(startCtl).Length()
	if slowDist <= 0 || ctlDist <= 0 {
		t.Fatalf("no movement: slow=%.3f control=%.3f", slowDist, ctlDist)
	}
	ratio := slowDist / ctlDist
	if ratio < 0.52 || ratio > 0.68 {
		t.Fatalf("real slow movement ratio = %.3f (slow %.3f control %.3f), want ~0.6", ratio, slowDist, ctlDist)
	}
	// Step to until-1 and until: the move slot ends on until.
	for tick := tgHit + 41; tick < until; tick++ {
		w2.Step(tick, map[uint16]Input{})
	}
	if FindStatus(tg, StatusIDSlowed) == nil {
		t.Fatalf("slowed absent before until=%d", until)
	}
	w2.Step(until, map[uint16]Input{})
	if FindStatus(tg, StatusIDSlowed) != nil || tg.Combat.MoveSpeedFactor() != 1.0 ||
		tg.Combat.MoveEffectIDs[0] != 0 {
		t.Fatalf("slowed not removed at until=%d: %+v slots=%v",
			until, FindStatus(tg, StatusIDSlowed), tg.Combat.MoveEffectIDs)
	}
	t.Logf("real slow ratio=%.3f (slow %.2f m vs control %.2f m) expiry=%d", ratio, slowDist, ctlDist, until)
}

func TestShieldBashUnblockableStunMultiTargetAndCooldown(t *testing.T) {
	w := NewWorld(DefaultArena())
	p := w.SpawnPlayer("Bash", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	e1 := w.SpawnPlayer("E1", SideSolmarch, Vec3{1.0, 0, -1.6}, math.Pi, 0)
	e2 := w.SpawnPlayer("E2", SideSolmarch, Vec3{-1.0, 0, -1.6}, math.Pi, 0)
	e3 := w.SpawnPlayer("Behind", SideSolmarch, Vec3{0, 0, 2.0}, math.Pi, 0)
	for _, e := range []*Entity{e1, e2, e3} {
		e.MaxHealth, e.Health = 1000, 1000
	}
	w.DrainEvents()
	var hits []EventBody
	hitTick := uint32(0)
	casts := []uint32{}
	for tick := uint32(1); tick <= 745; tick++ {
		in := map[uint16]Input{}
		btn := uint16(0)
		if tick == 1 || tick == 100 || tick == 739 {
			btn = btnAbility1 // slot 0 = shield_bash
		}
		in[p.NetID] = Input{Tick: tick, Buttons: btn, Yaw: 0}
		// E1 holds its shield facing the attacker; the bash is unblockable.
		if tick < 60 {
			in[e1.NetID] = Input{Tick: tick, Buttons: btnBlock, Yaw: quantizeYaw(math.Pi)}
		}
		w.Step(tick, in)
		if p.Combat.Action == ActionAbility && p.Combat.ActionTick == tick && btn == btnAbility1 {
			casts = append(casts, tick)
		}
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == p.NetID {
				hits = append(hits, ev)
				if hitTick == 0 {
					hitTick = tick
				}
			}
		}
		if hitTick != 0 && tick == hitTick {
			if e1.Combat.Action != ActionStun || e2.Combat.Action != ActionStun {
				t.Fatalf("stun not imposed: E1=%v E2=%v", e1.Combat.Action, e2.Combat.Action)
			}
			if e1.Combat.CCUntilTick != hitTick+48 || e2.Combat.CCUntilTick != hitTick+48 {
				t.Fatalf("stun until: E1=%d E2=%d, want %d", e1.Combat.CCUntilTick, e2.Combat.CCUntilTick, hitTick+48)
			}
		}
		if hitTick != 0 && tick == hitTick+47 {
			if e1.Combat.Action != ActionStun {
				t.Fatalf("stun ended early at %d: %v", tick, e1.Combat.Action)
			}
		}
		if hitTick != 0 && tick == hitTick+48 {
			if e1.Combat.Action == ActionStun || e2.Combat.Action == ActionStun {
				t.Fatalf("stun did not end at %d: E1=%v E2=%v", tick, e1.Combat.Action, e2.Combat.Action)
			}
		}
	}
	if len(hits) != 2 {
		t.Fatalf("shield_bash hits = %d, want 2 (E1+E2, not behind): %+v", len(hits), hits)
	}
	for _, h := range hits {
		if h.AttackID != 16390 || h.Amount != 60 || h.DamageType != 2 || h.HitFlags&HitFlagBlocked != 0 {
			t.Fatalf("shield_bash hit = %+v, want 60 blunt unblockable attack 16390", h)
		}
	}
	if e1.Health != 940 || e2.Health != 940 || e3.Health != 1000 {
		t.Fatalf("multi-target health: E1=%d E2=%d E3=%d, want 940/940/1000", e1.Health, e2.Health, e3.Health)
	}
	// Cooldown: commit tick = 1+18 = 19, ready = 19+720 = 739.
	if len(casts) != 2 || casts[0] != 1 || casts[1] != 739 {
		t.Fatalf("casts = %v, want [1 739] (tick 100 refused)", casts)
	}
	t.Logf("shield_bash: hitTick=%d hits=%d stunUntil=%d casts=%v", hitTick, len(hits), hitTick+48, casts)
}

func TestPotionHealthRealHealAndInterruptBeforeCommit(t *testing.T) {
	// Potion of health: 36-tick cast, consumes one charge at commit, applies
	// potion_regen (6 pulses of 50 every 30 ticks over 180 ticks).
	w := NewWorld(DefaultArena())
	p := w.SpawnPlayer("Drinker", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	p.MaxHealth, p.Health = 100, 40
	p.Combat.setCharges(0, 1)
	w.DrainEvents()
	for tick := uint32(1); tick <= 230; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[p.NetID] = Input{Tick: tick, Buttons: btnConsum1}
		}
		w.Step(tick, in)
		switch tick {
		case 36:
			if p.Health != 40 || p.Combat.chargesOf(0) != 1 || FindStatus(p, StatusIDPotionRegen) != nil {
				t.Fatalf("before commit tick36: health=%d charges=%d effects=%+v",
					p.Health, p.Combat.chargesOf(0), p.Effects)
			}
		case 37:
			if p.Combat.chargesOf(0) != 0 || p.Combat.ConsumableReadyTick != 37+1200 {
				t.Fatalf("commit tick37: charges=%d ready=%d", p.Combat.chargesOf(0), p.Combat.ConsumableReadyTick)
			}
			eff := FindStatus(p, StatusIDPotionRegen)
			if eff == nil || eff.SourceID != p.NetID || eff.AnchorTick != 37 || eff.UntilTick != 37+180 {
				t.Fatalf("potion_regen at commit = %+v", eff)
			}
		case 66:
			if p.Health != 40 {
				t.Fatalf("healed before first pulse (67): health=%d", p.Health)
			}
		case 67:
			if p.Health != 90 {
				t.Fatalf("first pulse health = %d, want 90", p.Health)
			}
		case 97:
			if p.Health != 100 {
				t.Fatalf("second pulse health = %d, want 100 (cap)", p.Health)
			}
		case 217:
			if FindStatus(p, StatusIDPotionRegen) != nil {
				t.Fatal("potion_regen did not expire at 37+180=217")
			}
		}
	}
	if p.Health != 100 || w.StatusCounters().Healed != 60 || w.StatusCounters().Pulses != 6 {
		t.Fatalf("potion result: health=%d healed=%d pulses=%d", p.Health, w.StatusCounters().Healed, w.StatusCounters().Pulses)
	}

	// A hit during the cast phase interrupts drinking: damage lands with
	// HitFlagInterrupted, the action returns to NONE, no charge is spent, no
	// potion_regen is applied and the slot rearms after AbilityRearmTicks.
	w2 := NewWorld(DefaultArena())
	d := w2.SpawnPlayer("Drinker", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	e := w2.SpawnPlayer("Attacker", SideSolmarch, Vec3{0, 0, -1.5}, 0, 0)
	d.MaxHealth, d.Health = 1000, 400
	d.Combat.setCharges(0, 1)
	w2.DrainEvents()
	var interruptedSeen bool
	for tick := uint32(1); tick <= 70; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[d.NetID] = Input{Tick: tick, Buttons: btnConsum1}
		}
		w2.Step(tick, in)
		if tick == 20 {
			if d.Combat.Action != ActionAbility || d.Combat.Ability != abilityPotionHealth {
				t.Fatalf("not casting before interrupt: action=%v ability=%v", d.Combat.Action, d.Combat.Ability)
			}
			w2.DrainEvents()
			w2.applyHitAt(e, d, LightCombo[0], tick, e.Char.Pos, d.Char.Pos, d.Char.Yaw)
			for _, ev := range w2.DrainEvents() {
				if ev.Kind == protocol.EventHit && ev.Target == d.NetID {
					if ev.Amount != 90 || ev.HitFlags&HitFlagInterrupted == 0 {
						t.Fatalf("interrupting hit = %+v, want 90 INTERRUPTED", ev)
					}
					interruptedSeen = true
				}
			}
		}
	}
	if !interruptedSeen {
		t.Fatal("no interrupting hit observed")
	}
	if d.Health != 310 || d.Combat.Action != ActionNone || d.Combat.Ability != nil ||
		d.Combat.chargesOf(0) != 1 || FindStatus(d, StatusIDPotionRegen) != nil {
		// Recompute health: the drinking target may have been hit only once.
		t.Fatalf("interrupted state: health=%d action=%v ability=%v charges=%d effects=%+v",
			d.Health, d.Combat.Action, d.Combat.Ability, d.Combat.chargesOf(0), d.Effects)
	}
	if d.Combat.ConsumableReadyTick != 20+AbilityRearmTicks {
		t.Fatalf("rearm ready tick = %d, want %d", d.Combat.ConsumableReadyTick, 20+AbilityRearmTicks)
	}
	t.Logf("potion: first heal 60, interrupt at tick20 (charge kept, ready=%d)", d.Combat.ConsumableReadyTick)
	_ = e
}

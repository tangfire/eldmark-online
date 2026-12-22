package game

import (
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// M6-3C §D: the two captains (Ford Captain neutral / Garrison Captain per
// realm) with the npc_captain weapon: the light sweep (110 slash, 170° cone)
// and, every special_every = 3 attacks, the unblockable crush (300 blunt,
// 120° cone, 60-tick windup, charge 21..30 ticks).

func bossDef(base NpcDefinition, gap int) NpcDefinition {
	def := base
	def.FirstAttackMinTicks, def.FirstAttackMaxTicks = 6, 6
	def.ReactionMinTicks, def.ReactionMaxTicks = 1, 1
	def.AttackGapMinTicks, def.AttackGapMaxTicks = gap, gap
	// The captains roll nothing: every non-special attack is the sweep.
	def.BlockChance, def.HeavyChance = 0, 0
	return def
}

func stepUntilHits(t *testing.T, w *World, npc *Entity, maxTick uint32, want int, observe func(uint32)) []hitRec {
	t.Helper()
	var hits []hitRec
	for tick := uint32(1); tick <= maxTick; tick++ {
		w.Step(tick, map[uint16]Input{})
		if observe != nil {
			observe(tick)
		}
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID {
				hits = append(hits, hitRec{tick, ev})
			}
		}
		if want > 0 && len(hits) >= want {
			return hits
		}
	}
	return hits
}

// TestCaptainAttackSequenceEveryThirdCrush: at least six consecutive attack
// choices of the Ford Captain alternate sweep, sweep, crush (every third
// attack, counted when the attack starts), with the real damage and the
// charge/windup phases on the shared action machine.
func TestCaptainAttackSequenceEveryThirdCrush(t *testing.T) {
	w := NewWorld(DefaultArena())
	def := bossDef(FordCaptain(), 30)
	npc := w.SpawnNpc("Ford Captain", def, Vec3{0, 0, 0}, 0, 0)
	p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -2.5}, yawToward(Vec3{0, 0, -2.5}, Vec3{}), 0)
	p.MaxHealth, p.Health = 1_000_000, 1_000_000
	w.DrainEvents()

	var hits []hitRec
	sawCrushCharge, sawCrushWindup := false, false
	crushWindupTicks := 0
	observe := func(tick uint32) {
		if npc.Combat.Action == ActionCharge && npc.Combat.Attack == attackNpcCaptainCrush {
			sawCrushCharge = true
		}
		if npc.Combat.Action == ActionHeavy && npc.Combat.Attack == attackNpcCaptainCrush {
			if npc.Combat.PhaseAt(tick) == PhaseWindup {
				sawCrushWindup = true
				crushWindupTicks++
			}
		}
	}
	for tick := uint32(1); tick <= 4000 && len(hits) < 7; tick++ {
		w.Step(tick, map[uint16]Input{})
		observe(tick)
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID {
				hits = append(hits, hitRec{tick, ev})
			}
		}
	}
	if len(hits) < 6 {
		t.Fatalf("only %d attacks landed in 4000 ticks, want at least 6: %+v", len(hits), hits)
	}
	want := []uint16{
		AttackIDNpcCaptainSweep, AttackIDNpcCaptainSweep, AttackIDNpcCaptainCrush,
		AttackIDNpcCaptainSweep, AttackIDNpcCaptainSweep, AttackIDNpcCaptainCrush,
		AttackIDNpcCaptainSweep,
	}
	for i := 0; i < len(want) && i < len(hits); i++ {
		if uint16(hits[i].ev.AttackID) != want[i] {
			t.Fatalf("attack %d = %d (attackID), want %d; sequence=%v", i, hits[i].ev.AttackID, want[i], hitAttackIDs(hits))
		}
		switch hits[i].ev.AttackID {
		case uint32(AttackIDNpcCaptainSweep):
			if hits[i].ev.Amount != 110 || hits[i].ev.DamageType != 0 {
				t.Fatalf("sweep hit %d = %+v, want 110 slash", i, hits[i].ev)
			}
		case uint32(AttackIDNpcCaptainCrush):
			if hits[i].ev.Amount != 300 || hits[i].ev.DamageType != 2 {
				t.Fatalf("crush hit %d = %+v, want 300 blunt", i, hits[i].ev)
			}
		}
	}
	if !sawCrushCharge || !sawCrushWindup {
		t.Fatalf("crush phases: charge=%v heavy windup=%v", sawCrushCharge, sawCrushWindup)
	}
	// The 60-tick windup (1 s) is the telegraph the action byte carries to
	// the client (HEAVY phase windup); two crushes were observed.
	if crushWindupTicks < 2*attackNpcCaptainCrush.WindupTicks-20 {
		t.Fatalf("crush windup ticks observed = %d, want about 2 x %d", crushWindupTicks, attackNpcCaptainCrush.WindupTicks)
	}
	if npc.Npc.attacksDone != len(hits) {
		t.Fatalf("attacksDone = %d, want %d (one increment per started attack)", npc.Npc.attacksDone, len(hits))
	}
	t.Logf("captain sequence: attacks=%v attacksDone=%d crushWindupTicks=%d",
		hitAttackIDs(hits), npc.Npc.attacksDone, crushWindupTicks)
}

func hitAttackIDs(hits []hitRec) []uint32 {
	out := make([]uint32, len(hits))
	for i, h := range hits {
		out[i] = h.ev.AttackID
	}
	return out
}

// TestCaptainSweepAndCrushMultiTarget: one swing settles every hostile body
// inside its sector exactly once (sweep 170°, crush 120°), skipping bodies
// behind, out of range, behind a wall or on another floor.
func TestCaptainSweepAndCrushMultiTarget(t *testing.T) {
	for _, tc := range []struct {
		name      string
		attacksIn uint16 // attacksDone before engaging
		wantID    uint16
		wantAmt   int
		targets   []Vec3
	}{
		{
			name: "sweep two of two", attacksIn: 0, wantID: AttackIDNpcCaptainSweep, wantAmt: 110,
			targets: []Vec3{{0, 0, -2.5}, {0.6, 0, -2.8}},
		},
		{
			name: "crush two of two", attacksIn: 2, wantID: AttackIDNpcCaptainCrush, wantAmt: 300,
			targets: []Vec3{{0, 0, -3.0}, {1.2, 0, -3.2}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := NewWorld(DefaultArena())
			def := bossDef(FordCaptain(), 2000)
			npc := w.SpawnNpc("Ford Captain", def, Vec3{0, 0, 0}, 0, 0)
			npc.Npc.attacksDone = int(tc.attacksIn)
			var in []*Entity
			for i, pos := range tc.targets {
				e := w.SpawnPlayer("in"+string(rune('A'+i)), SideVardheim, pos, yawToward(pos, Vec3{}), 0)
				e.MaxHealth, e.Health = 10_000, 10_000
				in = append(in, e)
			}
			behind := w.SpawnPlayer("Behind", SideVardheim, Vec3{0, 0, 3.0}, yawToward(Vec3{0, 0, 3.0}, Vec3{}), 0)
			far := w.SpawnPlayer("Far", SideVardheim, Vec3{4.2, 0, 0}, yawToward(Vec3{4.2, 0, 0}, Vec3{}), 0)
			behind.MaxHealth, behind.Health = 10_000, 10_000
			far.MaxHealth, far.Health = 10_000, 10_000
			w.DrainEvents()
			hits := stepUntilHits(t, w, npc, 400, 0, nil)
			stepCollect(w, 401, 401, nil)
			if len(hits) != len(tc.targets) {
				t.Fatalf("hits = %d, want %d: %+v", len(hits), len(tc.targets), hits)
			}
			seen := map[uint16]int{}
			for _, h := range hits {
				seen[h.ev.Target]++
				if uint16(h.ev.AttackID) != tc.wantID || h.ev.Amount != uint16(tc.wantAmt) {
					t.Fatalf("hit = %+v, want attackID %d amount %d", h.ev, tc.wantID, tc.wantAmt)
				}
			}
			for _, e := range in {
				if seen[e.NetID] != 1 {
					t.Fatalf("target %s settled %d times, want exactly 1", e.Name, seen[e.NetID])
				}
				if e.Health != 10_000-tc.wantAmt {
					t.Fatalf("target %s health = %d, want %d", e.Name, e.Health, 10_000-tc.wantAmt)
				}
			}
			if seen[behind.NetID] != 0 || seen[far.NetID] != 0 {
				t.Fatalf("out-of-sector target hit: behind=%d far=%d", seen[behind.NetID], seen[far.NetID])
			}
		})
	}
}

// TestCaptainFiltersWallAndCrossFloor: the same active sweep/crush window
// against a target behind a wall or on another floor hits nobody.
func TestCaptainFiltersWallAndCrossFloor(t *testing.T) {
	for _, atk := range []*AttackDef{attackNpcCaptainSweep, attackNpcCaptainCrush} {
		t.Run(atk.Name, func(t *testing.T) {
			start := func(w *World) (*Entity, *Entity) {
				npc := w.SpawnNpc("Ford Captain", FordCaptain(), Vec3{0, 0, 0}, 0, 0)
				npc.Side = SideVardheim
				target := w.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -2}, yawToward(Vec3{0, 0, -2}, Vec3{}), 0)
				target.MaxHealth, target.Health = 10_000, 10_000
				return npc, target
			}
			swing := func(npc *Entity, tick uint32) {
				if atk.Heavy {
					npc.Combat.Action = ActionHeavy
					npc.Combat.ChargeTicks = 22
				} else {
					npc.Combat.Action = ActionLight
					npc.Combat.ChargeTicks = 0
				}
				npc.Combat.Attack = atk
				npc.Combat.ActionTick = tick - uint32(atk.ActiveFrom())
				npc.Combat.AttackID = uint32(atk.ID)
				npc.Combat.HitTargets = map[uint16]bool{}
			}
			const tick = uint32(100)
			// Open floor: hits.
			w := NewWorld(DefaultArena())
			npc, target := start(w)
			swing(npc, tick)
			w.DrainEvents()
			w.resolveHits(tick)
			if target.Health == 10_000 || w.HitsResolved() != 1 {
				t.Fatalf("open hit missing: health=%d resolved=%d", target.Health, w.HitsResolved())
			}
			// Wall between them: no hit.
			w2 := NewWorld(Arena{FloorY: 0, Geometry: wallGeometry(Vec3{0, 2, -1}, Vec3{2, 2, 0.2})})
			npc2, target2 := start(w2)
			swing(npc2, tick)
			w2.DrainEvents()
			w2.resolveHits(tick)
			if target2.Health != 10_000 || w2.HitsResolved() != 0 {
				t.Fatalf("hit through the wall: health=%d resolved=%d", target2.Health, w2.HitsResolved())
			}
			// Target on another floor: no hit.
			w3 := NewWorld(DefaultArena())
			npc3, target3 := start(w3)
			target3.Char.Pos = Vec3{0, 3.35, -2}
			swing(npc3, tick)
			w3.DrainEvents()
			w3.resolveHits(tick)
			if target3.Health != 10_000 || w3.HitsResolved() != 0 {
				t.Fatalf("hit across floors: health=%d resolved=%d", target3.Health, w3.HitsResolved())
			}
		})
	}
}

// TestCaptainAttackInterruptedStillCountsAndLeavesArea: the attack count
// advances when the attack starts (an interrupted attack still counts, so
// the next one is the special); a target that leaves the area during the
// crush windup takes nothing.
func TestCaptainAttackInterruptedStillCountsAndLeavesArea(t *testing.T) {
	t.Run("interrupted attack counts", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		def := bossDef(FordCaptain(), 400)
		npc := w.SpawnNpc("Ford Captain", def, Vec3{0, 0, 0}, 0, 0)
		p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -2.5}, yawToward(Vec3{0, 0, -2.5}, Vec3{}), 0)
		p.MaxHealth, p.Health = 1_000_000, 1_000_000
		w.DrainEvents()
		var hits []hitRec
		var firstActionTick uint32
		for tick := uint32(1); tick <= 200; tick++ {
			w.Step(tick, map[uint16]Input{})
			for _, ev := range w.DrainEvents() {
				if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID {
					hits = append(hits, hitRec{tick, ev})
				}
			}
			if npc.Combat.Action == ActionLight && firstActionTick == 0 {
				firstActionTick = npc.Combat.ActionTick
			}
			if len(hits) >= 1 {
				break
			}
		}
		if len(hits) != 1 || hits[0].ev.AttackID != uint32(AttackIDNpcCaptainSweep) {
			t.Fatalf("first attack = %+v, want one sweep", hits)
		}
		if npc.Npc.attacksDone != 1 {
			t.Fatalf("attacksDone after first attack = %d, want 1", npc.Npc.attacksDone)
		}
		// Wait for the second attack to start, then stagger the captain in
		// its windup: the attack is cancelled, but it was already counted.
		var secondStart uint32
		for tick := uint32(201); tick <= 1200 && secondStart == 0; tick++ {
			w.Step(tick, map[uint16]Input{})
			w.DrainEvents()
			if npc.Combat.IsAttackAction() && npc.Combat.ActionTick != firstActionTick {
				secondStart = tick
			}
		}
		if secondStart == 0 {
			t.Fatal("second attack never started")
		}
		if npc.Npc.attacksDone != 2 {
			t.Fatalf("attacksDone at second attack start = %d, want 2", npc.Npc.attacksDone)
		}
		// Parry-style / hit stagger interrupts it (ImposeStagger).
		npc.Combat.ImposeStagger(secondStart+1, secondStart+1+18, Vec3{})
		if npc.Combat.Action != ActionStagger {
			t.Fatalf("stagger did not interrupt the attack: %v", npc.Combat.Action)
		}
		// No hit from the interrupted attack; the next attack is the crush
		// because (attacksDone+1) % 3 == 0 with attacksDone == 2.
		more := stepUntilHits(t, w, npc, 2400, 1, nil)
		if len(more) != 1 || more[0].ev.AttackID != uint32(AttackIDNpcCaptainCrush) {
			t.Fatalf("after interrupted attack: %+v, want the crush (attackID %d)", more, AttackIDNpcCaptainCrush)
		}
		if npc.Npc.attacksDone != 3 {
			t.Fatalf("attacksDone after crush = %d, want 3", npc.Npc.attacksDone)
		}
	})
	t.Run("target leaves the crush area", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		def := bossDef(FordCaptain(), 400)
		npc := w.SpawnNpc("Ford Captain", def, Vec3{0, 0, 0}, 0, 0)
		npc.Npc.attacksDone = 2 // the first attack is the crush
		p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -2.5}, yawToward(Vec3{0, 0, -2.5}, Vec3{}), 0)
		p.MaxHealth, p.Health = 1_000_000, 1_000_000
		w.DrainEvents()
		var heavyAt uint32
		for tick := uint32(1); tick <= 200 && heavyAt == 0; tick++ {
			w.Step(tick, map[uint16]Input{})
			w.DrainEvents()
			if npc.Combat.Action == ActionHeavy && npc.Combat.Attack == attackNpcCaptainCrush {
				heavyAt = tick
			}
		}
		if heavyAt == 0 {
			t.Fatal("crush never launched")
		}
		// Walk the target out of the sector before the active window opens
		// (windup 60 ticks).
		for tick := heavyAt + 1; tick <= heavyAt+601; tick++ {
			w.Step(tick, map[uint16]Input{})
			if tick == heavyAt+uint32(attackNpcCaptainCrush.WindupTicks)-1 {
				p.Char.Pos = Vec3{0, 0, -12}
			}
			for _, ev := range w.DrainEvents() {
				if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID {
					t.Fatalf("crush hit a target that left the area: %+v at tick %d", ev, tick)
				}
			}
		}
		if p.Health != 1_000_000 {
			t.Fatalf("target took damage after leaving: %d", p.Health)
		}
	})
	t.Run("target dies during the crush windup", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		def := bossDef(FordCaptain(), 400)
		npc := w.SpawnNpc("Ford Captain", def, Vec3{0, 0, 0}, 0, 0)
		npc.Npc.attacksDone = 2
		p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -2.5}, yawToward(Vec3{0, 0, -2.5}, Vec3{}), 0)
		p.MaxHealth, p.Health = 1_000_000, 1_000_000
		killer := w.SpawnPlayer("K", SideSolmarch, Vec3{40, 0, 0}, 0, 0)
		w.DrainEvents()
		var heavyAt uint32
		for tick := uint32(1); tick <= 200 && heavyAt == 0; tick++ {
			w.Step(tick, map[uint16]Input{})
			w.DrainEvents()
			if npc.Combat.Action == ActionHeavy && npc.Combat.Attack == attackNpcCaptainCrush {
				heavyAt = tick
			}
		}
		if heavyAt == 0 {
			t.Fatal("crush never launched")
		}
		// Kill the target mid-windup.
		p.Health = 1
		w.applyHit(killer, p, LightCombo[0], heavyAt+1)
		w.DrainEvents()
		if !p.Dead {
			t.Fatal("target did not die")
		}
		// Before the player's 300-tick respawn: the crush window passes over
		// the corpse without a HIT and the captain leaves combat.
		for tick := heavyAt + 2; tick <= heavyAt+250; tick++ {
			w.Step(tick, map[uint16]Input{})
			for _, ev := range w.DrainEvents() {
				if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID && ev.Target == p.NetID {
					t.Fatalf("crush hit the dead target at tick %d: %+v", tick, ev)
				}
			}
		}
		// With no other target it leaves combat (home within PostRadius).
		if npc.Npc.State == NpcCombat {
			t.Fatalf("captain kept fighting a dead target: state=%v", npc.Npc.State)
		}
	})
}

// TestCaptainUnblockableCrushVsBlock and the realm captain's faction rules.
func TestCaptainUnblockableCrushVsBlockAndFaction(t *testing.T) {
	t.Run("sweep blocked, crush not", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0) // faces -Z
		cap := w.SpawnNpc("Ford Captain", FordCaptain(), Vec3{0, 0, -2}, math.Pi, 0)
		cap.Side = SideNeutral
		p.Combat.Action = ActionBlock
		p.Combat.ActionTick = 50
		p.Combat.Stamina = CombatStaminaMax
		w.DrainEvents()
		const tick = uint32(100)
		// Sweep from the front: blocked, 0 damage, 110 stamina.
		w.applyHitAt(cap, p, attackNpcCaptainSweep, tick, cap.Char.Pos, p.Char.Pos, p.Char.Yaw)
		evs := w.DrainEvents()
		if p.Health != 100 || p.Combat.Stamina != 1000-110 || len(evs) != 1 || evs[0].HitFlags != HitFlagBlocked {
			t.Fatalf("sweep vs block: health=%d stamina=%d evs=%+v", p.Health, p.Combat.Stamina, evs)
		}
		// Crush from the front: unblockable -> 300 gross, lethal at 100 HP,
		// no BLOCKED flag, no stamina spent.
		p.Combat.Action = ActionBlock
		p.Combat.ActionTick = 50
		w.applyHitAt(cap, p, attackNpcCaptainCrush, tick, cap.Char.Pos, p.Char.Pos, p.Char.Yaw)
		var hit *EventBody
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit {
				cp := ev
				hit = &cp
			}
		}
		if hit == nil || hit.Amount != 100 || hit.HitFlags&HitFlagBlocked != 0 || hit.HitFlags&HitFlagLethal == 0 {
			t.Fatalf("crush vs block HIT = %+v, want applied 100 LETHAL unblocked", hit)
		}
		if p.Combat.Stamina != 1000-110 {
			t.Fatalf("crush spent block stamina: %d", p.Combat.Stamina)
		}
		if !p.Dead {
			t.Fatal("player should be dead from the 300 crush")
		}
	})
	t.Run("realm captain ignores its own realm", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		def := bossDef(GarrisonCaptain(), 30)
		cap := w.SpawnNpc("Garrison Captain", def, Vec3{0, 0, 0}, 0, 0)
		cap.Side = SideVardheim
		own := w.SpawnPlayer("Own", SideVardheim, Vec3{0, 0, -2.5}, 0, 0)
		w.DrainEvents()
		for tick := uint32(1); tick <= 300; tick++ {
			w.Step(tick, map[uint16]Input{})
			for _, ev := range w.DrainEvents() {
				if ev.Kind == protocol.EventHit {
					t.Fatalf("realm captain hit its own realm: %+v", ev)
				}
			}
		}
		if cap.Npc.State != NpcRest || own.Health != 100 {
			t.Fatalf("own-realm player aggroed the captain: state=%v health=%d", cap.Npc.State, own.Health)
		}
		// A same-realm sword does nothing either.
		w.applyHit(own, cap, LightCombo[0], 301)
		if cap.Health != cap.MaxHealth {
			t.Fatalf("own-realm hit damaged the captain: %d", cap.Health)
		}
		// An enemy realm is fair game: the sweep lands.
		w2 := NewWorld(DefaultArena())
		cap2 := w2.SpawnNpc("Garrison Captain", bossDef(GarrisonCaptain(), 30), Vec3{0, 0, 0}, 0, 0)
		cap2.Side = SideVardheim
		enemy := w2.SpawnPlayer("Enemy", SideSolmarch, Vec3{0, 0, -2.5}, yawToward(Vec3{0, 0, -2.5}, Vec3{}), 0)
		enemy.MaxHealth, enemy.Health = 10_000, 10_000
		w2.DrainEvents()
		hits := stepUntilHits(t, w2, cap2, 400, 1, nil)
		if len(hits) != 1 || hits[0].ev.AttackID != uint32(AttackIDNpcCaptainSweep) || hits[0].ev.Amount != 110 {
			t.Fatalf("enemy hit = %+v, want one 110 sweep", hits)
		}
	})
	t.Run("realm captain returns to sweep, sweep, crush after a new life", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		def := bossDef(GarrisonCaptain(), 30)
		def.RespawnTicks = 60
		cap := w.SpawnNpc("Garrison Captain", def, Vec3{0, 0, 0}, 0, 0)
		cap.Side = SideVardheim
		p := w.SpawnPlayer("P", SideSolmarch, Vec3{0, 0, -2.5}, yawToward(Vec3{0, 0, -2.5}, Vec3{}), 0)
		p.MaxHealth, p.Health = 1_000_000, 1_000_000
		killer := w.SpawnPlayer("K", SideSolmarch, Vec3{40, 0, 0}, 0, 0)
		w.DrainEvents()
		first := stepUntilHits(t, w, cap, 2000, 3, nil)
		if len(first) != 3 {
			t.Fatalf("first life hits = %d, want 3", len(first))
		}
		ids := hitAttackIDs(first)
		if ids[0] != uint32(AttackIDNpcCaptainSweep) || ids[1] != uint32(AttackIDNpcCaptainSweep) || ids[2] != uint32(AttackIDNpcCaptainCrush) {
			t.Fatalf("first life sequence = %v, want sweep, sweep, crush", ids)
		}
		// Kill the captain (new life): the count and plan reset.
		cap.Health = 1
		deathTick := w.Tick + 1
		w.applyHit(killer, cap, LightCombo[0], deathTick)
		w.DrainEvents()
		if !cap.Dead {
			t.Fatal("captain did not die")
		}
		for tick := deathTick + 1; tick <= deathTick+60; tick++ {
			w.Step(tick, map[uint16]Input{})
		}
		if cap.Dead || cap.Npc.attacksDone != 0 || cap.Npc.planned != npcPlanNone {
			t.Fatalf("after respawn: dead=%v attacksDone=%d planned=%d", cap.Dead, cap.Npc.attacksDone, cap.Npc.planned)
		}
		second := stepUntilHits(t, w, cap, 2500, 3, nil)
		if len(second) != 3 {
			t.Fatalf("second life hits = %d, want 3", len(second))
		}
		ids2 := hitAttackIDs(second)
		if ids2[0] != uint32(AttackIDNpcCaptainSweep) || ids2[1] != uint32(AttackIDNpcCaptainSweep) || ids2[2] != uint32(AttackIDNpcCaptainCrush) {
			t.Fatalf("second life sequence = %v, want sweep, sweep, crush", ids2)
		}
	})
}

// TestCaptainTokenCooperationWithGuards: the captain and the guards share the
// same two-token pool per target (MAX_PER_TARGET); with three NPCs one waits,
// and both the sweep/crush and the guard slashes land.
func TestCaptainTokenCooperationWithGuards(t *testing.T) {
	w := NewWorld(DefaultArena())
	capDef := bossDef(FordCaptain(), 60)
	cap := w.SpawnNpc("Ford Captain", capDef, Vec3{0, 0, 0}, 0, 0)
	g1 := w.SpawnNpc("Hollow Guard", forcedNpcDef(HollowGuard(), "light", 60), Vec3{0, 0, -2.0}, 0, 0)
	g2 := w.SpawnNpc("Hollow Guard", forcedNpcDef(HollowGuard(), "light", 60), Vec3{2.0, 0, -1.0}, 0, 0)
	_ = cap
	p := w.SpawnPlayer("P", SideVardheim, Vec3{0.5, 0, -1.2}, 0, 0)
	p.MaxHealth, p.Health = 1_000_000, 1_000_000
	w.DrainEvents()
	attackers := map[uint16]int{}
	maxTokens := 0
	for tick := uint32(1); tick <= 1600; tick++ {
		w.Step(tick, map[uint16]Input{})
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Target == p.NetID {
				attackers[ev.Attacker]++
			}
		}
		if n := len(w.npcTokens[p.NetID]); n > maxTokens {
			maxTokens = n
		}
		if n := len(w.npcTokens[p.NetID]); n > NpcMaxTokensPerTarget {
			t.Fatalf("tick %d: %d tokens held on the player (max %d)", tick, n, NpcMaxTokensPerTarget)
		}
	}
	if maxTokens != NpcMaxTokensPerTarget {
		t.Fatalf("max concurrent tokens = %d, want %d", maxTokens, NpcMaxTokensPerTarget)
	}
	if attackers[cap.NetID] == 0 || attackers[g1.NetID] == 0 || attackers[g2.NetID] == 0 {
		t.Fatalf("not every NPC landed hits: %v", attackers)
	}
}

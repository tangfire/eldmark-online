package game

import (
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// M6-3C §E: the neutral Ford Captain calls two Hollow at <= 50% health once
// per life; the Realm Captain never does; the adds are independent of the
// fixed-post guard slots, live only while alive (cap = count), are retired
// on owner change/full reset, and every NPC corpse expires at CORPSE_TICKS
// (300) separately from its respawn clock.

func stepTicks(w *World, n int) {
	for i := 0; i < n; i++ {
		w.Step(w.Tick+1, map[uint16]Input{})
	}
}

// reinfWorld builds a flat world with a Ford Captain in front of a player,
// a living Hollow companion in the same group (the Captain only calls its
// adds while a living companion remains) and a high-health player.
func reinfWorld(t *testing.T, capDef NpcDefinition) (*World, *Entity, *Entity, *Entity) {
	t.Helper()
	w := NewWorld(DefaultArena())
	cap := w.SpawnNpc("Ford Captain", capDef, Vec3{0, 0, 0}, 0, 0)
	comp := w.SpawnNpc("Hollow Guard", forcedNpcDef(HollowGuard(), "light", 2000), Vec3{4, 0, 4}, 0, 0)
	p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -2.5}, 0, 0)
	p.MaxHealth, p.Health = 1_000_000, 1_000_000
	w.DrainEvents()
	// Step until the Captain is in COMBAT.
	for tick := uint32(1); tick <= 200; tick++ {
		w.Step(tick, map[uint16]Input{})
		w.DrainEvents()
		if cap.Npc.State == NpcCombat {
			return w, cap, comp, p
		}
	}
	t.Fatal("captain never entered COMBAT")
	return nil, nil, nil, nil
}

func TestFordCaptainReinforcementsHalfHealthThreshold(t *testing.T) {
	capDef := bossDef(FordCaptain(), 2000)

	t.Run("above half does not call, exactly half does", func(t *testing.T) {
		w, cap, _, _ := reinfWorld(t, capDef)
		cap.Health = 251 // 50.2 % of 500
		stepTicks(w, 30)
		if cap.Npc.reinforced || len(w.extras[""]) != 0 {
			t.Fatalf("called above half: reinforced=%v adds=%d", cap.Npc.reinforced, len(w.extras[""]))
		}
		cap.Health = 250 // exactly 50 %
		stepTicks(w, NpcThinkIntervalTicks)
		if !cap.Npc.reinforced {
			t.Fatal("the call was not armed at exactly 50% health")
		}
		if n := w.aliveExtras(""); n != 2 || len(w.extras[""]) != 2 {
			t.Fatalf("adds at exactly 50%%: alive=%d total=%d, want 2", n, len(w.extras[""]))
		}
		stepTicks(w, 60)
		if n := len(w.extras[""]); n != 2 {
			t.Fatalf("the call repeated after 60 ticks: %d adds", n)
		}
	})

	t.Run("one hit crossing the threshold calls once", func(t *testing.T) {
		w, cap, _, p := reinfWorld(t, capDef)
		cap.Health = 500
		hitTick := w.Tick + 1
		w.applyHit(p, cap, attackNpcCaptainCrush, hitTick) // 300 -> 200 (40%)
		w.DrainEvents()
		if cap.Health != 200 {
			t.Fatalf("health after the crossing hit = %d, want 200", cap.Health)
		}
		stepTicks(w, NpcThinkIntervalTicks)
		if !cap.Npc.reinforced || len(w.extras[""]) != 2 {
			t.Fatalf("crossing hit: reinforced=%v adds=%d", cap.Npc.reinforced, len(w.extras[""]))
		}
	})

	t.Run("several hits before the think call once", func(t *testing.T) {
		w, cap, _, p := reinfWorld(t, capDef)
		cap.Health = 500
		thinkAt := cap.Npc.nextThinkTick
		// Three sweeps (110 each) land on consecutive ticks before the next
		// thought: 500 -> 170 (34 %).
		for i := uint32(0); i < 3; i++ {
			w.applyHit(p, cap, attackNpcCaptainSweep, thinkAt-3+i)
		}
		w.DrainEvents()
		if cap.Health != 170 {
			t.Fatalf("health after three sweeps = %d, want 170", cap.Health)
		}
		for tick := w.Tick + 1; tick <= thinkAt; tick++ {
			w.Step(tick, map[uint16]Input{})
			w.DrainEvents()
		}
		if len(w.extras[""]) != 2 {
			t.Fatalf("multi-hit crossing: adds=%d, want 2", len(w.extras[""]))
		}
		stepTicks(w, 40)
		if len(w.extras[""]) != 2 {
			t.Fatalf("multi-hit crossing called more than once: %d", len(w.extras[""]))
		}
	})

	t.Run("heal on return home does not re-arm", func(t *testing.T) {
		w, cap, _, _ := reinfWorld(t, capDef)
		cap.Health = 100
		stepTicks(w, NpcThinkIntervalTicks)
		if len(w.extras[""]) != 2 {
			t.Fatalf("adds = %d, want 2", len(w.extras[""]))
		}
		// Back home regenerated (arrive_home): the call is NOT re-armed.
		cap.Npc.arriveHome(w.Tick+1, cap.Char.Yaw, cap)
		if cap.Health != cap.MaxHealth || cap.Npc.State != NpcRest {
			t.Fatalf("arriveHome: health=%d state=%v", cap.Health, cap.Npc.State)
		}
		if !cap.Npc.reinforced {
			t.Fatal("arriveHome re-armed the reinforcement call")
		}
		// Re-engage and drop below half again: no second call.
		stepTicks(w, 40)
		if cap.Npc.State != NpcCombat {
			t.Fatalf("captain did not re-engage: state=%v", cap.Npc.State)
		}
		cap.Health = 100
		stepTicks(w, 30)
		if len(w.extras[""]) != 2 || w.aliveExtras("") != 2 {
			t.Fatalf("re-hit after healing called again: total=%d alive=%d", len(w.extras[""]), w.aliveExtras(""))
		}
	})

	t.Run("lethal hit never calls", func(t *testing.T) {
		w, cap, _, _ := reinfWorld(t, capDef)
		killer := w.SpawnPlayer("K", SideSolmarch, Vec3{5, 0, 0}, 0, w.Tick+1)
		cap.Health = 1
		w.applyHit(killer, cap, LightCombo[0], w.Tick+1)
		w.DrainEvents()
		if !cap.Dead {
			t.Fatal("captain should be dead")
		}
		stepTicks(w, 40)
		if len(w.extras[""]) != 0 || cap.Npc.reinforced {
			t.Fatalf("dead captain called reinforcements: adds=%d reinforced=%v", len(w.extras[""]), cap.Npc.reinforced)
		}
	})

	t.Run("call and death on the same tick", func(t *testing.T) {
		w, cap, _, p := reinfWorld(t, capDef)
		cap.Health = 1 // <= 50% and still alive at the thought
		killer := w.SpawnPlayer("K", SideSolmarch, Vec3{0, 0, 2.5}, 0, w.Tick+1)
		thinkAt := w.Tick + 1
		cap.Npc.nextThinkTick = thinkAt
		// The killer's light attack is active exactly on that tick, after
		// the thought spawned the adds.
		swingingEntity(killer, LightCombo[0], thinkAt)
		w.Step(thinkAt, map[uint16]Input{})
		evs := w.DrainEvents()
		if !cap.Dead {
			t.Fatal("captain should die in the same tick as the call")
		}
		if len(w.extras[""]) != 2 || w.aliveExtras("") != 2 {
			t.Fatalf("same-tick call+death: adds=%d alive=%d, want 2", len(w.extras[""]), w.aliveExtras(""))
		}
		adds := w.extras[""]
		for _, id := range adds {
			e := w.Entity(id)
			if e == nil || e.Dead {
				t.Fatalf("add %d missing/dead after same-tick call+death", id)
			}
			if e.Npc.State != NpcAlert || e.Npc.targetID != cap.Npc.targetID {
				t.Fatalf("add %d alert/target = %v/%d, want ALERT/%d", id, e.Npc.State, e.Npc.targetID, cap.Npc.targetID)
			}
		}
		sawDeath := false
		for _, ev := range evs {
			if ev.Kind == protocol.EventDeath && ev.Target == cap.NetID {
				sawDeath = true
			}
		}
		if !sawDeath {
			t.Fatal("no DEATH event for the captain")
		}
		_ = p
	})
}

func TestRealmCaptainNeverReinforcements(t *testing.T) {
	w := NewWorld(DefaultArena())
	capDef := bossDef(GarrisonCaptain(), 2000)
	cap := w.SpawnNpc("Garrison Captain", capDef, Vec3{0, 0, 0}, 0, 0)
	cap.Side = SideVardheim
	w.SpawnNpc("Garrison Guard", forcedNpcDef(GarrisonGuard(), "light", 2000), Vec3{4, 0, 4}, 0, 0).Side = SideVardheim
	p := w.SpawnPlayer("P", SideSolmarch, Vec3{0, 0, -2.5}, 0, 0)
	p.MaxHealth, p.Health = 1_000_000, 1_000_000
	w.DrainEvents()
	for tick := uint32(1); tick <= 200; tick++ {
		w.Step(tick, map[uint16]Input{})
		w.DrainEvents()
		if cap.Npc.State == NpcCombat {
			break
		}
	}
	if cap.Npc.State != NpcCombat {
		t.Fatalf("realm captain did not engage: %v", cap.Npc.State)
	}
	cap.Health = 1
	stepTicks(w, 120)
	if len(w.extras[""]) != 0 || cap.Npc.reinforced || cap.Npc.Def.ReinforcementID != "" || cap.Npc.Def.ReinforcementCount != 0 {
		t.Fatalf("realm captain called reinforcements: adds=%d reinforced=%v cfg=%q x%d",
			len(w.extras[""]), cap.Npc.reinforced, cap.Npc.Def.ReinforcementID, cap.Npc.Def.ReinforcementCount)
	}
}

func TestReinforcementSpawnGeometryFactionAndAlert(t *testing.T) {
	capDef := bossDef(FordCaptain(), 2000)
	w, cap, _, p := reinfWorld(t, capDef)
	cap.Health = 100
	// Advance exactly to the next thought of the captain: the adds appear
	// around the caller's position AT THE THOUGHT (the same tick's movement
	// may then lunge the captain forward).
	thinkAt := cap.Npc.nextThinkTick
	for tick := w.Tick + 1; tick < thinkAt; tick++ {
		w.Step(tick, map[uint16]Input{})
		w.DrainEvents()
	}
	callerPos := cap.Char.Pos
	w.Step(thinkAt, map[uint16]Input{})
	w.DrainEvents()
	if len(w.extras[""]) != 2 {
		t.Fatalf("adds = %d, want 2", len(w.extras[""]))
	}
	for index, id := range w.extras[""] {
		e := w.Entity(id)
		if e == nil {
			t.Fatalf("add %d missing", id)
		}
		angle := 2*math.Pi*float64(index)/2 + 0.5
		wantPos := callerPos.Add(Vec3{X: math.Cos(angle) * ReinforcementRadius, Z: math.Sin(angle) * ReinforcementRadius})
		if d := distance3(e.Char.Pos, wantPos); d > 1e-6 {
			t.Fatalf("add %d position %+v, want %+v (off by %.4f)", index, e.Char.Pos, wantPos, d)
		}
		wantYaw := WrapPi(angle + math.Pi)
		if d := math.Abs(WrapPi(e.Char.Yaw - wantYaw)); d > 1e-6 {
			t.Fatalf("add %d yaw %.4f, want %.4f", index, e.Char.Yaw, wantYaw)
		}
		if e.Side != cap.Side {
			t.Fatalf("add %d side = %d, want the caller's %d", index, e.Side, cap.Side)
		}
		if e.Name != "Hollow Guard" {
			t.Fatalf("add %d name = %q", index, e.Name)
		}
		if e.Npc.State != NpcAlert || e.Npc.targetID != p.NetID {
			t.Fatalf("add %d alert/target = %v/%d, want ALERT/%d", index, e.Npc.State, e.Npc.targetID, p.NetID)
		}
		if e.Npc.loseRadiusOverride < NpcShoutRadius {
			t.Fatalf("add %d lose radius override = %.1f, want >= %.1f", index, e.Npc.loseRadiusOverride, NpcShoutRadius)
		}
	}
	// The adds come out hostile to the player's realm and attack it.
	attackers := map[uint16]int{}
	end := w.Tick + 500
	for tick := w.Tick + 1; tick <= end; tick++ {
		w.Step(tick, map[uint16]Input{})
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Target == p.NetID {
				attackers[ev.Attacker]++
			}
		}
	}
	for _, id := range w.extras[""] {
		if attackers[id] == 0 {
			t.Fatalf("add %d never landed a hit on the target (attackers=%v)", id, attackers)
		}
		e := w.Entity(id)
		if e == nil || e.Npc.State != NpcCombat || e.Npc.targetID != p.NetID {
			t.Fatalf("add %d did not reach COMBAT on the target: %+v", id, e)
		}
	}
}

func TestReinforcementAliveCapAndRearm(t *testing.T) {
	capDef := bossDef(FordCaptain(), 2000)
	w, cap, _, _ := reinfWorld(t, capDef)
	cap.Health = 100
	stepTicks(w, NpcThinkIntervalTicks)
	if len(w.extras[""]) != 2 {
		t.Fatalf("initial adds = %d, want 2", len(w.extras[""]))
	}
	// Requesting again with the two alive creates nobody.
	if n := w.requestReinforcements(cap, "hollow", 2, w.Tick+1); n != 0 {
		t.Fatalf("request with 2 alive created %d, want 0", n)
	}
	// Re-arm and drop below half again while both are alive: still 0 new.
	cap.Npc.rearmReinforcements()
	cap.Health = 100
	stepTicks(w, NpcThinkIntervalTicks)
	if len(w.extras[""]) != 2 || w.aliveExtras("") != 2 {
		t.Fatalf("re-armed call with 2 alive: total=%d alive=%d", len(w.extras[""]), w.aliveExtras(""))
	}
	// One add dies (corpse still present): only one slot is free.
	victim := w.Entity(w.extras[""][0])
	killer := w.SpawnPlayer("K", SideSolmarch, Vec3{5, 0, 0}, 0, w.Tick+1)
	victim.Health = 1
	w.applyHit(killer, victim, LightCombo[0], w.Tick+1)
	w.DrainEvents()
	if !victim.Dead || w.aliveExtras("") != 1 || len(w.extras[""]) != 2 {
		t.Fatalf("after one add died: dead=%v alive=%d total=%d", victim.Dead, w.aliveExtras(""), len(w.extras[""]))
	}
	cap.Npc.rearmReinforcements()
	cap.Health = 100
	stepTicks(w, NpcThinkIntervalTicks)
	if w.aliveExtras("") != 2 || len(w.extras[""]) != 3 {
		t.Fatalf("after re-arm with one dead: alive=%d total=%d, want 2/3", w.aliveExtras(""), len(w.extras[""]))
	}
	if n := w.requestReinforcements(cap, "hollow", 2, w.Tick+1); n != 0 {
		t.Fatalf("request with 2 alive after refill created %d", n)
	}
}

func TestReinforcementCorpseLifecycle299_300_301(t *testing.T) {
	capDef := bossDef(FordCaptain(), 2000)
	w, cap, _, _ := reinfWorld(t, capDef)
	cap.Health = 100
	stepTicks(w, NpcThinkIntervalTicks)
	if len(w.extras[""]) != 2 {
		t.Fatalf("adds = %d, want 2", len(w.extras[""]))
	}
	victimID := w.extras[""][0]
	victim := w.Entity(victimID)
	killer := w.SpawnPlayer("K", SideSolmarch, Vec3{5, 0, 0}, 0, w.Tick+1)
	killer.CharRef = "char-killer"
	// Damage attributed to the player's CharRef before the kill (ledger).
	w.applyHit(killer, victim, LightCombo[0], w.Tick+1)
	w.DrainEvents()
	if w.contributions[victimID] == nil || w.contributions[victimID].led == nil {
		t.Fatal("no contribution ledger for the damaged add")
	}
	victim.Health = 1
	deathTick := w.Tick + 1
	w.applyHit(killer, victim, LightCombo[0], deathTick)
	w.DrainEvents()
	if !victim.Dead {
		t.Fatal("add did not die")
	}
	// Tick 299 after death: the corpse is still in the world.
	for w.Tick < deathTick+299-1 {
		stepTicks(w, 1)
		w.DrainEvents()
	}
	w.Step(deathTick+299, map[uint16]Input{})
	evs299 := w.DrainEvents()
	if w.Entity(victimID) == nil {
		t.Fatal("corpse removed before tick 300")
	}
	for _, ev := range evs299 {
		if ev.Kind == protocol.EventDespawn && ev.Target == victimID {
			t.Fatalf("DESPAWN emitted at tick 299: %+v", ev)
		}
	}
	// Tick 300: removed with a DESPAWN; entity gone from records/roster, the
	// ledger and the reinforcement registry.
	w.Step(deathTick+300, map[uint16]Input{})
	evs300 := w.DrainEvents()
	if w.Entity(victimID) != nil {
		t.Fatal("corpse still present at tick 300")
	}
	sawDespawn := false
	for _, ev := range evs300 {
		if ev.Kind == protocol.EventDespawn && ev.Target == victimID {
			sawDespawn = true
			if ev.Reason != protocol.DespawnLeave {
				t.Fatalf("corpse DESPAWN reason = %d, want DespawnLeave", ev.Reason)
			}
		}
	}
	if !sawDespawn {
		t.Fatalf("no DESPAWN at tick 300: %+v", evs300)
	}
	if w.contributions[victimID] != nil {
		t.Fatal("contribution ledger survived the corpse removal")
	}
	for _, r := range w.EntityRecords(999) {
		if r.NetID == victimID {
			t.Fatal("removed corpse still in EntityRecords")
		}
	}
	for _, s := range w.RosterSpawns(999) {
		if s.Target == victimID {
			t.Fatal("removed corpse still in RosterSpawns (late joiners)")
		}
	}
	for _, id := range w.extras[""] {
		if id == victimID {
			t.Fatal("removed corpse still in the reinforcement registry")
		}
	}
	// Tick 301: still gone, no second DESPAWN.
	w.Step(deathTick+301, map[uint16]Input{})
	for _, ev := range w.DrainEvents() {
		if ev.Kind == protocol.EventDespawn && ev.Target == victimID {
			t.Fatalf("second DESPAWN at tick 301: %+v", ev)
		}
	}
	if w.Entity(victimID) != nil {
		t.Fatal("corpse reappeared at tick 301")
	}
}

func TestCorpseAndRespawnClocksSeparate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		respawn   int
		reviveAt  uint32 // 0 = never (new body later)
		despawnAt uint32
		newBodyAt uint32
	}{
		{"short clock revives same body before corpse expiry", 60, 61, 0, 0},
		{"clock at the corpse boundary revives the same body", 300, 301, 0, 0},
		{"clock past the corpse window removes and respawns a new body", 301, 0, 301, 302},
		{"long clock: corpse expires, new body at the spawner clock", 600, 0, 301, 601},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := NewWorld(DefaultArena())
			def := BanditSwordsman()
			def.RespawnTicks = tc.respawn
			post := Vec3{X: 2, Y: 0, Z: -3}
			npc := w.SpawnNpc("Bandit", def, post, 0.5, 0)
			oldID := npc.NetID
			killer := w.SpawnPlayer("K", SideSolmarch, Vec3{5, 0, 0}, 0, 1)
			npc.Health = 1
			const deathTick = uint32(1)
			w.applyHit(killer, npc, LightCombo[0], deathTick)
			w.DrainEvents()
			if !npc.Dead {
				t.Fatal("bandit did not die")
			}
			var despawnTick, respawnEvTick, newBodyTick uint32
			newID := uint16(0)
			for tick := deathTick + 1; tick <= deathTick+700; tick++ {
				w.Step(tick, map[uint16]Input{})
				for _, ev := range w.DrainEvents() {
					if ev.Kind == protocol.EventDespawn && ev.Target == oldID && despawnTick == 0 {
						despawnTick = tick
					}
					if ev.Kind == protocol.EventRespawn && ev.Target == oldID && respawnEvTick == 0 {
						respawnEvTick = tick
					}
					if ev.Kind == protocol.EventSpawn && ev.Name == "Bandit" && ev.Target != oldID && newBodyTick == 0 {
						newBodyTick = tick
						newID = ev.Target
					}
				}
				if tc.reviveAt == tick {
					if w.Entity(oldID) == nil || w.Entity(oldID).Dead {
						t.Fatalf("tick %d: same body not revived (entity=%v)", tick, w.Entity(oldID))
					}
					if respawnEvTick != tick {
						t.Fatalf("same-body respawn event tick = %d, want %d", respawnEvTick, tick)
					}
					if e := w.Entity(oldID); e.Health != e.MaxHealth || e.Char.Pos != post || e.Npc.State != NpcRest {
						t.Fatalf("revived body state: health=%d pos=%v state=%v", e.Health, e.Char.Pos, e.Npc.State)
					}
				}
				if tc.despawnAt == tick {
					if w.Entity(oldID) != nil {
						t.Fatalf("tick %d: corpse still present (want removed)", tick)
					}
					if despawnTick != tick {
						t.Fatalf("despawn tick = %d, want %d", despawnTick, tick)
					}
				}
				if tc.newBodyAt == tick {
					if w.Entity(oldID) != nil {
						t.Fatalf("tick %d: old body still present", tick)
					}
					e := w.Entity(newID)
					if e == nil {
						t.Fatalf("tick %d: no new body spawned (newID=%d)", tick, newID)
					}
					if e.Health != e.MaxHealth || e.Char.Pos != post || e.Char.Yaw != 0.5 || e.Npc.State != NpcRest {
						t.Fatalf("new body state: health=%d pos=%v yaw=%v state=%v", e.Health, e.Char.Pos, e.Char.Yaw, e.Npc.State)
					}
					if newBodyTick != tick {
						t.Fatalf("new body SPAWN event tick = %d, want %d", newBodyTick, tick)
					}
				}
			}
			if tc.reviveAt != 0 && despawnTick != 0 {
				t.Fatalf("same-body revival also emitted a corpse DESPAWN at %d", despawnTick)
			}
			if tc.despawnAt != 0 && (despawnTick != tc.despawnAt || newBodyTick != tc.newBodyAt) {
				t.Fatalf("despawn=%d newBody=%d, want %d/%d", despawnTick, newBodyTick, tc.despawnAt, tc.newBodyAt)
			}
			if tc.newBodyAt != 0 && newID == oldID {
				t.Fatal("spawner respawn reused the old net id")
			}
		})
	}
}

// fortressReinfWorld builds the Vado fortress slice on the courtyard floor
// with a player outside the capture circle, in front of the neutral captain.
func fortressReinfWorld(t *testing.T, resetSec float64) (*World, *FortressSite, *Entity, *Entity) {
	t.Helper()
	w := NewWorld(VadoCourtyard())
	def := VadoFortDefinition()
	def.ResetToNeutralSec = resetSec
	site := w.AddFortress(def, VadoFortressLayout(), 0)
	w.DrainEvents()
	cap := w.Entity(site.captainNetID)
	if cap == nil {
		t.Fatal("no captain spawned by AddFortress")
	}
	// (-14.5, 0) is 6 m west of the circle center (-8.5, 0): outside the
	// 5 m capture circle and straight in front of the captain's gate yaw.
	p := w.SpawnPlayer("P", SideVardheim, Vec3{X: -14.5, Y: 10.2, Z: 0}, math.Pi/2, 0)
	p.MaxHealth, p.Health = 1_000_000, 1_000_000
	w.DrainEvents()
	for tick := uint32(1); tick <= 300; tick++ {
		w.Step(tick, map[uint16]Input{})
		w.DrainEvents()
		if cap.Npc.State == NpcCombat {
			return w, site, cap, p
		}
	}
	t.Fatalf("captain never engaged the player (state=%v)", cap.Npc.State)
	return nil, nil, nil, nil
}

func TestFortressReinforcementsIndependentOfGuardPosts(t *testing.T) {
	w, site, cap, p := fortressReinfWorld(t, 0)
	if got := len(site.guards); got != 4 || w.livingGuards(site) != 4 {
		t.Fatalf("initial guards: registered=%d living=%d, want 4", got, w.livingGuards(site))
	}
	cap.Health = 500
	w.applyHit(p, cap, attackNpcCaptainCrush, w.Tick+1)
	w.DrainEvents()
	stepTicks(w, NpcThinkIntervalTicks)
	if len(w.extras[site.ID]) != 2 || w.aliveExtras(site.ID) != 2 {
		t.Fatalf("adds for the fort = %d (alive %d), want 2", len(w.extras[site.ID]), w.aliveExtras(site.ID))
	}
	// The adds are not fixed-post guards: no slot registered, living guards
	// unchanged and the replenishment pass creates nobody.
	if len(site.guards) != 4 || w.livingGuards(site) != 4 {
		t.Fatalf("adds changed the guard posts: registered=%d living=%d", len(site.guards), w.livingGuards(site))
	}
	for _, id := range w.extras[site.ID] {
		if _, ok := site.guards[id]; ok {
			t.Fatalf("add %d registered as a guard post", id)
		}
		if site.defenders[id] {
			t.Fatalf("add %d registered as a defender", id)
		}
		if _, ok := site.defenders[id]; !ok && len(site.defenders) != 5 {
			t.Fatalf("defenders = %d, want 5 (captain + 4 guards)", len(site.defenders))
		}
	}
	before := len(w.Entities())
	w.spawnMissingGuards(site, w.Tick+1)
	if len(w.Entities()) != before || len(site.guards) != 4 {
		t.Fatalf("guard replenishment counted the adds: entities %d -> %d, guards=%d", before, len(w.Entities()), len(site.guards))
	}
}

func TestFortressOwnerChangeRetiresReinforcementsAndFullResetRearms(t *testing.T) {
	t.Run("retireDefenders removes the adds", func(t *testing.T) {
		w, site, cap, p := fortressReinfWorld(t, 0)
		cap.Health = 500
		w.applyHit(p, cap, attackNpcCaptainCrush, w.Tick+1)
		w.DrainEvents()
		stepTicks(w, NpcThinkIntervalTicks)
		adds := append([]uint16(nil), w.extras[site.ID]...)
		if len(adds) != 2 {
			t.Fatalf("adds = %d, want 2", len(adds))
		}
		w.DrainEvents()
		w.retireDefenders(site, w.Tick+1)
		evs := w.DrainEvents()
		for _, id := range adds {
			if w.Entity(id) != nil {
				t.Fatalf("add %d survived retireDefenders", id)
			}
		}
		if len(w.extras[site.ID]) != 0 {
			t.Fatalf("extras registry kept %d ids", len(w.extras[site.ID]))
		}
		despawns := map[uint16]bool{}
		for _, ev := range evs {
			if ev.Kind == protocol.EventDespawn {
				despawns[ev.Target] = true
				if ev.Reason != protocol.DespawnKick {
					t.Fatalf("retired add despawn reason = %d, want DespawnKick", ev.Reason)
				}
			}
		}
		for _, id := range adds {
			if !despawns[id] {
				t.Fatalf("no DESPAWN for retired add %d", id)
			}
		}
		// Fresh garrison: new captain with the call available again.
		w.spawnGarrison(site, w.Tick+1, true)
		newCap := w.Entity(site.captainNetID)
		if newCap == nil || newCap.Npc.reinforced || len(site.guards) != 4 {
			t.Fatalf("fresh garrison: captain=%v reinforced=%v guards=%d", newCap, newCap != nil && newCap.Npc.reinforced, len(site.guards))
		}
		// Re-authorization: the fresh captain calls its two adds again.
		newCap.Health = 100
		// Put the player in front of the fresh captain if needed: same post.
		p.Char.Pos = Vec3{X: -14.5, Y: 10.2, Z: 0}
		stepTicks(w, 120)
		if len(w.extras[site.ID]) != 2 {
			t.Fatalf("fresh captain adds = %d, want 2", len(w.extras[site.ID]))
		}
	})
	t.Run("periodic full reset retires extras and re-arms the captain", func(t *testing.T) {
		w, site, cap, p := fortressReinfWorld(t, 20) // reset at tick 1200
		oldCapID := cap.NetID
		cap.Health = 500
		w.applyHit(p, cap, attackNpcCaptainCrush, w.Tick+1)
		w.DrainEvents()
		stepTicks(w, NpcThinkIntervalTicks)
		oldAdds := append([]uint16(nil), w.extras[site.ID]...)
		if len(oldAdds) != 2 {
			t.Fatalf("adds before reset = %d, want 2", len(oldAdds))
		}
		// Leave the circle so the fort stays neutral and the reset is a pure
		// full respawn.
		p.Char.Pos = Vec3{X: 10, Y: 10.2, Z: 12}
		w.DrainEvents()
		var resetEvents []EventBody
		for w.Tick < 1200 {
			w.Step(w.Tick+1, map[uint16]Input{})
			resetEvents = append(resetEvents, w.DrainEvents()...)
		}
		for _, id := range oldAdds {
			if w.Entity(id) != nil {
				t.Fatalf("old add %d survived the full reset", id)
			}
		}
		if len(w.extras[site.ID]) != 0 {
			t.Fatalf("extras after full reset = %d, want 0", len(w.extras[site.ID]))
		}
		if w.Entity(oldCapID) != nil {
			t.Fatal("old captain survived the full reset (slice recreates the garrison)")
		}
		newCap := w.Entity(site.captainNetID)
		if newCap == nil || newCap.Dead {
			t.Fatal("no fresh captain after the full reset")
		}
		if newCap.Npc.reinforced {
			t.Fatal("fresh captain after the full reset is still marked reinforced")
		}
		if len(site.guards) != 4 || w.livingGuards(site) != 4 {
			t.Fatalf("guards after reset: registered=%d living=%d, want 4", len(site.guards), w.livingGuards(site))
		}
		sawReset := false
		for _, ev := range resetEvents {
			if ev.Kind == protocol.EventDespawn && ev.Reason == uint8(WarFortReset&0x0F) {
				sawReset = true
			}
		}
		_ = sawReset
		// The new captain re-authorizes the call (companions: 4 guards).
		p.Char.Pos = Vec3{X: -14.5, Y: 10.2, Z: 0}
		engageEnd := w.Tick + 200
		for tick := w.Tick + 1; tick <= engageEnd && newCap.Npc.State != NpcCombat; tick++ {
			w.Step(tick, map[uint16]Input{})
			w.DrainEvents()
		}
		if newCap.Npc.State != NpcCombat {
			t.Fatalf("fresh captain did not engage: state=%v", newCap.Npc.State)
		}
		newCap.Health = 100
		stepTicks(w, 20)
		if len(w.extras[site.ID]) != 2 || w.aliveExtras(site.ID) != 2 {
			t.Fatalf("fresh captain adds = %d (alive %d), want 2", len(w.extras[site.ID]), w.aliveExtras(site.ID))
		}
	})
}

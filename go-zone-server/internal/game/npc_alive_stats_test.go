package game

import "testing"

// M7-04 §A: live/registered/corpse/engaged NPC accounting. The live gauge
// must exclude dead bodies waiting for corpse cleanup or same-body respawn,
// while still tracking those bodies separately and covering every lifecycle
// transition requested by the acceptance gates.
func TestNpcAliveStatsSameBodyRespawnAndCorpse(t *testing.T) {
	w := npcTestWorld()
	def := BanditSwordsman()
	def.RespawnTicks = 240
	npc := w.SpawnNpc("Bandit", def, onPlateau(0, 0), 0, 100)
	player := w.SpawnPlayer("P1", 1, onPlateau(0, -10), 0, 101)
	w.Step(100, map[uint16]Input{})
	if w.RegisteredNpcs() != 1 || w.LiveNpcs() != 1 || w.NpcCorpses() != 0 || w.LiveNpcsEngaged() != 0 {
		t.Fatalf("alive spawn: registered=%d live=%d corpses=%d engaged=%d",
			w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses(), w.LiveNpcsEngaged())
	}
	npc.Npc.State = NpcCombat
	w.Step(101, map[uint16]Input{})
	if w.LiveNpcsEngaged() != 1 {
		t.Fatalf("engaged living NPC: got %d want 1", w.LiveNpcsEngaged())
	}
	// Death during tick 102: the same tick must already report zero live
	// NPCs and one registered corpse (no stale live count on the death frame).
	npc.Health = 1
	w.applyHit(player, npc, LightCombo[0], 102)
	w.Step(102, map[uint16]Input{})
	if !npc.Dead {
		t.Fatal("setup: NPC did not die")
	}
	if w.RegisteredNpcs() != 1 || w.LiveNpcs() != 0 || w.NpcCorpses() != 1 || w.LiveNpcsEngaged() != 0 {
		t.Fatalf("death tick: registered=%d live=%d corpses=%d engaged=%d",
			w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses(), w.LiveNpcsEngaged())
	}
	id := npc.NetID
	for tick := uint32(103); tick <= 249; tick++ {
		w.Step(tick, map[uint16]Input{})
		if w.LiveNpcs() != 0 || w.NpcCorpses() != 1 || w.RegisteredNpcs() != 1 {
			t.Fatalf("corpse tick %d: registered=%d live=%d corpses=%d",
				tick, w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
		}
	}
	// Same-body respawn at DeathTick(102)+240 = 342.
	for tick := uint32(250); tick < 342; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	if !npc.Dead || w.LiveNpcs() != 0 || w.NpcCorpses() != 1 {
		t.Fatalf("before respawn: dead=%v live=%d corpses=%d", npc.Dead, w.LiveNpcs(), w.NpcCorpses())
	}
	w.Step(342, map[uint16]Input{})
	if npc.Dead || npc.NetID != id || w.RegisteredNpcs() != 1 || w.LiveNpcs() != 1 || w.NpcCorpses() != 0 {
		t.Fatalf("same-body respawn: dead=%v id=%d registered=%d live=%d corpses=%d",
			npc.Dead, npc.NetID, w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
	}
	if w.NpcDeaths() != 1 || w.NpcRespawns() != 1 {
		t.Fatalf("same-body counters deaths=%d respawns=%d, want 1/1", w.NpcDeaths(), w.NpcRespawns())
	}
	hist := w.NpcAliveHistogram()
	var sum uint64
	for _, v := range hist {
		sum += v
	}
	if sum != w.NpcStepTicks() || hist[0] == 0 || hist[1] == 0 {
		t.Fatalf("histogram sum=%d steps=%d hist0=%d hist1=%d", sum, w.NpcStepTicks(), hist[0], hist[1])
	}
	if w.NpcAliveAnyTicks() != w.NpcStepTicks()-hist[0] {
		t.Fatalf("alive-any ticks=%d want %d", w.NpcAliveAnyTicks(), w.NpcStepTicks()-hist[0])
	}
	if w.NpcCorpseTicks() == 0 {
		t.Fatal("corpse ticks must be counted")
	}
}

func TestNpcAliveStatsNewBodyReplenishmentAfterCorpseCleanup(t *testing.T) {
	w := npcTestWorld()
	def := BanditSwordsman()
	def.RespawnTicks = 480 // beyond NpcCorpseTicks (300): corpse is removed and a fresh body spawns later
	npc := w.SpawnNpc("Bandit", def, onPlateau(0, 0), 0, 100)
	player := w.SpawnPlayer("P1", 1, onPlateau(0, -10), 0, 101)
	w.Step(10, map[uint16]Input{})
	oldID := npc.NetID
	npc.Health = 1
	w.applyHit(player, npc, LightCombo[0], 10)
	w.Step(10, map[uint16]Input{})
	if w.RegisteredNpcs() != 1 || w.LiveNpcs() != 0 || w.NpcCorpses() != 1 {
		t.Fatalf("after death: registered=%d live=%d corpses=%d", w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
	}
	// Corpse removal at 10+300 = 310: the dead body disappears, no living
	// replacement exists yet.
	for tick := uint32(11); tick < 310; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	w.Step(310, map[uint16]Input{})
	if w.Entity(oldID) != nil || w.RegisteredNpcs() != 0 || w.LiveNpcs() != 0 || w.NpcCorpses() != 0 {
		t.Fatalf("corpse cleanup: entity=%v registered=%d live=%d corpses=%d",
			w.Entity(oldID), w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
	}
	// Replacement body at 10+480 = 490 (new net id, SPAWN not RESPAWN).
	for tick := uint32(311); tick < 490; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	w.Step(490, map[uint16]Input{})
	if w.RegisteredNpcs() != 1 || w.LiveNpcs() != 1 || w.NpcCorpses() != 0 {
		t.Fatalf("replenished: registered=%d live=%d corpses=%d", w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
	}
	fresh := w.entities[w.NextNetID-1]
	if fresh == nil || fresh.NetID == oldID || fresh.Dead || fresh.Type != EntityNpc {
		t.Fatalf("replacement body = %+v, old id=%d", fresh, oldID)
	}
	if w.NpcDeaths() != 1 || w.NpcRespawns() != 0 {
		t.Fatalf("replenishment counters deaths=%d respawns=%d, want 1/0", w.NpcDeaths(), w.NpcRespawns())
	}
	hist := w.NpcAliveHistogram()
	if hist[0] == 0 || hist[1] == 0 {
		t.Fatalf("histogram missing 0/1 alive ticks: hist0=%d hist1=%d", hist[0], hist[1])
	}
}

func TestNpcAliveStatsFortressGarrisonReinforcementsAndRetire(t *testing.T) {
	w := NewWorld(VadoCourtyard())
	def := VadoFortDefinition()
	site := w.AddFortress(def, VadoFortressLayout(), 0)
	if site == nil {
		t.Fatal("AddFortress returned nil")
	}
	player := w.SpawnPlayer("P1", SideVardheim, onPlateau(-14, -10), 0, 0)
	w.Step(1, map[uint16]Input{})
	initial := w.RegisteredNpcs()
	if initial != 5 || w.LiveNpcs() != initial || w.NpcCorpses() != 0 {
		t.Fatalf("initial garrison: registered=%d live=%d corpses=%d, want 5/5/0",
			w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
	}
	// Kill one guard: it stays registered as a corpse until the fort's
	// guard-respawn/retire path removes it.
	var guard *Entity
	for id := range site.guards {
		guard = w.Entity(id)
		break
	}
	if guard == nil {
		t.Fatal("no fortress guard found")
	}
	guard.Health = 1
	w.applyHit(player, guard, LightCombo[0], 2)
	w.Step(2, map[uint16]Input{})
	if !guard.Dead || w.RegisteredNpcs() != initial || w.LiveNpcs() != initial-1 || w.NpcCorpses() != 1 {
		t.Fatalf("dead guard tick: dead=%v registered=%d live=%d corpses=%d",
			guard.Dead, w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
	}
	// Captain-level reinforcement adds are living NPC bodies counted in both
	// registered and live gauges.
	captain := w.Entity(site.captainNetID)
	if captain == nil {
		t.Fatal("no fortress captain found")
	}
	if n := w.requestReinforcements(captain, "hollow", 2, 3); n != 2 {
		t.Fatalf("requestReinforcements created %d, want 2", n)
	}
	w.Step(3, map[uint16]Input{})
	if w.RegisteredNpcs() != initial+2 || w.LiveNpcs() != initial+1 || w.NpcCorpses() != 1 {
		t.Fatalf("after reinforcements: registered=%d live=%d corpses=%d",
			w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
	}
	if w.NpcReinforcements() != 2 {
		t.Fatalf("reinforcement counter = %d, want 2", w.NpcReinforcements())
	}
	// Fortress change of garrison: retire removes every living defender and
	// reinforcement add. The dead guard's corpse (already removed from
	// site.defenders by noteDefenderDeath) stays registered until its corpse
	// clock expires; it must be counted as a corpse, never as alive.
	w.retireDefenders(site, 4)
	w.Step(4, map[uint16]Input{})
	if w.RegisteredNpcs() != 1 || w.LiveNpcs() != 0 || w.NpcCorpses() != 1 || w.LiveNpcsEngaged() != 0 {
		t.Fatalf("after retire: registered=%d live=%d corpses=%d engaged=%d",
			w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses(), w.LiveNpcsEngaged())
	}
	// Corpse cleanup at DeathTick(2)+300 = 302, then rebuild the owner's
	// garrison: registered/live/corpse gauges must follow exactly.
	for tick := uint32(5); tick <= 302; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	if w.RegisteredNpcs() != 0 || w.LiveNpcs() != 0 || w.NpcCorpses() != 0 {
		t.Fatalf("after corpse cleanup: registered=%d live=%d corpses=%d",
			w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
	}
	site.State.Owner = SideVardheim
	w.spawnGarrison(site, 303, true)
	w.Step(303, map[uint16]Input{})
	if w.RegisteredNpcs() != initial || w.LiveNpcs() != initial || w.NpcCorpses() != 0 {
		t.Fatalf("new garrison: registered=%d live=%d corpses=%d",
			w.RegisteredNpcs(), w.LiveNpcs(), w.NpcCorpses())
	}
	for _, e := range w.Entities() {
		if e.Type == EntityNpc && e.Side != SideVardheim {
			t.Fatalf("new garrison NPC %s side=%d, want Vardheim", e.Name, e.Side)
		}
	}
	hist := w.NpcAliveHistogram()
	if hist[0] == 0 || hist[initial] == 0 || hist[initial-1] == 0 {
		t.Fatalf("histogram missing lifecycle buckets: hist0=%d hist%d=%d hist%d=%d",
			hist[0], initial, hist[initial], initial-1, hist[initial-1])
	}
	if w.NpcAliveAnyTicks()+hist[0] != w.NpcStepTicks() {
		t.Fatalf("alive-any=%d + zero-ticks=%d != steps=%d", w.NpcAliveAnyTicks(), hist[0], w.NpcStepTicks())
	}
}

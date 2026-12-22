package game

import (
	"fmt"
	"math"
	"runtime"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// M6-3C §I: long lifecycle consistency regression. Repeated occupation /
// owner changes, guard replenishment, deaths, captain death, half-health
// reinforcements, player joins/leaves, corpses and full resets must leave the
// world's bookkeeping consistent: entity/order/history maps, guard and
// defender registries, reinforcement extras, attack tokens, contribution
// ledgers, pending spawns, NPC targets, goroutines and memory.

func checkWorldInvariants(t *testing.T, w *World, site *FortressSite, label string, expectGarrison bool) {
	t.Helper()
	if len(w.order) != len(w.entities) {
		t.Fatalf("%s: order=%d entities=%d", label, len(w.order), len(w.entities))
	}
	for i, id := range w.order {
		if i > 0 && w.order[i-1] >= id {
			t.Fatalf("%s: order not strictly ascending at %d (%d >= %d)", label, i, w.order[i-1], id)
		}
		e := w.entities[id]
		if e == nil || e.NetID != id {
			t.Fatalf("%s: order id %d missing/mismatched entity %v", label, id, e)
		}
		if w.history[id] == nil {
			t.Fatalf("%s: history missing for %d", label, id)
		}
		if e.Dead && e.DeathTick == 0 {
			t.Fatalf("%s: dead entity %d has no DeathTick", label, id)
		}
		if e.Npc != nil && e.Dead && len(e.Npc.path) != 0 {
			t.Fatalf("%s: dead NPC %d kept a path (%d nodes)", label, id, len(e.Npc.path))
		}
	}
	for id := range w.contributions {
		e := w.entities[id]
		if e == nil || e.Type != EntityNpc {
			t.Fatalf("%s: contribution ledger for removed/non-NPC %d", label, id)
		}
	}
	for target, holders := range w.npcTokens {
		if w.entities[target] == nil {
			t.Fatalf("%s: token table keyed by missing target %d (%v)", label, target, holders)
		}
		for _, h := range holders {
			he := w.entities[h.npc]
			if he == nil || he.Type != EntityNpc || he.Dead {
				t.Fatalf("%s: token holder %d missing/dead/non-NPC", label, h.npc)
			}
		}
	}
	for fort, ids := range w.extras {
		for _, id := range ids {
			e := w.entities[id]
			if e == nil || e.Type != EntityNpc {
				t.Fatalf("%s: extras[%q] references missing/non-NPC %d", label, fort, id)
			}
		}
	}
	if len(w.pendingSpawns) > 8 {
		t.Fatalf("%s: pendingSpawns grew to %d", label, len(w.pendingSpawns))
	}
	for _, p := range w.pendingSpawns {
		if p.at <= w.Tick {
			t.Fatalf("%s: overdue pending spawn at %d (tick %d)", label, p.at, w.Tick)
		}
	}
	if len(site.guards) != 4 || w.livingGuards(site) != 4 {
		t.Fatalf("%s: guards registered=%d living=%d, want 4/4", label, len(site.guards), w.livingGuards(site))
	}
	for id := range site.guards {
		e := w.entities[id]
		if e == nil || e.Dead || e.Type != EntityNpc {
			t.Fatalf("%s: guard registry references missing/dead %d", label, id)
		}
	}
	wantDefenders := 4 // guards (the captain may be dead/removed mid-cycle)
	if expectGarrison {
		wantDefenders = 5
	}
	if len(site.defenders) != wantDefenders {
		t.Fatalf("%s: defenders=%d, want %d", label, len(site.defenders), wantDefenders)
	}
	for id := range site.defenders {
		if w.entities[id] == nil {
			t.Fatalf("%s: defender registry references missing %d", label, id)
		}
	}
	// No living NPC may target a missing or dead entity.
	for _, id := range w.order {
		e := w.entities[id]
		if e.Type != EntityNpc || e.Npc == nil || e.Dead || e.Npc.targetID == 0 {
			continue
		}
		tgt := w.entities[e.Npc.targetID]
		if tgt == nil || tgt.Dead {
			t.Fatalf("%s: NPC %d targets missing/dead %d", label, id, e.Npc.targetID)
		}
	}
}

func TestLifecycleConsistencyAcrossRotationsAndResets(t *testing.T) {
	w := NewWorld(VadoCourtyard())
	w.InstanceID = "life#1"
	def := VadoFortDefinition()
	site := w.AddFortress(def, VadoFortressLayout(), 0)
	w.DrainEvents()
	goroutinesBefore := runtime.NumGoroutine()

	owners := []int{SideNeutral, SideVardheim, SideSolmarch, SideNeutral}
	totals := map[string]int{}
	for cycle, owner := range owners {
		label := fmt.Sprintf("cycle%d(owner=%d)", cycle, owner)
		// Fresh garrison for this owner (full reset semantics: retire, reset
		// state, spawn): no stale guards, paths, targets, extras or tokens.
		tick := w.Tick + 1
		w.retireDefenders(site, tick)
		site.State.ResetToNeutral(def, int64(tick))
		if owner != SideNeutral {
			site.State.Owner = owner
		}
		w.spawnGarrison(site, tick, true)
		w.DrainEvents()
		checkWorldInvariants(t, w, site, label+"/fresh", true)

		cap := w.Entity(site.captainNetID)
		if cap == nil || cap.Dead || cap.Npc == nil {
			t.Fatalf("%s: fresh captain missing", label)
		}
		enemy := SideVardheim
		switch owner {
		case SideVardheim:
			enemy = SideSolmarch
		case SideSolmarch:
			enemy = SideAskarra
		}
		dir := Vec3{X: -math.Sin(cap.Char.Yaw), Z: -math.Cos(cap.Char.Yaw)}
		base := cap.Char.Pos.Add(dir.Scale(3.0))
		face := yawToward(base, cap.Char.Pos)
		p1 := highHealth(identify(w.SpawnPlayer(fmt.Sprintf("P%dA", cycle), enemy, base.Add(Vec3{X: -0.8}), face, tick),
			fmt.Sprintf("cr_%d_a", cycle), fmt.Sprintf("u_%d_a", cycle), fmt.Sprintf("c_%d_a", cycle)))
		p2 := highHealth(identify(w.SpawnPlayer(fmt.Sprintf("P%dB", cycle), enemy, base.Add(Vec3{X: 0.8}), face, tick),
			fmt.Sprintf("cr_%d_b", cycle), fmt.Sprintf("u_%d_b", cycle), fmt.Sprintf("c_%d_b", cycle)))

		// A transient player joins, takes a guard's token, and leaves: the
		// removal must drop its token key (no stale table entry).
		tmp := highHealth(w.SpawnPlayer("Tmp", enemy, base, face, tick))
		guardID := uint16(0)
		for id := range site.guards {
			if guardID == 0 || id < guardID {
				guardID = id
			}
		}
		if !w.tryClaimNpcToken(tmp.NetID, guardID, tick) {
			t.Fatalf("%s: could not claim a token against the transient player", label)
		}
		w.RemoveEntity(tmp.NetID, protocol.DespawnLeave)
		if _, ok := w.npcTokens[tmp.NetID]; ok {
			t.Fatalf("%s: token table kept the left player %d", label, tmp.NetID)
		}

		// Scripted fight until the captain is at or below half health (the
		// neutral captain calls its two adds there; the realm captain never).
		hits, tokenTicks := 0, 0
		addsSpawned := map[uint16]bool{}
		for i := 0; i < 1200; i++ {
			tk := w.Tick + 1
			w.Step(tk, scriptedPartyInputs(w, []*Entity{p1, p2}, tk))
			for _, ev := range w.DrainEvents() {
				if ev.Kind == protocol.EventHit {
					hits++
				}
				if ev.Kind == protocol.EventSpawn && ev.Name == "Hollow Guard" && ev.Target != guardID {
					addsSpawned[ev.Target] = true
				}
			}
			if len(w.npcTokens) > 0 {
				tokenTicks++
			}
			if cap.Dead || cap.Health <= cap.MaxHealth/2 {
				break
			}
		}
		if hits == 0 || tokenTicks == 0 {
			t.Fatalf("%s: fight did not exercise combat (hits=%d tokenTicks=%d)", label, hits, tokenTicks)
		}
		// Let the next thoughts run: the neutral captain calls its adds.
		stepTicks(w, 10)
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventSpawn && ev.Name == "Hollow Guard" && ev.Target != guardID {
				addsSpawned[ev.Target] = true
			}
		}
		if owner == SideNeutral {
			if len(addsSpawned) != 2 || w.aliveExtras(site.ID) != 2 {
				t.Fatalf("%s: neutral captain adds = %d (alive %d), want 2", label, len(addsSpawned), w.aliveExtras(site.ID))
			}
			totals["adds"] += len(addsSpawned)
		} else if len(addsSpawned) != 0 || w.aliveExtras(site.ID) != 0 {
			t.Fatalf("%s: realm captain called adds: %d (alive %d)", label, len(addsSpawned), w.aliveExtras(site.ID))
		}

		// Kill one guard: corpse expires at 300, ledger cleared, the
		// replenishment pass replaces the slot (4/4 again).
		guard := w.Entity(guardID)
		// Direct kill fixture: drop any shield/return state so the scripted
		// lethal hit lands deterministically.
		guard.Combat.Action = ActionNone
		guard.Npc.State = NpcCombat
		guard.Health = 1
		guardDeadTick := w.Tick + 1
		w.applyHit(p1, guard, LightCombo[0], guardDeadTick)
		w.DrainEvents()
		if !guard.Dead {
			t.Fatalf("%s: guard did not die", label)
		}
		for w.Tick < guardDeadTick+NpcCorpseTicks {
			w.Step(w.Tick+1, map[uint16]Input{})
		}
		w.DrainEvents()
		if w.Entity(guardID) != nil {
			t.Fatalf("%s: guard corpse survived CORPSE_TICKS", label)
		}
		if w.contributions[guardID] != nil {
			t.Fatalf("%s: guard ledger survived the corpse removal", label)
		}
		w.spawnMissingGuards(site, w.Tick+1)
		if len(site.guards) != 4 || w.livingGuards(site) != 4 {
			t.Fatalf("%s: after replenishment guards=%d living=%d", label, len(site.guards), w.livingGuards(site))
		}
		totals["guards_killed"]++

		// Kill the captain: the circle opens, the corpse expires at 300 and
		// its ledger is gone; the defenders registry loses it.
		cap.Combat.Action = ActionNone
		cap.Npc.State = NpcCombat
		cap.Health = 1
		capDeadTick := w.Tick + 1
		w.applyHit(p1, cap, LightCombo[0], capDeadTick)
		w.DrainEvents()
		if !cap.Dead {
			t.Fatalf("%s: captain did not die", label)
		}
		for w.Tick < capDeadTick+NpcCorpseTicks {
			w.Step(w.Tick+1, map[uint16]Input{})
		}
		w.DrainEvents()
		if w.Entity(cap.NetID) != nil {
			t.Fatalf("%s: captain corpse survived CORPSE_TICKS", label)
		}
		if w.contributions[cap.NetID] != nil {
			t.Fatalf("%s: captain ledger survived the corpse removal", label)
		}
		totals["captains_killed"]++

		// Players leave: nothing of them may linger in the token table, and
		// after a few idle thoughts no NPC may hold a target on them.
		w.RemoveEntity(p1.NetID, protocol.DespawnLeave)
		w.RemoveEntity(p2.NetID, protocol.DespawnLeave)
		stepTicks(w, 60)
		w.DrainEvents()
		checkWorldInvariants(t, w, site, label+"/end", false)
		totals["hits"] += hits
		t.Logf("%s: hits=%d tokenTicks=%d adds=%d guards=%d livingGuards=%d defenders=%d entities=%d tokens=%d extras=%d",
			label, hits, tokenTicks, len(addsSpawned), len(site.guards), w.livingGuards(site),
			len(site.defenders), len(w.order), len(w.npcTokens), len(w.extras[site.ID]))
	}

	// After the last cycle reset, the neutral garrison is whole again.
	tick := w.Tick + 1
	w.retireDefenders(site, tick)
	site.State.ResetToNeutral(def, int64(tick))
	w.spawnGarrison(site, tick, true)
	w.DrainEvents()
	stepTicks(w, 30)
	checkWorldInvariants(t, w, site, "final", true)
	if len(w.extras) != 0 || len(w.pendingSpawns) != 0 {
		t.Fatalf("final: extras=%d pendingSpawns=%d", len(w.extras), len(w.pendingSpawns))
	}
	if len(w.contributions) != 0 {
		t.Fatalf("final: stale contribution ledgers=%d", len(w.contributions))
	}

	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	goroutinesAfter := runtime.NumGoroutine()
	if goroutinesAfter > goroutinesBefore+4 {
		t.Fatalf("goroutines leaked: before=%d after=%d", goroutinesBefore, goroutinesAfter)
	}
	t.Logf("lifecycle: cycles=%d totals=%v goroutines=%d->%d heap=%d KiB",
		len(owners), totals, goroutinesBefore, goroutinesAfter, ms.HeapAlloc/1024)
}

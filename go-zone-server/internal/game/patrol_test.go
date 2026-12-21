package game

import (
	"fmt"
	"math"
	"testing"
)

// M6-3A: NPC patrol (hfsm_brain.gd REPOSO ↔ PATRULLA, plus the combat /
// return / respawn integration). Flat courtyard for the deterministic
// behaviour tests; the real VadoArena geometry has its own test below.

func stepWorld(w *World, from, to uint32) {
	for tick := from; tick <= to; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
}

// patrolDef is a fast, small-reach test definition with a given route.
func patrolDef(route []Vec3) NpcDefinition {
	def := BanditSwordsman()
	def.MaxHealth = 500
	def.PostRadius = 6
	def.RespawnTicks = 30
	def.PatrolSpeedScale = 0.45
	def.Route = route
	return def
}

// TestPatrolNoRouteAndSinglePointStayAtPost: no route (nil) or a single
// point is a fixed post: the NPC never leaves it and stays REST.
func TestPatrolNoRouteAndSinglePointStayAtPost(t *testing.T) {
	for _, tc := range []struct {
		name  string
		route []Vec3
	}{
		{"nil route", nil},
		{"single point", []Vec3{{0, 10.2, -4}}},
	} {
		w := npcTestWorld()
		post := onPlateau(2, 3)
		npc := w.SpawnNpc("Fixed", patrolDef(tc.route), post, 0, 100)
		stepWorld(w, 100, 700)
		if d := horizontalDist(npc.Char.Pos, post); d > 0.05 {
			t.Errorf("%s: moved %.3f m from its post", tc.name, d)
		}
		if npc.Npc.State != NpcRest {
			t.Errorf("%s: state = %v, want REST", tc.name, npc.Npc.State)
		}
	}
}

// TestPatrolTwoPointBounceAndRest: a two-point route walks A → B → A → B
// (endpoint reversal), resting 180..420 ticks at each point, facing the
// arrival yaw while resting.
func TestPatrolTwoPointBounceAndRest(t *testing.T) {
	w := npcTestWorld()
	a := onPlateau(0, 0)
	b := onPlateau(0, -8)
	route := []Vec3{a, b}
	npc := w.SpawnNpc("Patrol", patrolDef(route), a, 0, 100)

	type arrival struct {
		tick  uint32
		index int
		pos   Vec3
		yaw   float64
	}
	var arrivals []arrival
	lastIdx := -1
	var restStart uint32
	var restYaw float64
	var restSamples int
	var restBad int
	for tick := uint32(100); tick <= 2400; tick++ {
		w.Step(tick, map[uint16]Input{})
		brain := npc.Npc
		if brain.routeIndex != lastIdx {
			if lastIdx >= 0 {
				arrivals = append(arrivals, arrival{tick: tick, index: lastIdx,
					pos: npc.Char.Pos, yaw: npc.Char.Yaw})
			}
			lastIdx = brain.routeIndex
			restStart = tick
		}
		if brain.State == NpcRest && brain.restUntil > 0 && tick > restStart {
			restSamples++
			restYaw = brain.restYaw
			// While resting the NPC must not move and its plan faces restYaw.
			if brain.planMoveX != 0 || brain.planMoveY != 0 {
				restBad++
			}
		}
	}
	if len(arrivals) < 4 {
		t.Fatalf("arrivals = %d, want at least 4 (A,B,A,B): %+v", len(arrivals), arrivals)
	}
	// Sequence: index 0 (A) then 1 (B) then 0 (A) then 1 (B) — the route
	// starts at route[0] and bounces at the endpoints.
	for i := 0; i < 4; i++ {
		if arrivals[i].index != i%2 {
			t.Fatalf("arrival %d index = %d, want %d (order: %+v)", i, arrivals[i].index, i%2, arrivals)
		}
		want := route[arrivals[i].index]
		if d := horizontalDist(arrivals[i].pos, want); d > NpcArriveDistance+0.3 {
			t.Errorf("arrival %d at %+v is %.2f m from route point %+v", i, arrivals[i].pos, d, want)
		}
	}
	// Rest boundary: the first REST after arriving at B lasts at least
	// 180 ticks and at most 420 + one calm think (30) + one patrol think
	// before leaving; check via the recorded rest start and the next
	// arrival's start (arrival[1] at tick t1 → next arrival index change
	// at t2; t2 - t1 ≥ 180+walk? no: the index changes on ARRIVAL at A, so
	// use the rest samples: we just check the brain's restUntil range when
	// it enters REST).
	// Direct check of the rest length on a fresh fixture:
	w2 := npcTestWorld()
	npc2 := w2.SpawnNpc("Patrol2", patrolDef(route), a, 0, 100)
	var restEnter, restLeave uint32
	var restUntil uint32
	for tick := uint32(100); tick <= 1500; tick++ {
		prev := npc2.Npc.State
		w2.Step(tick, map[uint16]Input{})
		if prev == NpcPatrol && npc2.Npc.State == NpcRest && restEnter == 0 {
			restEnter = tick
			restUntil = npc2.Npc.restUntil
		}
		if restEnter != 0 && restLeave == 0 && npc2.Npc.State == NpcPatrol {
			restLeave = tick
		}
	}
	if restEnter == 0 || restLeave == 0 {
		t.Fatalf("no rest observed (enter=%d leave=%d)", restEnter, restLeave)
	}
	if restUntil-restEnter < NpcPatrolRestMin || restUntil-restEnter > NpcPatrolRestMax {
		t.Errorf("restUntil - enter = %d, want %d..%d", restUntil-restEnter, NpcPatrolRestMin, NpcPatrolRestMax)
	}
	if restLeave < restUntil || restLeave > restUntil+NpcCalmThinkInterval+NpcThinkIntervalTicks {
		t.Errorf("rest leave tick %d not within [restUntil=%d, +calm think]", restLeave, restUntil)
	}
	_ = restYaw
	if restSamples > 0 && restBad > 0 {
		t.Errorf("%d/%d rest samples had a moving plan", restBad, restSamples)
	}
}

// TestPatrolThreePointOrderAndIndex: a three-point route goes A → B → C →
// B → A → B (first station route[0], endpoint reversal at both ends).
func TestPatrolThreePointOrderAndIndex(t *testing.T) {
	w := npcTestWorld()
	a := onPlateau(0, 0)
	b := onPlateau(0, -7)
	c := onPlateau(-6, -7)
	route := []Vec3{a, b, c}
	npc := w.SpawnNpc("Patrol3", patrolDef(route), a, 0, 100)
	var seq []int
	last := -1
	for tick := uint32(100); tick <= 4000; tick++ {
		w.Step(tick, map[uint16]Input{})
		if npc.Npc.routeIndex != last {
			if last >= 0 {
				seq = append(seq, last)
			}
			last = npc.Npc.routeIndex
		}
		if len(seq) >= 7 {
			break
		}
	}
	want := []int{0, 1, 2, 1, 0, 1, 2}
	if fmt.Sprint(seq) != fmt.Sprint(want) {
		t.Fatalf("route index sequence = %v, want %v", seq, want)
	}
}

// TestPatrolRestFacingIsArrivalYaw: after arriving at a point, the resting
// NPC faces the yaw it arrived with (hfsm _rest_yaw = yaw on arrival).
func TestPatrolRestFacingIsArrivalYaw(t *testing.T) {
	w := npcTestWorld()
	a := onPlateau(0, 0)
	b := onPlateau(-8, 0) // west of A → arrival yaw ~ +PI/2
	route := []Vec3{a, b}
	npc := w.SpawnNpc("PatrolYaw", patrolDef(route), a, 0, 100)
	for tick := uint32(100); tick <= 1500; tick++ {
		prev := npc.Npc.State
		w.Step(tick, map[uint16]Input{})
		// The first PATROL→REST happens at A (the first station, where it
		// started, yaw 0); the ARRIVAL at B is the one whose rest heading
		// must be the travel yaw toward b (west → +PI/2).
		if prev == NpcPatrol && npc.Npc.State == NpcRest {
			if horizontalDist(npc.Char.Pos, a) <= NpcArriveDistance+0.3 {
				continue // still at the first station
			}
			if math.Abs(angleDiff(npc.Npc.restYaw, math.Pi/2)) > 0.15 {
				t.Fatalf("restYaw = %.3f, want ~+PI/2 (arrival yaw toward b)", npc.Npc.restYaw)
			}
			if d := horizontalDist(npc.Char.Pos, b); d > NpcArriveDistance+0.3 {
				t.Fatalf("rested %.2f m from b, want at b", d)
			}
			return
		}
	}
	t.Fatal("never arrived at the second point")
}

// TestPatrolThreatReactionAndResumeIndex: a patrolling NPC notices a
// player (PATROL → ALERT → COMBAT), abandons the walk; when the target is
// gone it returns to its post, rests and resumes the route from the
// PRESERVED index.
func TestPatrolThreatReactionAndResumeIndex(t *testing.T) {
	w := npcTestWorld()
	a := onPlateau(0, 0)
	b := onPlateau(0, -6)
	c := onPlateau(0, -14)
	route := []Vec3{a, b, c}
	def := patrolDef(route)
	def.PostRadius = 4 // so losing the target far away forces a RETURN
	npc := w.SpawnNpc("PatrolThreat", def, a, 0, 100)

	// Let it reach B and start toward C (routeIndex = 2).
	var reachedCWalk bool
	for tick := uint32(100); tick <= 3000; tick++ {
		w.Step(tick, map[uint16]Input{})
		if npc.Npc.routeIndex == 2 && npc.Npc.State == NpcPatrol && horizontalDist(npc.Char.Pos, c) < 7.5 {
			reachedCWalk = true
			break
		}
	}
	if !reachedCWalk {
		t.Fatalf("never started walking to C (index=%d state=%v pos=%+v)", npc.Npc.routeIndex, npc.Npc.State, npc.Char.Pos)
	}
	// A player appears in front of the patrolling NPC (it faces -Z toward C).
	player := w.SpawnPlayer("Threat", 1, Vec3{X: npc.Char.Pos.X, Y: 10.2, Z: npc.Char.Pos.Z - 5}, 0, w.Tick+1)
	sawAlert, sawCombat := false, false
	for tick := w.Tick + 1; tick <= w.Tick+240; tick++ {
		w.Step(tick, map[uint16]Input{})
		if npc.Npc.State == NpcAlert {
			sawAlert = true
		}
		if npc.Npc.State == NpcCombat {
			sawCombat = true
			break
		}
	}
	if !sawAlert || !sawCombat {
		t.Fatalf("threat reaction: alert=%v combat=%v (state=%v)", sawAlert, sawCombat, npc.Npc.State)
	}
	if npc.Npc.routeIndex != 2 {
		t.Fatalf("route index changed during combat: %d, want 2", npc.Npc.routeIndex)
	}
	// The target disappears: the NPC loses it and walks home (it is far
	// from the post: PostRadius 4).
	w.RemoveEntity(player.NetID, 0)
	sawReturn := false
	for tick := w.Tick + 1; tick <= w.Tick+3000; tick++ {
		w.Step(tick, map[uint16]Input{})
		if npc.Npc.State == NpcReturn {
			sawReturn = true
		}
		if sawReturn && npc.Npc.State == NpcPatrol {
			// Back at the post, rested, resumed: the preserved index is 2.
			if npc.Npc.routeIndex != 2 {
				t.Fatalf("resumed route index = %d, want the preserved 2", npc.Npc.routeIndex)
			}
			if d := horizontalDist(npc.Char.Pos, a); d > 2.0 {
				t.Fatalf("resumed %.2f m from the post, want at the post", d)
			}
			return
		}
	}
	t.Fatalf("never returned and resumed patrol (state=%v index=%d pos=%+v)", npc.Npc.State, npc.Npc.routeIndex, npc.Char.Pos)
}

// TestPatrolHitEngagesImmediately: damaged while patrolling → COMBAT at
// the next think (the damaged-window path of _react_to_threat).
func TestPatrolHitEngagesImmediately(t *testing.T) {
	w := npcTestWorld()
	a := onPlateau(0, 0)
	b := onPlateau(0, -8)
	npc := w.SpawnNpc("PatrolHit", patrolDef([]Vec3{a, b}), a, 0, 100)
	// Step until it is walking toward B.
	for tick := uint32(100); tick <= 400; tick++ {
		w.Step(tick, map[uint16]Input{})
		if npc.Npc.State == NpcPatrol && horizontalDist(npc.Char.Pos, a) > 0.5 {
			break
		}
	}
	if npc.Npc.State != NpcPatrol {
		t.Fatalf("state = %v, want PATROL", npc.Npc.State)
	}
	// Hit from behind (outside its cone): combat at once, not alert.
	behind := w.SpawnPlayer("Hit", 1, Vec3{X: npc.Char.Pos.X, Y: 10.2, Z: npc.Char.Pos.Z + 6}, 0, w.Tick+1)
	w.applyHit(behind, npc, LightCombo[0], w.Tick+1)
	npc.Npc.nextThinkTick = w.Tick + 2
	npc.Npc.Update(w.Tick+2, npc, w)
	if npc.Npc.State != NpcCombat {
		t.Fatalf("state = %v, want COMBAT after being hit while patrolling", npc.Npc.State)
	}
}

// TestPatrolRespawnRestartsFromFirstPoint: death → respawn at the post
// facing the spawn yaw, route from route[0] again (fresh-brain reset).
func TestPatrolRespawnRestartsFromFirstPoint(t *testing.T) {
	w := npcTestWorld()
	a := onPlateau(0, 0)
	b := onPlateau(0, -7)
	c := onPlateau(6, -7)
	route := []Vec3{a, b, c}
	npc := w.SpawnNpc("PatrolRespawn", patrolDef(route), a, 0, 100)
	// Walk until it has arrived at C's leg (index 2, beyond B).
	for tick := uint32(100); tick <= 4000; tick++ {
		w.Step(tick, map[uint16]Input{})
		if npc.Npc.routeIndex == 2 && npc.Npc.State == NpcPatrol && horizontalDist(npc.Char.Pos, b) > 1.5 {
			break
		}
	}
	if npc.Npc.routeIndex != 2 {
		t.Fatalf("setup: index=%d state=%v", npc.Npc.routeIndex, npc.Npc.State)
	}
	// Kill it.
	npc.Health = 1
	attacker := w.SpawnPlayer("Killer", 1, Vec3{X: npc.Char.Pos.X, Y: 10.2, Z: npc.Char.Pos.Z - 1}, 0, w.Tick+1)
	w.applyHit(attacker, npc, LightCombo[0], w.Tick+1)
	if !npc.Dead {
		t.Fatal("NPC not dead after lethal hit")
	}
	deadAt := w.Tick + 1
	w.RemoveEntity(attacker.NetID, 0)
	// RespawnTicks = 30 → alive at deadAt+30.
	var respawnTick uint32
	for tick := deadAt; tick <= deadAt+200; tick++ {
		w.Step(tick, map[uint16]Input{})
		if !npc.Dead && respawnTick == 0 {
			respawnTick = tick
			break
		}
	}
	if respawnTick != deadAt+30 {
		t.Fatalf("respawn tick = %d, want %d", respawnTick, deadAt+30)
	}
	if npc.Npc.State != NpcRest || npc.Npc.routeIndex != 0 || npc.Npc.routeDir != 1 {
		t.Fatalf("after respawn: state=%v index=%d dir=%d, want REST/0/+1",
			npc.Npc.State, npc.Npc.routeIndex, npc.Npc.routeDir)
	}
	if d := horizontalDist(npc.Char.Pos, a); d > 0.05 {
		t.Fatalf("respawned %.2f m from the post", d)
	}
	// Next: PATROL again, heading to route[0] (A, already there) → advances
	// to 1 → walks to B again.
	sawPatrol := false
	for tick := respawnTick + 1; tick <= respawnTick+600; tick++ {
		w.Step(tick, map[uint16]Input{})
		if npc.Npc.State == NpcPatrol {
			sawPatrol = true
			if npc.Npc.routeIndex == 1 && horizontalDist(npc.Char.Pos, b) < 5 {
				return
			}
		}
	}
	t.Fatalf("after respawn never re-patrolled toward B (sawPatrol=%v index=%d state=%v pos=%+v)",
		sawPatrol, npc.Npc.routeIndex, npc.Npc.State, npc.Char.Pos)
}

// TestPatrolSameSeedReplay: two identical worlds replay the same trace
// (positions, states, yaw, route index) tick by tick.
func TestPatrolSameSeedReplay(t *testing.T) {
	a := onPlateau(0, 0)
	b := onPlateau(0, -8)
	c := onPlateau(-5, -8)
	route := []Vec3{a, b, c}
	w1 := npcTestWorld()
	w2 := npcTestWorld()
	n1 := w1.SpawnNpc("Replay", patrolDef(route), a, 0, 100)
	n2 := w2.SpawnNpc("Replay", patrolDef(route), a, 0, 100)
	for tick := uint32(100); tick <= 3000; tick++ {
		w1.Step(tick, map[uint16]Input{})
		w2.Step(tick, map[uint16]Input{})
		if n1.Char.Pos != n2.Char.Pos || n1.Char.Yaw != n2.Char.Yaw ||
			n1.Npc.State != n2.Npc.State || n1.Npc.routeIndex != n2.Npc.routeIndex {
			t.Fatalf("tick %d diverged: %+v/%v/%d vs %+v/%v/%d", tick,
				n1.Char.Pos, n1.Npc.State, n1.Npc.routeIndex,
				n2.Char.Pos, n2.Npc.State, n2.Npc.routeIndex)
		}
	}
}

// TestPatrolUnreachablePointStuckRecovery: a route point outside the
// arena cannot be reached; after MAX_STUCK consecutive stuck checks the
// NPC gives up on it (bounded recovery): the stuck event is counted and
// the NPC skips the point and rests instead of pushing the wall forever.
func TestPatrolUnreachablePointStuckRecovery(t *testing.T) {
	w := npcTestWorld() // HalfX=20
	a := onPlateau(0, 0)
	unreachable := Vec3{X: 40, Y: 10.2, Z: 0} // outside the arena (x > 20)
	b := onPlateau(0, -6)
	route := []Vec3{a, unreachable, b}
	npc := w.SpawnNpc("Stuck", patrolDef(route), a, 0, 100)
	var recovered uint32
	for tick := uint32(100); tick <= 5000; tick++ {
		w.Step(tick, map[uint16]Input{})
		if w.PatrolStuck() > 0 {
			recovered = tick
			break
		}
	}
	if recovered == 0 {
		t.Fatalf("unreachable point never recovered (stuck=%d state=%v index=%d pos=%+v)",
			w.PatrolStuck(), npc.Npc.State, npc.Npc.routeIndex, npc.Char.Pos)
	}
	if w.PatrolStuck() != 1 {
		t.Fatalf("patrol stuck events = %d, want 1", w.PatrolStuck())
	}
	if npc.Npc.State != NpcRest {
		t.Fatalf("state after recovery = %v, want REST", npc.Npc.State)
	}
	// The unreachable point (index 1) was skipped: the index moved on to 2.
	if npc.Npc.routeIndex != 2 {
		t.Fatalf("route index after recovery = %d, want 2 (skipped the unreachable 1)", npc.Npc.routeIndex)
	}
	// And it does not keep pushing the wall: it rests in place for a while.
	restPos := npc.Char.Pos
	stepWorld(w, recovered+1, recovered+120)
	if d := horizontalDist(npc.Char.Pos, restPos); d > 0.3 {
		t.Fatalf("moved %.2f m during the post-recovery rest", d)
	}
}

// TestFortressGuardsPatrolByPostRole: on the real arena the neutral
// garrison uses the scene posts: the two gate-corner guards (posts 0/1)
// stay put, the two east guards (posts 2/3) walk their routes.
func TestFortressGuardsPatrolByPostRole(t *testing.T) {
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	def := VadoFortDefinition()
	def.ConsolidationSeconds = 1
	site := w.AddFortress(def, VadoFortressLayout(), 0)
	if site == nil {
		t.Fatal("no fort")
	}
	posts := VadoGuardPosts()
	if len(site.guards) != 4 {
		t.Fatalf("guards = %d, want 4", len(site.guards))
	}
	byMarker := map[int]uint16{}
	for id, marker := range site.guards {
		byMarker[marker] = id
	}
	stepWorld(w, 1, 900)
	for marker := 0; marker < 4; marker++ {
		id := byMarker[marker]
		e := w.Entity(id)
		if e == nil {
			t.Fatalf("guard of post %d vanished", marker)
		}
		d := horizontalDist(e.Char.Pos, posts[marker].Pos)
		if marker < 2 {
			if d > 0.05 {
				t.Errorf("fixed post %d guard moved %.2f m (must stay at its post)", marker, d)
			}
		} else if d < 2.0 {
			t.Errorf("patrolling post %d guard only moved %.2f m (must walk its route)", marker, d)
		}
	}
}

// TestFortressOwnerRotationRebuildsGuardsWithRoutes: on an owner change
// the old guards (and their brains/routes/targets) are withdrawn and the
// new owner's garrison comes from the SAME posts with the SAME routes;
// a passive garrison stays statues.
func TestFortressOwnerRotationRebuildsGuardsWithRoutes(t *testing.T) {
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	def := VadoFortDefinition()
	def.ConsolidationSeconds = 1
	site := w.AddFortress(def, VadoFortressLayout(), 0)
	old := map[int]uint16{}
	for id, marker := range site.guards {
		old[marker] = id
	}
	stepWorld(w, 1, 120)

	// Ownership change: retire the neutral garrison and spawn the
	// Vardheim garrison from the same posts (the controller's own sequence:
	// retireDefenders -> spawnGarrison).
	tick := uint32(121)
	site.State.Owner = SideVardheim
	site.State.Phase = PhaseGarrisoned
	w.retireDefenders(site, tick)
	w.spawnGarrison(site, tick, true)
	for marker, id := range old {
		if w.Entity(id) != nil {
			t.Fatalf("old guard of post %d still in the world after rotation", marker)
		}
	}
	if len(site.guards) != 4 {
		t.Fatalf("new garrison guards = %d, want 4", len(site.guards))
	}
	newByMarker := map[int]uint16{}
	for id, marker := range site.guards {
		newByMarker[marker] = id
		e := w.Entity(id)
		if e == nil {
			t.Fatalf("new guard of post %d missing", marker)
		}
		if e.Name != "Garrison Guard" || e.Side != SideVardheim {
			t.Errorf("new guard of post %d = %q side %d, want Garrison Guard / Vardheim", marker, e.Name, e.Side)
		}
		hasRoute := e.Npc != nil && len(e.Npc.route) == 3
		if marker < 2 && hasRoute {
			t.Errorf("post %d must stay a fixed post", marker)
		}
		if marker >= 2 && !hasRoute {
			t.Errorf("post %d must keep its patrol route", marker)
		}
	}
	// The new patrolling guards walk (their routes work for the garrison).
	posts := VadoGuardPosts()
	stepWorld(w, tick+1, tick+900)
	for marker := 2; marker < 4; marker++ {
		e := w.Entity(newByMarker[marker])
		if d := horizontalDist(e.Char.Pos, posts[marker].Pos); d < 2.0 {
			t.Errorf("garrison guard of post %d did not patrol (moved %.2f m)", marker, d)
		}
	}
	// Passive garrison (the -fort-passive-garrison E2E knob): statues.
	w2 := NewWorld(arena)
	pdef := VadoFortDefinition()
	pdef.PassiveDefenders = true
	site2 := w2.AddFortress(pdef, VadoFortressLayout(), 0)
	passiveIDs := make([]uint16, 0, len(site2.guards))
	for id := range site2.guards {
		passiveIDs = append(passiveIDs, id)
	}
	stepWorld(w2, 1, 600)
	for _, id := range passiveIDs {
		e := w2.Entity(id)
		if e == nil {
			t.Fatalf("passive guard %d vanished", id)
		}
		marker := site2.guards[id]
		if d := horizontalDist(e.Char.Pos, posts[marker].Pos); d > 0.05 {
			t.Errorf("passive guard of post %d moved %.2f m (must stay a statue)", marker, d)
		}
	}
}

// TestPatrolRealGeometryNorthSouthRoutes walks the REAL VadoArena routes:
// the north/south guards leave their east posts, reach the yard point,
// climb the ramp to the walkway (y ≈ 13.55), walk along the walkway to the
// far point and bounce back — recording ticks, heights, states and the
// path deviation per leg (M6-3A acceptance).
func TestPatrolRealGeometryNorthSouthRoutes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		route []Vec3
		post  int
	}{
		{"hollow_north", VadoPatrolNorth(), 2},
		{"hollow_south", VadoPatrolSouth(), 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arena, err := VadoArena()
			if err != nil {
				t.Fatal(err)
			}
			w := NewWorld(arena)
			posts := VadoGuardPosts()
			post := posts[tc.post]
			def := HollowGuard()
			def.Route = tc.route
			npc := w.SpawnNpc("Hollow Guard", def, post.Pos, post.Yaw, 0)

			type leg struct {
				from, to   int // route indices (-1 = the post)
				startTick  uint32
				endTick    uint32
				arrivePos  Vec3
				maxDev     float64
				minY, maxY float64
			}
			var legs []leg
			cur := leg{from: -1, to: 0, startTick: 0, arrivePos: post.Pos,
				minY: npc.Char.Pos.Y, maxY: npc.Char.Pos.Y}
			lastIdx := -1
			legStartTick := uint32(0)
			legStartPos := npc.Char.Pos
			// Path deviation: distance from the straight segment
			// legStartPos → goal (horizontal).
			segDev := func(pos, a, b Vec3) float64 {
				ax, az := a.X, a.Z
				bx, bz := b.X, b.Z
				px, pz := pos.X, pos.Z
				dx, dz := bx-ax, bz-az
				l2 := dx*dx + dz*dz
				if l2 < 1e-9 {
					return math.Hypot(px-ax, pz-az)
				}
				t := ((px-ax)*dx + (pz-az)*dz) / l2
				if t < 0 {
					t = 0
				}
				if t > 1 {
					t = 1
				}
				cx, cz := ax+t*dx, az+t*dz
				return math.Hypot(px-cx, pz-cz)
			}
			maxTick := uint32(16000)
			for tick := uint32(1); tick <= maxTick; tick++ {
				w.Step(tick, map[uint16]Input{})
				b := npc.Npc
				if b.State == NpcPatrol && b.routeIndex >= 0 && b.routeIndex < len(tc.route) {
					dev := segDev(npc.Char.Pos, legStartPos, tc.route[b.routeIndex])
					if dev > cur.maxDev {
						cur.maxDev = dev
					}
				}
				if npc.Char.Pos.Y < cur.minY {
					cur.minY = npc.Char.Pos.Y
				}
				if npc.Char.Pos.Y > cur.maxY {
					cur.maxY = npc.Char.Pos.Y
				}
				if b.routeIndex != lastIdx {
					if lastIdx >= 0 {
						cur.endTick = tick
						cur.arrivePos = npc.Char.Pos
						legs = append(legs, cur)
					}
					next := b.routeIndex
					cur = leg{from: lastIdx, to: next, startTick: tick, arrivePos: npc.Char.Pos,
						minY: npc.Char.Pos.Y, maxY: npc.Char.Pos.Y}
					lastIdx = next
					legStartTick = tick
					legStartPos = npc.Char.Pos
				}
				_ = legStartTick
				// Two full bounce cycles: post→P0, P0→P1, P1→P2, P2→P1
				// (reversal), P1→P0, P0→P1 (second ascent after the
				// reversal), P1→P2, P2→P1. The second ascent is the leg
				// that exposed the walkway corner-cut (the guard rested
				// up to ARRIVE_DISTANCE short of P1 and walked straight
				// to P2 off the 2 m walkway; NpcPatrolDepartDistance).
				if len(legs) >= 8 {
					break
				}
			}
			if len(legs) < 8 {
				t.Fatalf("only %d legs completed in %d ticks: %+v (state=%v idx=%d pos=%+v)",
					len(legs), maxTick, legs, npc.Npc.State, npc.Npc.routeIndex, npc.Char.Pos)
			}
			wantSeq := []int{0, 1, 2, 1, 0, 1, 2, 1}
			for i, lg := range legs {
				if lg.to != wantSeq[i] {
					t.Fatalf("leg %d arrived at index %d, want %d", i, lg.to, wantSeq[i])
				}
				d := horizontalDist(lg.arrivePos, tc.route[lg.to])
				if d > NpcArriveDistance+0.35 {
					t.Errorf("leg %d arrived %.2f m from point %d (%+v vs %+v)",
						i, d, lg.to, lg.arrivePos, tc.route[lg.to])
				}
				if i > 0 && lg.maxDev > 1.6 {
					t.Errorf("leg %d deviated %.2f m from the straight segment", i, lg.maxDev)
				}
				switch lg.to {
				case 1, 2:
					// every arrival at a walkway point (P1 ramp top, P2
					// walkway end) is at the walkway height
					if math.Abs(lg.arrivePos.Y-13.55) > 0.35 {
						t.Errorf("leg %d walkway arrival y = %.3f, want ~13.55", i, lg.arrivePos.Y)
					}
				}
				switch i {
				case 2, 3, 6, 7:
					// walkway legs: the body stays on the walkway (top 13.55)
					if lg.maxY > 14.2 || lg.minY < 13.0 {
						t.Errorf("walkway leg %d y range [%.2f, %.2f], want ~13.55", i, lg.minY, lg.maxY)
					}
				case 1, 5:
					// ascent legs on the ramp: from the yard to the top
					if lg.minY > 10.7 || lg.maxY < 13.3 || lg.maxY > 14.2 {
						t.Errorf("ramp ascent leg %d y range [%.2f, %.2f], want 10.2..13.55", i, lg.minY, lg.maxY)
					}
				case 4:
					// descent leg on the ramp: from the top back to the yard
					if lg.maxY < 13.3 || lg.minY > 10.6 || lg.minY < 10.0 {
						t.Errorf("ramp descent leg %d y range [%.2f, %.2f], want 13.55..10.2", i, lg.minY, lg.maxY)
					}
				}
			}
			if w.PatrolStuck() != 0 {
				t.Errorf("stuck events = %d, want 0 on the real routes", w.PatrolStuck())
			}
			for i, lg := range legs {
				t.Logf("%s leg %d: %d→%d %d ticks (arrive tick %d) pos=(%.2f, %.2f, %.2f) maxDev=%.2f y=[%.2f,%.2f]",
					tc.name, i, lg.from, lg.to, lg.endTick-lg.startTick, lg.endTick,
					lg.arrivePos.X, lg.arrivePos.Y, lg.arrivePos.Z, lg.maxDev, lg.minY, lg.maxY)
			}
		})
	}
}

func angleDiff(a, b float64) float64 {
	d := math.Mod(a-b+math.Pi, 2*math.Pi)
	if d < 0 {
		d += 2 * math.Pi
	}
	return d - math.Pi
}

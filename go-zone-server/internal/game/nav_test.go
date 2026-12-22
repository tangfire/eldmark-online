package game

import (
	"math"
	"testing"
	"time"
)

// M6-3B: navigation unit tests on the real VadoArena geometry.

func vadoNavWorld(t *testing.T) *World {
	t.Helper()
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	return NewWorld(arena)
}

// pathWalkable asserts every consecutive segment of a path passes the same
// straight-line walk check the steering uses (floor continuity + capsule +
// gate) and that no grid step exceeds the step limit.
func pathWalkable(t *testing.T, w *World, path []Vec3, realm int) {
	t.Helper()
	g := w.Arena.Geometry
	ng := g.nav()
	gate := w.gateBlocker()
	ng.mu.Lock()
	defer ng.mu.Unlock()
	for i := 0; i+1 < len(path); i++ {
		dist := horizontalDist(path[i], path[i+1])
		if d := math.Abs(path[i+1].Y - path[i].Y); d > NpcNavMaxStep*math.Max(1.0, dist) {
			t.Fatalf("path segment %d→%d climbs %.2f m over %.2f m (%v → %v)",
				i, i+1, d, dist, path[i], path[i+1])
		}
		if !ng.walkCheck(path[i], path[i+1], realm, gate) {
			t.Fatalf("path segment %d→%d is not walkable: %v → %v", i, i+1, path[i], path[i+1])
		}
	}
}

// TestNavLayersAndRampSide: the ramp is a separate surface layer; the yard
// next to the ramp side has no edge onto the ramp (the capsule at the lower
// height is blocked by the slab), and the straight line across it is not
// walkable.
func TestNavLayersAndRampSide(t *testing.T) {
	w := vadoNavWorld(t)
	ng := w.Arena.Geometry.nav()
	ng.mu.Lock()
	defer ng.mu.Unlock()

	layersAt := func(x, z float64) []float64 {
		c := ng.cell(int(math.Floor(x)), int(math.Floor(z)))
		out := make([]float64, 0, len(c.layers))
		for _, l := range c.layers {
			out = append(out, l.y)
		}
		return out
	}
	// yard cell next to the north ramp (x 5.5, z -11.5): ground only
	yard := layersAt(5.5, -11.5)
	if len(yard) != 1 || math.Abs(yard[0]-10.2) > 0.15 {
		t.Fatalf("yard cell (5.5,-11.5) layers = %v, want [~10.2]", yard)
	}
	// ramp cell (6.5,-11.5): the ramp surface only (~10.5); the yard under
	// the low ramp slab has no capsule-height clearance and is not a layer
	ramp := layersAt(6.5, -11.5)
	if len(ramp) != 1 || ramp[0] < 10.3 || ramp[0] > 10.7 {
		t.Fatalf("ramp cell (6.5,-11.5) layers = %v, want [~10.5] (no yard layer under the low slab)", ramp)
	}
	// under the high part of the ramp the yard has clearance: two layers
	underHigh := layersAt(6.5, -16.5)
	if len(underHigh) != 2 || underHigh[0] > 10.5 || underHigh[1] < 12.8 {
		t.Fatalf("under high ramp (6.5,-16.5) layers = %v, want [~10.2, ~13.1]", underHigh)
	}
	// walkway cell under/over the north walkway (7.5,-18.5): ground + walkway top
	walk := layersAt(7.5, -18.5)
	if len(walk) != 2 || math.Abs(walk[1]-13.55) > 0.15 {
		t.Fatalf("walkway cell (7.5,-18.5) layers = %v, want [ground, ~13.55]", walk)
	}
	// no edge from the yard cell east onto the ramp (dir 0 = +x)
	if m, _ := ng.layerMask(5, -12, 0, 0); m != 0 {
		t.Fatalf("yard cell (5,-12) has an edge east onto the ramp side (mask %08b)", m)
	}
	// and the straight line across the ramp side is rejected
	if ng.walkCheck(Vec3{X: 5.3, Y: 10.24, Z: -12}, Vec3{X: 12, Y: 10.25, Z: -12}, 0, nil) {
		t.Fatal("walkCheck accepted the straight line across RampaNorte")
	}
	// a diagonal that enters the ramp slab from the side (not from its
	// foot) is rejected: the floor would have to jump 0.25 m in 0.1 m
	if ng.walkCheck(Vec3{X: 8.5, Y: 10.26, Z: -10.5}, Vec3{X: 7.5, Y: 10.99, Z: -12.5}, 0, nil) {
		t.Fatal("walkCheck accepted a diagonal entry onto the ramp side")
	}
	// headroom: the yard under the low ramp slab is blocked for the capsule,
	// the yard under the walkway (3.3 m headroom) is free
	if bl, _ := ng.idx.capsuleAt(Vec3{X: 7.5, Y: 10.2, Z: -14.5}); !bl {
		t.Fatal("capsuleAt did not block the yard under the low ramp slab (no headroom)")
	}
	if bl, _ := ng.idx.capsuleAt(Vec3{X: 7.5, Y: 10.2, Z: -18.5}); bl {
		t.Fatal("capsuleAt blocked the yard under the walkway (3.3 m headroom)")
	}
}

// TestNavPathAroundRamp: the forced-start path walks around the ramp (every
// segment walkable) instead of through it.
func TestNavPathAroundRamp(t *testing.T) {
	w := vadoNavWorld(t)
	from := Vec3{X: 5.3, Y: 10.24, Z: -12}
	to := Vec3{X: 12, Y: 10.25, Z: -12}
	path := w.NavPath(from, to, 0)
	if len(path) < 2 {
		t.Fatalf("no path around the ramp: %v (failures=%d)", path, w.NavFailures())
	}
	if w.NavFailures() != 0 {
		t.Fatalf("nav failures = %d, want 0", w.NavFailures())
	}
	pathWalkable(t, w, path, 0)
	if horizontalDist(path[0], from) > NpcNavStartSnap || horizontalDist(path[len(path)-1], to) > NpcNavGoalSnap {
		t.Fatalf("path endpoints %v .. %v do not match %v .. %v", path[0], path[len(path)-1], from, to)
	}
	// the path must not stay on the west side: it reaches the post area
	if horizontalDist(path[len(path)-1], to) > 1.2 {
		t.Fatalf("path ends %.2f m from the post", horizontalDist(path[len(path)-1], to))
	}
}

// TestNavPathToWalkwayUsesRamp: from the yard post to the far walkway end
// the path climbs the ramp (heights from the yard to the walkway top) and
// stays on the walkway; every segment is walkable.
func TestNavPathToWalkwayUsesRamp(t *testing.T) {
	w := vadoNavWorld(t)
	post := VadoGuardPosts()[2].Pos
	p2 := VadoPatrolNorth()[2]
	path := w.NavPath(post, p2, 0)
	if len(path) < 3 {
		t.Fatalf("path post→P2 too short: %v", path)
	}
	if w.NavFailures() != 0 {
		t.Fatalf("nav failures = %d, want 0", w.NavFailures())
	}
	pathWalkable(t, w, path, 0)
	minY, maxY := math.Inf(1), math.Inf(-1)
	rampBandNodes := 0
	for _, p := range path {
		if p.Y < minY {
			minY = p.Y
		}
		if p.Y > maxY {
			maxY = p.Y
		}
		if p.Y > 10.8 && p.Y < 13.3 { // on the ramp slope (between yard and walkway)
			rampBandNodes++
		}
	}
	if minY > 10.5 || maxY < 13.4 {
		t.Fatalf("path heights [%.2f, %.2f] do not climb from the yard to the walkway", minY, maxY)
	}
	if rampBandNodes < 1 {
		t.Fatalf("path climbs without a ramp node (%d nodes on the ramp band): %v", rampBandNodes, path)
	}
	if horizontalDist(path[len(path)-1], p2) > 1.2 {
		t.Fatalf("path ends %.2f m from P2", horizontalDist(path[len(path)-1], p2))
	}
}

// TestNavKeepWallsNotCrossableFromOutside: the keep's one-sided walls block
// the nav from outside (the spawn is inside; an outside NPC cannot path in).
func TestNavKeepWallsNotCrossableFromOutside(t *testing.T) {
	w := vadoNavWorld(t)
	ng := w.Arena.Geometry.nav()
	ng.mu.Lock()
	blocked := ng.walkCheck(Vec3{X: 0, Y: 10.2, Z: -10}, Vec3{X: 0, Y: 10.2, Z: 0}, 0, nil)
	ng.mu.Unlock()
	if blocked {
		t.Fatal("walkCheck accepted a straight line through the keep's north wall")
	}
	from := Vec3{X: 0, Y: 10.2, Z: -10}
	to := Vec3{X: 0, Y: 10.2, Z: 0} // inside the keep room
	path := w.NavPath(from, to, 0)
	if w.NavFailures() == 0 {
		t.Fatalf("goal inside the keep was reached from outside: %v", path)
	}
	for _, p := range path {
		if math.Abs(p.X) < 4.2 && math.Abs(p.Z) < 4.2 {
			t.Fatalf("path entered the keep interior from outside: %v", path)
		}
	}
}

// TestNavGateRealmFiltering: the realm gate box filters paths by owner /
// broken / realm, and a gate state change is picked up by the next search.
func TestNavGateRealmFiltering(t *testing.T) {
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	inside := Vec3{X: -17, Y: 10.25, Z: 0}
	outside := Vec3{X: -24, Y: 10.25, Z: 0}
	run := func(owner int, broken bool, realm int) (int, uint64, []Vec3) {
		w := NewWorld(arena)
		w.AddFortress(VadoFortDefinition(), VadoFortressLayout(), 0)
		site := w.Fortress(VadoFortID)
		site.State.Owner = owner
		if broken {
			site.State.GateHealth = 0
		}
		path := w.NavPath(inside, outside, realm)
		return len(path), w.NavFailures(), path
	}
	reachesOutside := func(path []Vec3) bool {
		return len(path) > 0 && horizontalDist(path[len(path)-1], outside) <= NpcNavGoalSnap
	}
	// neutral closed: the Hollow (realm 0) passes, realms are blocked
	if n, fails, path := run(0, false, 0); fails != 0 || !reachesOutside(path) {
		t.Errorf("neutral realm0: len=%d fails=%d reaches=%v, want pass", n, fails, reachesOutside(path))
	}
	if _, fails, path := run(0, false, 1); fails == 0 || reachesOutside(path) {
		t.Errorf("neutral realm1: fails=%d reaches=%v, want blocked", fails, reachesOutside(path))
	}
	// owner 1: realm 1 passes, realm 2 blocked
	if _, fails, path := run(1, false, 1); fails != 0 || !reachesOutside(path) {
		t.Errorf("owner1 realm1: fails=%d reaches=%v, want pass", fails, reachesOutside(path))
	}
	if _, fails, path := run(1, false, 2); fails == 0 || reachesOutside(path) {
		t.Errorf("owner1 realm2: fails=%d reaches=%v, want blocked", fails, reachesOutside(path))
	}
	// broken: open to every realm
	if _, fails, path := run(1, true, 2); fails != 0 || !reachesOutside(path) {
		t.Errorf("broken realm2: fails=%d reaches=%v, want pass", fails, reachesOutside(path))
	}
}

// TestNavDeterministic: identical inputs produce identical paths (fresh
// worlds and repeated searches on a warm cache).
func TestNavDeterministic(t *testing.T) {
	from := Vec3{X: 5.3, Y: 10.24, Z: -12}
	to := Vec3{X: 12, Y: 10.25, Z: -12}
	to2 := VadoPatrolNorth()[2]
	w1 := vadoNavWorld(t)
	w2 := vadoNavWorld(t)
	for _, tc := range []struct{ a, b Vec3 }{{from, to}, {VadoGuardPosts()[2].Pos, to2}} {
		p1 := w1.NavPath(tc.a, tc.b, 0)
		p2 := w2.NavPath(tc.a, tc.b, 0)
		if len(p1) == 0 || len(p1) != len(p2) {
			t.Fatalf("paths differ in length: %d vs %d", len(p1), len(p2))
		}
		for i := range p1 {
			if p1[i] != p2[i] {
				t.Fatalf("path node %d differs: %v vs %v", i, p1[i], p2[i])
			}
		}
		// warm repeat
		p3 := w1.NavPath(tc.a, tc.b, 0)
		if len(p3) != len(p1) {
			t.Fatalf("warm repeat differs: %d vs %d", len(p3), len(p1))
		}
		for i := range p1 {
			if p1[i] != p3[i] {
				t.Fatalf("warm repeat node %d differs: %v vs %v", i, p1[i], p3[i])
			}
		}
	}
}

// TestNavSearchBudgetAndCost: a search is bounded and cheap enough for the
// 60 Hz tick; logs the per-search wall time (single-search samples, not
// batch averages) and the counter accounting.
func TestNavSearchBudgetAndCost(t *testing.T) {
	w := vadoNavWorld(t)
	routes := [][2]Vec3{
		{{X: 5.3, Y: 10.24, Z: -12}, {X: 12, Y: 10.25, Z: -12}},
		{VadoGuardPosts()[2].Pos, VadoPatrolNorth()[2]},
		{VadoGuardPosts()[3].Pos, VadoPatrolSouth()[2]},
		{{X: 5.3, Y: 10.24, Z: 12}, {X: 12, Y: 10.25, Z: 12}},
		{{X: 0, Y: 10.2, Z: -10}, {X: 0, Y: 10.2, Z: 0}}, // unreachable (keep)
	}
	// cold start: the first search builds the tiles along its corridor (the
	// grid is shared per geometry, so report the deltas built by this search)
	t0, c0, e0 := w.Arena.Geometry.NavStats()
	cold0 := monotonicNanos()
	coldPath := w.NavPath(routes[1][0], routes[1][1], 0)
	coldUs := float64(monotonicNanos()-cold0) / 1000.0
	ct, cc, ce := w.Arena.Geometry.NavStats()
	if len(coldPath) == 0 {
		t.Fatal("cold search returned no path")
	}
	t.Logf("nav search cold: %.1f µs (built this search: tiles=%d cells=%d edges=%d; cumulative tiles=%d)",
		coldUs, ct-t0, cc-c0, ce-e0, ct)
	// warm the remaining tiles
	for _, r := range routes[:4] {
		w.NavPath(r[0], r[1], 0)
	}
	var samples []float64
	const reps = 25
	for i := 0; i < reps; i++ {
		for _, r := range routes[:4] {
			before := w.NavSearchNanos()
			p := w.NavPath(r[0], r[1], 0)
			if len(p) == 0 {
				t.Fatalf("route %v→%v returned no path", r[0], r[1])
			}
			samples = append(samples, float64(w.NavSearchNanos()-before)/1000.0)
		}
	}
	// unreachable increments the failure counter
	beforeFail := w.NavFailures()
	w.NavPath(routes[4][0], routes[4][1], 0)
	if w.NavFailures() != beforeFail+1 {
		t.Fatalf("unreachable goal did not count a failure (%d → %d)", beforeFail, w.NavFailures())
	}
	if w.NavSearches() != uint64(reps*4+6) {
		t.Fatalf("searches = %d, want %d", w.NavSearches(), reps*4+6)
	}
	sortFloats(samples)
	avg, p95, mx := 0.0, 0.0, samples[len(samples)-1]
	for _, s := range samples {
		avg += s
	}
	avg /= float64(len(samples))
	p50 := samples[len(samples)/2]
	p95 = samples[int(0.95*float64(len(samples)))]
	t.Logf("nav search warm: n=%d zeros=%d avg=%.1f µs p50=%.1f p95=%.1f max=%.1f µs (single-search wall time, monotonicNanos)",
		len(samples), w.NavSearchZeroSamples(), avg, p50, p95, mx)
	if z := w.NavSearchZeroSamples(); z != 0 {
		t.Errorf("nav search zero-clock samples = %d, want 0 with the high-resolution timer", z)
	}
	// The wall-time budget is a release-build measure: -race instruments
	// every memory access (~4-6x slower), so the behavior assertions above
	// still run but the timing budget is reported only.
	if raceEnabled {
		t.Logf("nav search timing budget skipped under -race (avg %.1f µs, max %.1f µs instrumented)", avg, mx)
	} else {
		if avg > 2000 || mx > 8000 {
			t.Errorf("nav search too slow: avg %.1f µs max %.1f µs (budget avg 2000 / max 8000 µs)", avg, mx)
		}
		if coldUs > 20000 {
			t.Errorf("cold nav search %.1f µs exceeds 20 ms", coldUs)
		}
	}
}

func sortFloats(a []float64) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

// TestNpcChaseAroundRampAndReturn: the north guard at its post chases a
// player standing on the west side of RampaNorte: the straight line is
// blocked, so the chase goes around the ramp (nav), the leash ends the
// chase, the guard walks home and resumes its patrol — no stuck, no forced
// reset, no jump.
func TestNpcChaseAroundRampAndReturn(t *testing.T) {
	w := vadoNavWorld(t)
	post := VadoGuardPosts()[2]
	def := HollowGuard()
	def.Route = post.Route
	e := w.SpawnNpc("Hollow Guard", def, post.Pos, post.Yaw, 0)
	pl := w.SpawnPlayer("P", 1, Vec3{X: -3, Y: 10.2, Z: -12}, 0, 1)
	minDist := math.Inf(1)
	stuckMax := 0
	jumps := 0
	homeArrivals := 0
	resumed := false
	leftHome := false
	var homePos = post.Pos
	for tick := uint32(1); tick <= 2400; tick++ {
		before, st := e.Char.Pos, e.Npc.State
		w.Step(tick, map[uint16]Input{})
		after := e.Char.Pos
		if math.Hypot(after.X-before.X, after.Z-before.Z) > 0.5 {
			jumps++
			t.Logf("tick=%d jump from %v to %v state=%d", tick, before, after, st)
		}
		if e.Npc.State == NpcCombat {
			if d := horizontalDist(e.Char.Pos, pl.Char.Pos); d < minDist {
				minDist = d
			}
		}
		if e.Npc.stuckCount > stuckMax {
			stuckMax = e.Npc.stuckCount
		}
		near := horizontalDist(e.Char.Pos, homePos) <= 1.5
		if near && st != NpcRest && e.Npc.State == NpcRest {
			homeArrivals++
		}
		if near {
			if homeArrivals > 0 && e.Npc.State == NpcPatrol {
				leftHome = true
			}
		}
	}
	resumed = leftHome
	if jumps > 0 || w.NpcTeleports() != 0 {
		t.Errorf("jumps=%d teleports=%d, want 0", jumps, w.NpcTeleports())
	}
	if stuckMax >= NpcMaxStuck || w.PatrolStuck() != 0 {
		t.Errorf("stuckMax=%d patrolStuck=%d, want < %d and 0", stuckMax, w.PatrolStuck(), NpcMaxStuck)
	}
	if minDist > 4.0 {
		t.Errorf("the guard never got within 4 m of the player around the ramp (min %.2f m)", minDist)
	}
	if homeArrivals == 0 {
		t.Errorf("the guard never walked home after the chase")
	}
	if !resumed {
		t.Errorf("the guard did not resume its patrol after returning home")
	}
	if w.NavSearches() == 0 || w.NavFailures() != 0 {
		t.Errorf("nav searches=%d failures=%d, want > 0 and 0", w.NavSearches(), w.NavFailures())
	}
	if w.NavReplans() == 0 {
		t.Errorf("nav replans = 0, want > 0 (moving target / repath cadence)")
	}
	t.Logf("chase around ramp: minDist=%.2f homeArrivals=%d resumed=%v searches=%d replans=%d failures=%d teleports=%d",
		minDist, homeArrivals, resumed, w.NavSearches(), w.NavReplans(), w.NavFailures(), w.NpcTeleports())
}

// TestNpcReturnThroughGateAfterBreak: a realm-2 guard standing inside the
// fort whose post is outside cannot pass the neutral-closed gate (bounded
// recovery only); once the gate is broken mid-return the next steer sees
// the gate change, replans through the gate and walks home without a
// forced reset.
func TestNpcReturnThroughGateAfterBreak(t *testing.T) {
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	w.AddFortress(VadoFortDefinition(), VadoFortressLayout(), 0)
	site := w.Fortress(VadoFortID)
	def := GarrisonGuard()
	def.Route = nil
	post := Vec3{X: -24, Y: 10.22, Z: 0}
	e := w.SpawnNpc("Garrison Guard", def, post, 0, 0)
	e.Side = 2
	e.Char.Pos = Vec3{X: -17, Y: 10.2, Z: 0}
	e.Npc.beginReturn(1, w)
	// blocked for the first 150 ticks (neutral gate blocks realm 2)
	broken := false
	arrivedTick := uint32(0)
	for tick := uint32(1); tick <= 900; tick++ {
		if tick == 150 {
			site.State.GateHealth = 0 // broken: open to everyone
			broken = true
		}
		before := e.Char.Pos
		w.Step(tick, map[uint16]Input{})
		if d := horizontalDist(before, e.Char.Pos); d > 0.5 {
			t.Errorf("tick %d jump %.2f m (%v → %v)", tick, d, before, e.Char.Pos)
		}
		if arrivedTick == 0 && horizontalDist(e.Char.Pos, post) <= 1.5 && e.Npc.State != NpcReturn {
			arrivedTick = tick
		}
	}
	if !broken || arrivedTick == 0 {
		t.Fatalf("the guard did not walk home after the gate broke (pos=%v state=%v)", e.Char.Pos, e.Npc.State)
	}
	if w.NpcTeleports() != 0 {
		t.Fatalf("forced resets = %d, want 0 (the opened gate path must be walked)", w.NpcTeleports())
	}
	if w.NavReplans() == 0 {
		t.Errorf("nav replans = 0, want > 0 (the gate state change must force a repath)")
	}
	t.Logf("gate break return: arrived tick %d, searches=%d replans=%d", arrivedTick, w.NavSearches(), w.NavReplans())
}

// TestNpcRespawnAndStuckClearPath: respawn resets the brain path and the
// patrol restarts from the first route point; a stuck check invalidates the
// path so the next steer replans.
func TestNpcRespawnAndStuckClearPath(t *testing.T) {
	w := vadoNavWorld(t)
	post := VadoGuardPosts()[2]
	def := HollowGuard()
	def.Route = post.Route
	def.RespawnTicks = 30
	e := w.SpawnNpc("Hollow Guard", def, post.Pos, post.Yaw, 0)
	// run until the guard holds a path (patrol leg post→P0 is 7 m > DIRECT)
	gotPath := false
	for tick := uint32(1); tick <= 200 && !gotPath; tick++ {
		w.Step(tick, map[uint16]Input{})
		gotPath = len(e.Npc.path) > 0
	}
	if !gotPath {
		t.Fatal("the patrolling guard never acquired a navigation path")
	}
	// kill it: respawn clears the path and restarts at route[0]
	e.Health = 1
	e.LastDamagedTick = 0
	// apply a lethal hit through the public combat path: a player swing is
	// slow; use applyHit directly (same function the combat resolution calls)
	pl := w.SpawnPlayer("Killer", 1, Vec3{X: post.Pos.X - 1, Y: 10.2, Z: post.Pos.Z}, 0, 0)
	atk := &AttackDef{BaseDamage: 500}
	w.applyHit(pl, e, atk, 200)
	if !e.Dead {
		t.Fatal("the guard did not die")
	}
	if len(e.Npc.path) != 0 || e.Npc.pathHasGate {
		t.Fatalf("path not cleared on death: %v", e.Npc.path)
	}
	// respawn (RespawnTicks=30 → at tick 230) and check the fresh brain
	for tick := uint32(201); tick <= 260 && e.Dead; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	if e.Dead {
		t.Fatal("the guard did not respawn")
	}
	if len(e.Npc.path) != 0 || e.Npc.routeIndex != 0 || e.Npc.routeDir != 1 {
		t.Fatalf("respawn did not reset the brain: path=%v index=%d dir=%d", e.Npc.path, e.Npc.routeIndex, e.Npc.routeDir)
	}
	// stuck check: a brain holding a path that stops moving loses it
	e.Npc.path = []Vec3{{X: 1, Y: 10.2, Z: 1}, {X: 2, Y: 10.2, Z: 2}}
	e.Npc.pathHasGate = true
	e.Npc.wantsMove = true
	e.Npc.stuckTick = 0
	e.Npc.stuckRef = e.Char.Pos
	e.Npc.checkStuck(90, e.Char.Pos, w)
	if len(e.Npc.path) != 0 || e.Npc.stuckCount != 1 {
		t.Fatalf("stuck check did not invalidate the path: path=%v stuck=%d", e.Npc.path, e.Npc.stuckCount)
	}
	_ = time.Now
}

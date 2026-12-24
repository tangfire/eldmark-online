package game

import "testing"

// M7-04 §B bounded nav-failure backoff: repeated failed searches for the
// same goal/gate are not re-run on every think; target landing/floor change,
// goal movement and gate changes retry immediately; a successful search
// clears the backoff and normal chase is unchanged.

func TestNavFailureBackoffGoalSnapLandingRetry(t *testing.T) {
	w := vadoNavWorld(t)
	post := VadoGuardPosts()[2]
	pos := Vec3{X: 7.5, Y: 10.24, Z: -18.5}
	e := newCrossFloorGuard(t, w, post, pos)
	b := e.Npc
	// Target mid-air 1.1 m above the yard floor: outside the same-floor
	// snap tolerance, so the first navigation search fails goal_snap.
	goalAir := Vec3{X: 1.5, Y: 11.3, Z: -12.0}
	goalLanded := Vec3{X: 1.5, Y: 10.2, Z: -12.0}
	s0, f0 := w.NavSearches(), w.NavFailures()
	wp := b.steer(goalAir, pos, 1, e, w)
	if w.NavSearches() != s0+1 || w.NavFailures() != f0+1 {
		t.Fatalf("airborne search: searches %d→%d failures %d→%d, want one failed search",
			s0, w.NavSearches(), f0, w.NavFailures())
	}
	if b.navFailReason != NavFailGoalSnap {
		t.Fatalf("reason=%v, want goal_snap_failed", b.navFailReason)
	}
	if wp != goalAir && distance3(wp, goalAir) > 1e-9 {
		t.Fatalf("airborne fallback waypoint=%v, want goal directly", wp)
	}
	// Same airborne goal within the bounded backoff: no new search.
	for i, tick := range []uint32{7, 13, 19} {
		before := w.NavSearches()
		_ = b.steer(goalAir, pos, tick, e, w)
		if w.NavSearches() != before {
			t.Fatalf("tick %d searched during backoff (%d→%d)", tick, before, w.NavSearches())
		}
		if w.NavFailBackoffs() != uint64(i+1) {
			t.Fatalf("tick %d backoffs=%d, want %d", tick, w.NavFailBackoffs(), i+1)
		}
	}
	// Target lands (vertical change 1.1 m > NpcSameFloorTol, total goal move
	// < NpcRepathGoalDistance): the retry must happen immediately.
	before := w.NavSearches()
	_ = b.steer(goalLanded, pos, 25, e, w)
	if w.NavSearches() != before+1 {
		t.Fatalf("landing did not retry immediately: searches %d→%d", before, w.NavSearches())
	}
	if b.navFailActive {
		t.Fatalf("successful landed search left backoff active (reason=%v)", b.navFailReason)
	}
	if len(b.path) == 0 {
		t.Fatalf("landed target did not produce a navigation path")
	}
}

func TestNavFailureBackoffBudgetBoundedAndRecovery(t *testing.T) {
	w := vadoNavWorld(t)
	post := VadoGuardPosts()[2]
	// A target on the centre keep's isolated nav component (known unreachable
	// from outside; replay evidence in TestNavFailureReplay): the bounded A*
	// exhausts its 4096-expansion budget and returns a partial path.
	pos := Vec3{X: -0.9605848353545101, Y: 10.197233976616529, Z: -6.940971122235916}
	goal := Vec3{X: 0.3749692022860323, Y: 10.20037953745854, Z: -3.7545066608261637}
	e := newCrossFloorGuard(t, w, post, pos)
	b := e.Npc
	s0, f0 := w.NavSearches(), w.NavFailures()
	_ = b.steer(goal, pos, 1, e, w)
	if w.NavSearches() != s0+1 || w.NavFailures() != f0+1 {
		t.Fatalf("unreachable target: searches %d→%d failures %d→%d, want one failed search",
			s0, w.NavSearches(), f0, w.NavFailures())
	}
	if !b.navFailActive || (b.navFailReason != NavFailBudget && b.navFailReason != NavFailUnreachable) {
		t.Fatalf("backoff active=%v reason=%v, want budget or unreachable", b.navFailActive, b.navFailReason)
	}
	if len(b.path) == 0 {
		t.Fatalf("budget failure should keep the partial path for steering")
	}
	if len(b.path) > 0 {
		// Simulate the NPC having reached the closest reachable point of the
		// partial path: the next steer needs a replan (path ended short).
		b.path = b.path[:1]
		b.pathIndex = 0
	} else {
		t.Fatalf("budget failure returned no partial path")
	}
	for i, tick := range []uint32{7, 13, 19} {
		before := w.NavSearches()
		_ = b.steer(goal, pos, tick, e, w)
		if w.NavSearches() != before {
			t.Fatalf("tick %d searched during budget backoff (%d→%d)", tick, before, w.NavSearches())
		}
		if w.NavFailBackoffs() != uint64(i+1) {
			t.Fatalf("tick %d backoffs=%d, want %d", tick, w.NavFailBackoffs(), i+1)
		}
		if len(b.path) != 1 {
			t.Fatalf("tick %d backoff dropped the partial path (len=%d)", tick, len(b.path))
		}
	}
	// Bounded wait expires: the retry runs at navFailUntil and fails again
	// (or succeeds if the target moved into reach), re-arming the wait.
	until := b.navFailUntil
	before := w.NavSearches()
	_ = b.steer(goal, pos, until, e, w)
	if w.NavSearches() != before+1 {
		t.Fatalf("retry at navFailUntil=%d did not search (%d→%d)", until, before, w.NavSearches())
	}
	if b.navFailActive && b.navFailUntil <= until {
		t.Fatalf("retry did not re-arm a bounded wait: until=%d old=%d", b.navFailUntil, until)
	}
	// Target moves to open ground > NpcRepathGoalDistance away: immediate
	// search, success clears the backoff, and normal steering follows it.
	if len(b.path) > 0 {
		b.path = b.path[:1]
		b.pathIndex = 0
	}
	openGoal := Vec3{X: 8.0, Y: 10.2, Z: -12.0}
	beforeFails := w.NavFailures()
	before = w.NavSearches()
	_ = b.steer(openGoal, pos, until+1, e, w)
	if w.NavSearches() != before+1 {
		t.Fatalf("moved target did not retry immediately: searches %d→%d", before, w.NavSearches())
	}
	if w.NavFailures() != beforeFails || b.navFailActive {
		t.Fatalf("reachable target failed: failures %d→%d active=%v", beforeFails, w.NavFailures(), b.navFailActive)
	}
	if len(b.path) == 0 {
		t.Fatalf("reachable target produced no path")
	}
	// Once a path exists for the same goal, normal steering does not search.
	before = w.NavSearches()
	_ = b.steer(openGoal, pos, until+7, e, w)
	if w.NavSearches() != before {
		t.Fatalf("normal chase re-searched with a valid path (%d→%d)", before, w.NavSearches())
	}
}

func TestNavFailureBackoffGateChangeRetriesImmediately(t *testing.T) {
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
	inside := Vec3{X: -17, Y: 10.2, Z: 0}
	outside := Vec3{X: -24, Y: 10.25, Z: 0}
	e.Char.Pos = inside
	b := e.Npc
	s0 := w.NavSearches()
	_ = b.steer(outside, inside, 1, e, w)
	if w.NavSearches() != s0+1 {
		t.Fatalf("closed-gate search did not run (searches %d→%d)", s0, w.NavSearches())
	}
	if !b.navFailActive {
		t.Fatalf("closed-gate realm2 search should fail and arm backoff")
	}
	// Break the gate: the gate state changes, so the next steer must search
	// immediately even inside the backoff window and now reach the outside.
	site.State.GateHealth = 0
	before := w.NavSearches()
	backoffsBefore := w.NavFailBackoffs()
	_ = b.steer(outside, inside, 7, e, w)
	if w.NavSearches() != before+1 {
		t.Fatalf("gate break did not retry immediately: searches %d→%d", before, w.NavSearches())
	}
	if w.NavFailBackoffs() != backoffsBefore {
		t.Fatalf("gate break was skipped by backoff")
	}
	if b.navFailActive {
		t.Fatalf("open gate search failed (reason=%v)", b.navFailReason)
	}
	if len(b.path) == 0 || horizontalDist(b.path[len(b.path)-1], outside) > NpcNavGoalSnap {
		t.Fatalf("open gate path did not reach outside: len=%d", len(b.path))
	}
}

func TestNavFailureBackoffBoundedRetryFrequency(t *testing.T) {
	w := vadoNavWorld(t)
	post := VadoGuardPosts()[2]
	pos := Vec3{X: 7.5, Y: 10.24, Z: -18.5}
	e := newCrossFloorGuard(t, w, post, pos)
	b := e.Npc
	goalAir := Vec3{X: 1.5, Y: 11.3, Z: -12.0}
	searches0 := w.NavSearches()
	thinks := 0
	for tick := uint32(1); tick <= 360; tick += NpcThinkIntervalTicks {
		thinks++
		_ = b.steer(goalAir, pos, tick, e, w)
	}
	searches := w.NavSearches() - searches0
	if searches < 1 {
		t.Fatalf("no search at all in %d thinks", thinks)
	}
	if searches > 14 {
		t.Fatalf("bounded backoff ran %d searches in %d thinks (want <= 14)", searches, thinks)
	}
	if w.NavFailBackoffs() < uint64(thinks-14) {
		t.Fatalf("backoffs=%d too few for %d thinks / %d searches", w.NavFailBackoffs(), thinks, searches)
	}
	// Bounded retry wait is never open-ended.
	if b.navFailUntil > 355+NpcNavFailBackoffTicks+NpcNavFailBackoffJitterTicks {
		t.Fatalf("backoff retry tick %d exceeds bound", b.navFailUntil)
	}
}

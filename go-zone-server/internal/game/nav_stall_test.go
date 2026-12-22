package game

import (
	"math"
	"testing"
)

// M6-3C §A: navigation stall detection call-chain regression.
//
// The M6-3B.2 detector was exercised only by unit tests that called
// checkNavProgress directly with a hand-filled path. In the real think
// chain two things broke it:
//   - checkStuck (every 90 ticks) cleared wantsMove, so the 300-tick
//     progress window was reset before it could fire;
//   - clearPath zeroed pathGoal, so a same-goal replan looked like a new
//     goal and reset the consecutive-stall streak; the first snapped-node
//     advance of the recomputed path also counted as progress.
// These tests drive the real think/steer/walkTo/checkNavProgress chain with
// controlled position traces (moving without approaching the waypoint) and
// require the third consecutive stall to trigger the state recovery.

// TestNavStallThinkEscalation: a patrolling guard whose position circles
// (moves enough to avoid checkStuck's 90-tick displacement check, never
// approaching its waypoint) must accumulate three stalls through the real
// think loop and then skip the route point (PATROL recovery).
func TestNavStallThinkEscalation(t *testing.T) {
	w := vadoNavWorld(t)
	post := VadoGuardPosts()[2]
	start := Vec3{X: 7.5, Y: 10.24, Z: -18.5}
	e := newCrossFloorGuard(t, w, post, start)
	b := e.Npc
	b.State = NpcPatrol
	b.routeIndex = 1
	b.routeDir = 1
	b.stuckRef = Vec3{X: 7.90, Y: 10.24, Z: -18.5}
	for tick := uint32(1); tick <= 1500; tick += NpcThinkIntervalTicks {
		a := float64(tick-1) * 2 * math.Pi / 180
		e.Char.Pos = Vec3{X: start.X + .40*math.Cos(a), Y: start.Y, Z: start.Z}
		stalls, n := w.NavStalls(), w.NavSearches()
		b.think(tick, e, w)
		if w.NavStalls() != stalls || n != w.NavSearches() {
			t.Logf("tick=%d searches=%d stalls=%d streak=%d idx=%d state=%d displacementStuck=%d",
				tick, w.NavSearches(), w.NavStalls(), b.navStallCount, b.pathIndex, b.State, b.stuckCount)
		}
		if b.State != NpcPatrol {
			break
		}
	}
	if w.NavStalls() != 3 || w.PatrolStuck() != 1 || b.State != NpcRest || b.routeIndex == 1 {
		t.Fatalf("no escalation after 3 stalls: stalls=%d skipped=%d state=%d routeIndex=%d",
			w.NavStalls(), w.PatrolStuck(), b.State, b.routeIndex)
	}
}

// TestNavSameGoalReplanEscalation: steer + walkTo + checkNavProgress with a
// circling position for PATROL, RETURN and COMBAT: the same-goal replans keep
// the streak (301, 607, 913) and the third stall triggers each state's
// bounded recovery (PATROL skips the point, COMBAT returns home, RETURN arms
// the existing teleport recovery).
func TestNavSameGoalReplanEscalation(t *testing.T) {
	for _, mode := range []string{"patrol", "return", "combat"} {
		t.Run(mode, func(t *testing.T) {
			w := vadoNavWorld(t)
			post := VadoGuardPosts()[2]
			p := Vec3{X: 7.5, Y: 10.24, Z: -18.5}
			e := newCrossFloorGuard(t, w, post, p)
			b := e.Npc
			b.State = NpcPatrol
			b.routeIndex = 1
			b.routeDir = 1
			goal := post.Route[1]
			if mode == "return" {
				b.State = NpcReturn
				goal = post.Pos
			}
			if mode == "combat" {
				b.State = NpcCombat
			}
			origState := b.State
			stallTicks := []uint32{}
			for tick := uint32(1); tick <= 1250; tick += NpcThinkIntervalTicks {
				a := float64(tick-1) * 2 * math.Pi / 306
				pos := Vec3{X: p.X + .15*math.Sin(a), Y: p.Y, Z: p.Z + .15*math.Cos(a)}
				e.Char.Pos = pos
				prev := w.NavStalls()
				searches := w.NavSearches()
				wp := b.steer(goal, pos, tick, e, w)
				b.walkTo(wp, pos, b.Def.PatrolSpeedScale)
				b.checkNavProgress(tick, pos, w)
				if prev != w.NavStalls() {
					stallTicks = append(stallTicks, tick)
				}
				if searches != w.NavSearches() {
					t.Logf("tick=%d searches=%d stalls=%d streak=%d idx=%d state=%d pathGoal=%v",
						tick, w.NavSearches(), w.NavStalls(), b.navStallCount, b.pathIndex, b.State, b.pathGoal)
				}
				if b.State != origState || b.stuckCount >= NpcMaxStuck {
					break
				}
			}
			if w.NavStalls() != 3 {
				t.Errorf("stalls=%d want 3 up to recovery (ticks=%v)", w.NavStalls(), stallTicks)
			}
			if len(stallTicks) != 3 || stallTicks[0] != 301 || stallTicks[1] != 607 || stallTicks[2] != 913 {
				t.Errorf("stall ticks=%v, want [301 607 913] (same-goal replans keep the streak)", stallTicks)
			}
			switch mode {
			case "patrol":
				if b.State != NpcRest || w.PatrolStuck() != 1 {
					t.Error("no patrol recovery")
				}
			case "return":
				if b.stuckCount < NpcMaxStuck {
					t.Error("no return escalation")
				}
			case "combat":
				if b.State != NpcReturn {
					t.Error("no combat return")
				}
			}
		})
	}
}

// TestNavStallControls covers the controls the detector must not get wrong:
//   - a new goal (moved > NpcRepathGoalDistance) resets the streak;
//   - real progress (getting NpcNavProgressMin closer to the waypoint)
//     resets the streak;
//   - a non-path plan (standing/attacking, combat circling) is not a stall;
//   - state transitions and respawn clear the streak;
//   - a normal patrol run never records a stall (covered by the 262-start
//     suite too).
func TestNavStallControls(t *testing.T) {
	post := VadoGuardPosts()[2]
	wp := Vec3{X: 5, Y: 10.2, Z: 5}
	circle := func(tick uint32) Vec3 {
		a := float64(tick) * 0.05
		return Vec3{X: wp.X + 2*math.Cos(a), Y: 10.2, Z: wp.Z + 2*math.Sin(a)}
	}
	t.Run("goal_change_resets_streak", func(t *testing.T) {
		w := vadoNavWorld(t)
		e := newCrossFloorGuard(t, w, post, Vec3{X: 7.5, Y: 10.24, Z: -18.5})
		b := e.Npc
		b.State = NpcPatrol
		goalA := post.Route[1]
		goalB := post.Route[0]
		// one stall for goal A
		pos := Vec3{X: 7.5, Y: 10.24, Z: -18.5}
		for tick := uint32(1); tick <= NpcNavNoProgressTicks+1; tick += NpcThinkIntervalTicks {
			wp := b.steer(goalA, pos, tick, e, w)
			b.walkTo(wp, pos, b.Def.PatrolSpeedScale)
			b.checkNavProgress(tick, pos, w)
		}
		if w.NavStalls() != 1 || b.navStallCount != 1 {
			t.Fatalf("after one stall: stalls=%d streak=%d, want 1/1", w.NavStalls(), b.navStallCount)
		}
		// switch to a different goal (>1.5 m away): the streak resets
		tick := uint32(NpcNavNoProgressTicks + 2)
		wp := b.steer(goalB, pos, tick, e, w)
		b.walkTo(wp, pos, b.Def.PatrolSpeedScale)
		b.checkNavProgress(tick, pos, w)
		if b.navStallCount != 0 {
			t.Fatalf("goal change did not reset the stall streak: %d", b.navStallCount)
		}
		if distance3(goalA, goalB) <= NpcRepathGoalDistance {
			t.Fatal("test goals are not far enough apart")
		}
	})
	t.Run("real_progress_resets_streak", func(t *testing.T) {
		w := vadoNavWorld(t)
		e := newCrossFloorGuard(t, w, post, Vec3{X: 7.5, Y: 10.24, Z: -18.5})
		b := e.Npc
		b.State = NpcPatrol
		b.path = []Vec3{{X: 20, Y: 10.2, Z: 20}, wp}
		b.pathIndex = 1
		b.navFollowing = true
		b.wantsMove = true
		b.navStallCount = 2 // two stalls already accumulated for this goal
		pos := Vec3{X: 12, Y: 10.2, Z: 5}
		for tick := uint32(1); tick <= NpcNavNoProgressTicks+1; tick++ {
			if tick > 10 {
				pos.X -= 0.03 // approaches the waypoint: real progress
			}
			b.wantsMove = true
			b.navFollowing = true
			b.checkNavProgress(tick, pos, w)
		}
		if b.navStallCount != 0 || w.NavStalls() != 0 {
			t.Fatalf("real progress did not reset the streak: streak=%d stalls=%d", b.navStallCount, w.NavStalls())
		}
	})
	t.Run("non_path_plan_not_stall", func(t *testing.T) {
		w := vadoNavWorld(t)
		e := newCrossFloorGuard(t, w, post, Vec3{X: 7.5, Y: 10.24, Z: -18.5})
		b := e.Npc
		b.State = NpcCombat
		b.path = []Vec3{{X: 20, Y: 10.2, Z: 20}, wp}
		b.pathIndex = 1
		for tick := uint32(1); tick <= 1200; tick++ {
			b.wantsMove = true
			b.navFollowing = false // circling for a token / swinging in place
			b.checkNavProgress(tick, circle(tick), w)
		}
		if w.NavStalls() != 0 || len(b.path) == 0 {
			t.Fatalf("non-path plan treated as a stall: stalls=%d path=%d", w.NavStalls(), len(b.path))
		}
	})
	t.Run("state_and_lifecycle_reset", func(t *testing.T) {
		w := vadoNavWorld(t)
		e := newCrossFloorGuard(t, w, post, Vec3{X: 7.5, Y: 10.24, Z: -18.5})
		b := e.Npc
		b.State = NpcPatrol
		b.navStallCount = 2
		b.enterState(NpcRest, 10, e.Char.Pos)
		if b.navStallCount != 0 {
			t.Fatalf("enterState kept the stall streak: %d", b.navStallCount)
		}
		b.navStallCount = 2
		b.beginReturn(11, w)
		if b.navStallCount != 0 {
			t.Fatalf("beginReturn kept the stall streak: %d", b.navStallCount)
		}
		b.navStallCount = 2
		b.OnRespawn(12, 0)
		if b.navStallCount != 0 {
			t.Fatalf("OnRespawn kept the stall streak: %d", b.navStallCount)
		}
		b.navStallCount = 2
		b.enterCombat(13, e.Char.Pos, w)
		if b.navStallCount != 0 {
			t.Fatalf("enterCombat kept the stall streak: %d", b.navStallCount)
		}
	})
}

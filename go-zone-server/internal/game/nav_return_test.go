package game

import (
	"math"
	"testing"
)

// M6-3B §1: formal regression for the review's north-guard teleport finding.
//
// The review (test-results/m6-3a-review-5419551) showed net_id=5 teleporting
// ~6.4 m from (5.60,10.24,-12) to its post (12,-12) three times in the live
// run and 5 times in the offline repro, because thinkReturn walked straight
// home into the side of RampaNorte and the bounded stuck recovery reset it.
// These cases keep the exact repro (observer positions and the forced
// blocked start on both ramps) and require a real walk home: arrival within
// a time limit, resumed patrol, no sustained stuck and ZERO forced resets.

// returnProbe observes one guard over a scenario and records everything the
// regression asserts on.
type returnProbe struct {
	jumps        int
	maxJump      float64
	teleports    int // jumps while in RETURN (the forced reset)
	homeArrivals int
	homeTick     uint32 // first REST arrival at the post
	resumed      bool   // entered PATROL again AFTER the REST arrival
	resumedTick  uint32
	leftPost     bool // walked > 2 m from the post in PATROL after the arrival
	stuckMax     int
	stuckTicks   int
}

func runGuardReturn(t *testing.T, postIdx int, mode string) (returnProbe, *Entity, *World) {
	t.Helper()
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	post := VadoGuardPosts()[postIdx]
	def := HollowGuard()
	def.Route = post.Route
	e := w.SpawnNpc("Hollow Guard", def, post.Pos, post.Yaw, 0)
	b := e.Npc
	limit := uint32(11000)
	forced := mode == "forced"
	if forced {
		// The review's forced blocked start: on the yard at the ramp side,
		// 6.4 m west of the post (x=5.3, z=post z).
		e.Char.Pos = Vec3{X: 5.3, Y: 10.24, Z: post.Pos.Z}
		b.beginReturn(1, w)
		limit = 900
	}
	var p returnProbe
	atHome := false
	for tick := uint32(1); tick <= limit; tick++ {
		if tick == 5148 && (mode == "observer" || mode == "both") {
			w.SpawnPlayer("PatrolAna", 1, Vec3{X: -5.62, Y: 10.2, Z: -11.87}, 0, tick)
			if mode == "both" {
				w.SpawnPlayer("PatrolBruno", 1, Vec3{X: 1.81, Y: 10.2, Z: 1.29}, 0, tick)
			}
		}
		before, st := e.Char.Pos, b.State
		w.Step(tick, map[uint16]Input{})
		after := e.Char.Pos
		d := math.Hypot(after.X-before.X, after.Z-before.Z)
		if d > 0.5 {
			p.jumps++
			if d > p.maxJump {
				p.maxJump = d
			}
			if st == NpcReturn {
				p.teleports++
			}
			t.Logf("tick=%d jump=%.3f from=(%.2f,%.2f,%.2f) to=(%.2f,%.2f,%.2f) state=%d stuck=%d returnStart=%d",
				tick, d, before.X, before.Y, before.Z, after.X, after.Y, after.Z, st, b.stuckCount, b.returnStartTick)
		}
		if b.stuckCount > p.stuckMax {
			p.stuckMax = b.stuckCount
		}
		if b.stuckCount > 0 {
			p.stuckTicks++
		}
		nearPost := horizontalDist(e.Char.Pos, post.Pos) <= 1.5 &&
			math.Abs(e.Char.Pos.Y-post.Pos.Y) <= NpcSameFloorTol
		if nearPost && st != NpcRest && b.State == NpcRest {
			p.homeArrivals++ // walked home: the REST transition happens at the post
			if p.homeTick == 0 {
				p.homeTick = tick
			}
		}
		if nearPost && p.homeTick > 0 {
			atHome = true
		}
		if p.homeTick > 0 && b.State == NpcPatrol {
			if !p.resumed {
				p.resumed = true
				p.resumedTick = tick
			}
			if atHome && horizontalDist(e.Char.Pos, post.Pos) > 2.0 {
				p.leftPost = true
			}
		}
	}
	p.resumed = p.resumedTick > 0
	return p, e, w
}

func TestGuardReturnNoTeleport(t *testing.T) {
	cases := []struct {
		name    string
		postIdx int
		mode    string
		limit   uint32 // ticks the guard has to be back home (forced cases)
	}{
		{"empty_north", 2, "empty", 0},
		{"empty_south", 3, "empty", 0},
		{"observer_north", 2, "observer", 0},
		{"both_north", 2, "both", 0},
		{"forced_north", 2, "forced", 480},
		{"forced_south", 3, "forced", 480},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, e, w := runGuardReturn(t, tc.postIdx, tc.mode)
			if p.jumps > 0 {
				t.Errorf("%d jumps > 0.5 m in one tick (max %.3f m, %d while RETURN = forced resets)",
					p.jumps, p.maxJump, p.teleports)
			}
			if w.NpcTeleports() != 0 {
				t.Errorf("forced resets (teleports) = %d, want 0", w.NpcTeleports())
			}
			if p.stuckMax >= NpcMaxStuck {
				t.Errorf("stuckCount reached %d (MAX_STUCK=%d): the return path keeps blocking",
					p.stuckMax, NpcMaxStuck)
			}
			needsReturn := tc.mode != "empty"
			if needsReturn && p.homeArrivals == 0 {
				t.Errorf("the guard never arrived home (REST within 1.5 m of the post)")
			}
			if tc.mode == "forced" {
				// The forced start must be walked home within the deadline
				// (the 480-tick limit) and the guard must resume its patrol
				// (route index preserved).
				if p.homeTick == 0 || p.homeTick > tc.limit {
					t.Errorf("forced return: home arrival tick = %d, want 1..%d (pos=%v state=%v)",
						p.homeTick, tc.limit, e.Char.Pos, e.Npc.State)
				}
				if w.NpcTeleports() != 0 || !p.resumed || !p.leftPost {
					t.Errorf("forced return: teleports=%d resumed=%v leftPost=%v (pos=%v state=%v)",
						w.NpcTeleports(), p.resumed, p.leftPost, e.Char.Pos, e.Npc.State)
				}
				t.Logf("forced return: homeTick=%d resumedTick=%d leftPost=%v teleports=%d",
					p.homeTick, p.resumedTick, p.leftPost, w.NpcTeleports())
			}
			if needsReturn {
				if !p.resumed {
					t.Errorf("the guard did not resume patrol after returning home (homeArrivals=%d homeTick=%d)",
						p.homeArrivals, p.homeTick)
				}
				t.Logf("return: homeArrivals=%d homeTick=%d resumedTick=%d leftPost=%v stuckMax=%d",
					p.homeArrivals, p.homeTick, p.resumedTick, p.leftPost, p.stuckMax)
			}
		})
	}
}

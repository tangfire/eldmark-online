package game

import (
	"fmt"
	"math"
	"testing"
)

// TestKeepObservationSpotNotInterfering (M6-3B.2): the control observation
// position KEEP_SPOT (2, 1) is inside the keep room; the walls hide the
// observer from every guard and no route/post comes within 4 m. A player
// standing there for 6000 ticks (100 s) must not be noticed by any guard
// (no ALERT/COMBAT with the player as target), no guard may come within 6 m
// of the spot, and both patrol guards keep their normal patrol (both routes
// visited, no guard leaving REST/PATROL). This is the offline proof for the
// control group of scripts/m6_npc_patrol_e2e.sh; the same spot is checked
// from the graphical reports in control mode.
func TestKeepObservationSpotNotInterfering(t *testing.T) {
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	w.AddFortress(VadoFortDefinition(), VadoFortressLayout(), 0)
	const keepX, keepZ = 2.0, 1.0
	pl := w.SpawnPlayer("Observer", 1, Vec3{X: keepX, Y: 10.2, Z: keepZ}, 0, 0)
	guards := map[uint16]*Entity{}
	for _, id := range w.order {
		e := w.entities[id]
		if e.Type == EntityNpc && e.Npc != nil && e.Name == "Hollow Guard" {
			guards[e.NetID] = e
		}
	}
	if len(guards) < 4 {
		t.Fatalf("fortress guards = %d, want 4 Hollow Guards", len(guards))
	}
	minDist := math.Inf(1)
	disturbed := ""
	var visited = map[uint16]map[int]bool{}
	routes := map[uint16][]Vec3{}
	for id, e := range guards {
		if len(e.Npc.route) >= 2 {
			routes[id] = e.Npc.route
			visited[id] = map[int]bool{}
		}
	}
	for tick := uint32(1); tick <= 6000; tick++ {
		w.Step(tick, map[uint16]Input{})
		if pl.Health < 100 || pl.Dead {
			t.Fatalf("tick %d: the control observer was damaged (health=%d dead=%v)", tick, pl.Health, pl.Dead)
		}
		for id, e := range guards {
			if e.Npc.State != NpcRest && e.Npc.State != NpcPatrol {
				if disturbed == "" {
					disturbed = fmt.Sprintf("guard %d entered state %d targeting %d at tick %d",
						id, e.Npc.State, e.Npc.targetID, tick)
				}
			}
			if e.Npc.targetID == pl.NetID {
				t.Fatalf("tick %d: guard %d targeted the control observer", tick, id)
			}
			if d := horizontalDist(e.Char.Pos, Vec3{X: keepX, Z: keepZ}); d < minDist {
				minDist = d
			}
			if r, ok := routes[id]; ok {
				for i, p := range r {
					if horizontalDist(e.Char.Pos, p) <= NpcArriveDistance &&
						math.Abs(e.Char.Pos.Y-p.Y) <= NpcSameFloorTol {
						visited[id][i] = true
					}
				}
			}
		}
	}
	if disturbed != "" {
		t.Fatalf("the control observer disturbed the patrol: %s", disturbed)
	}
	if minDist < 6.0 {
		t.Errorf("a guard came within %.2f m of the keep spot, want >= 6.0 m", minDist)
	}
	for id, r := range routes {
		for i := range r {
			if !visited[id][i] {
				t.Errorf("guard %d did not visit route point %d while the observer stood in the keep", id, i)
			}
		}
	}
	t.Logf("keep spot (2,1): closest guard %.2f m, guards undisturbed for 6000 ticks, routes visited=%v",
		minDist, visited)
}

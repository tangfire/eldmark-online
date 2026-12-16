package game

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// M6-1B per-tick parity: the Godot side runs the real
// PlayerCharacter.simulate -> move_and_slide against the vado_gris scene
// (tools/run_collision_route.gd) and dumps position, velocity, grounded
// and floor normal every tick; this test replays the SAME routes through
// CharState.Simulate on the exported geometry and compares tick by tick.
//
// Regenerate the Godot dump after a map or physics change:
//
//	godot --headless --path godot-client -s res://tools/run_collision_route.gd -- \
//	    --out=../go-zone-server/internal/game/testdata/godot_collision_routes.json
//
// Tolerances: the trajectory harness already pins the flat-ground sim to
//0.001 m; contacts (wall slides, ramp transitions, crate deflection) allow
// a wider but bounded divergence. The route ENDPOINTS are additionally
// pinned to the audit's fixed coordinates in collision_geometry_test.go.

const (
	routeDumpPath    = "testdata/godot_collision_routes.json"
	routeDumpFormat  = "godot-collision-route"
	routeDumpVersion = 1
	// maxGroundedMismatchRatio tolerates snap-transition frames where the
	// two floor models disagree for one tick.
	maxGroundedMismatchRatio = 0.10
	// minNormalAgreement is the minimum dot product of the floor normals
	// while both sides report grounded.
	minNormalAgreement = 0.97
	// maxNormalMismatchRatio tolerates normal disagreement on climb/contact
	// transition frames (observed:9/144 on the ramps).
	maxNormalMismatchRatio = 0.10
)

// routeBudget is the shared error budget per route (metres, m/s). Flat
// routes run strict — the trajectory harness already pins that sim to
// mm-level — while slope/contact routes allow a bounded PHASE offset: the
// two floor models resolve the ramp climb a couple of ticks apart (max
// observed0.83 m mid-climb, both ends on the walkway at y=13.55), and a
// one-tick contact-timing difference shows up as a full-speed velocity
// delta for a single tick. The audit's acceptance for these routes is the
// shared height and path endpoint, which the end-delta budget pins.
type routeBudget struct {
	pos, vel, end float64
}

var routeBudgets = map[string]routeBudget{
	"free_path":  {pos: 0.15, vel: 1.5, end: 0.15},
	"east_wall":  {pos: 0.15, vel: 1.5, end: 0.15},
	"north_ramp": {pos: 0.90, vel: 5.5, end: 0.50},
	"south_ramp": {pos: 0.90, vel: 5.5, end: 0.50},
	"crate":      {pos: 0.35, vel: 5.5, end: 0.30},
}

type routeDump struct {
	Format  string        `json:"format"`
	Version int           `json:"version"`
	Routes  []routeRecord `json:"routes"`
}

type routeRecord struct {
	Name    string        `json:"name"`
	Start   [3]float64    `json:"start"`
	YawU16  int           `json:"yaw_u16"`
	Ticks   int           `json:"ticks"`
	Samples []routeSample `json:"samples"`
}

type routeSample struct {
	Tick     int        `json:"tick"`
	P        [3]float64 `json:"p"`
	V        [3]float64 `json:"v"`
	Grounded bool       `json:"grounded"`
	N        [3]float64 `json:"n"`
}

func TestCollisionRouteParityWithGodot(t *testing.T) {
	raw, err := os.ReadFile(filepath.FromSlash(routeDumpPath))
	if err != nil {
		t.Fatalf("read Godot route dump (regenerate with tools/run_collision_route.gd): %v", err)
	}
	var dump routeDump
	if err := json.Unmarshal(raw, &dump); err != nil {
		t.Fatalf("parse route dump: %v", err)
	}
	if dump.Format != routeDumpFormat || dump.Version != routeDumpVersion {
		t.Fatalf("route dump %s v%d, want %s v%d", dump.Format, dump.Version,
			routeDumpFormat, routeDumpVersion)
	}
	if len(dump.Routes) == 0 {
		t.Fatal("route dump has no routes")
	}
	arena, err := VadoArena()
	if err != nil {
		t.Fatalf("VadoArena: %v", err)
	}

	for _, route := range dump.Routes {
		t.Run(route.Name, func(t *testing.T) {
			budget, known := routeBudgets[route.Name]
			if !known {
				t.Fatalf("no error budget for route %q (add one)", route.Name)
			}
			if len(route.Samples) != route.Ticks {
				t.Fatalf("samples = %d, want ticks = %d", len(route.Samples), route.Ticks)
			}
			look := float64(route.YawU16) / 65536 * 2 * math.Pi
			c := CharState{
				Pos:      Vec3{route.Start[0], route.Start[1], route.Start[2]},
				Grounded: true,
				Yaw:      look,
			}
			var maxPos, maxVel, endDelta float64
			maxPosTick, maxVelTick := 0, 0
			var goAtWorst Vec3
			groundedMismatch := 0
			normalChecked := 0
			normalBad := 0
			for i, sample := range route.Samples {
				in := Input{Tick: uint32(i + 1), MoveY: 127, Yaw: uint16(route.YawU16)}
				c.Simulate(in, RestOutput(), arena)

				dx := c.Pos.X - sample.P[0]
				dy := c.Pos.Y - sample.P[1]
				dz := c.Pos.Z - sample.P[2]
				d := math.Sqrt(dx*dx + dy*dy + dz*dz)
				if d > maxPos {
					maxPos = d
					maxPosTick = sample.Tick
					goAtWorst = Vec3{c.Pos.X, c.Pos.Y, c.Pos.Z}
				}
				vx := c.Vel.X - sample.V[0]
				vy := c.Vel.Y - sample.V[1]
				vz := c.Vel.Z - sample.V[2]
				vd := math.Sqrt(vx*vx + vy*vy + vz*vz)
				if vd > maxVel {
					maxVel = vd
					maxVelTick = sample.Tick
				}
				if c.Grounded != sample.Grounded {
					groundedMismatch++
				}
				if c.Grounded && sample.Grounded {
					_, n, ok := arena.Geometry.FloorAt(c.Pos.X, c.Pos.Z, c.Pos.Y, FloorSnap)
					if ok {
						gn := Vec3{sample.N[0], sample.N[1], sample.N[2]}
						if gn.Length() > 0.1 && n.Length() > 0.1 {
							normalChecked++
							if n.Normalize().Dot(gn.Normalize()) < minNormalAgreement {
								normalBad++
							}
						}
					}
				}
				if i == len(route.Samples)-1 {
					endDelta = d
				}
			}
			mismatchRatio := float64(groundedMismatch) / float64(len(route.Samples))
			worst := route.Samples[maxPosTick-1]
			t.Logf("%s: max pos delta=%.4f m @tick%d (Go=%.3f,%.3f,%.3f Godot=%.3f,%.3f,%.3f), "+
				"max vel delta=%.4f m/s @tick%d, end delta=%.4f m, "+
				"grounded mismatch=%d/%d (%.1f%%), normals %d/%d off",
				route.Name, maxPos, maxPosTick,
				goAtWorst.X, goAtWorst.Y, goAtWorst.Z,
				worst.P[0], worst.P[1], worst.P[2],
				maxVel, maxVelTick, endDelta,
				groundedMismatch, len(route.Samples), mismatchRatio*100,
				normalBad, normalChecked)

			if maxPos > budget.pos {
				t.Errorf("per-tick position delta %.4f > %.2f", maxPos, budget.pos)
			}
			if endDelta > budget.end {
				t.Errorf("end position delta %.4f > %.2f", endDelta, budget.end)
			}
			if maxVel > budget.vel {
				t.Errorf("per-tick velocity delta %.4f > %.2f", maxVel, budget.vel)
			}
			if mismatchRatio > maxGroundedMismatchRatio {
				t.Errorf("grounded mismatch %.1f%% > %.0f%%",
					mismatchRatio*100, maxGroundedMismatchRatio*100)
			}
			if normalChecked > 0 {
				normalRatio := float64(normalBad) / float64(normalChecked)
				if normalRatio > maxNormalMismatchRatio {
					t.Errorf("floor normals disagree on %.1f%% of ticks (dot < %.2f)",
						normalRatio*100, minNormalAgreement)
				}
			}
			// Both sides must end in the same regime: the audit's fixed
			// endpoints (walkway height on the ramps, ground elsewhere).
			goEnd := c.Pos
			godotEnd := route.Samples[len(route.Samples)-1].P
			if math.Abs(goEnd.Y-godotEnd[1]) > 0.1 {
				t.Errorf("end height Go=%.3f vs Godot=%.3f", goEnd.Y, godotEnd[1])
			}
		})
	}
}

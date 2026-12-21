package game

import (
	"math"
	"testing"
)

// M6-3A: the patrol routes and guard posts are the scene's own data
// (exported by godot-client/tools/export_patrol_routes.gd from
// vado_gris.tscn → Fuerte → vado_gris_fort.tscn). This test pins the
// embedded export to the coordinate table in patrol_routes.go and the
// scene-local values (fort prop at world (0, 10.2, 0), identity rotation).
func TestPatrolRoutesFromScene(t *testing.T) {
	routes := VadoPatrolRoutes()
	north := routes["hollow_north"]
	south := routes["hollow_south"]
	if len(north) != 3 || len(south) != 3 {
		t.Fatalf("route sizes: north=%d south=%d, want 3 and 3", len(north), len(south))
	}
	// Coordinate table: scene-local (y 0.05 / 3.4) + fort origin (0, 10.2, 0).
	wantNorth := []Vec3{
		{7, 10.25, -7},      // PatrolNorth1: yard floor
		{7, 13.6, -18.77},   // PatrolNorth2: north walkway (top y 13.55)
		{-12, 13.6, -18.77}, // PatrolNorth3: north walkway toward the gate
	}
	wantSouth := []Vec3{
		{7, 10.25, 7},
		{7, 13.6, 18.77},
		{-12, 13.6, 18.77},
	}
	for i := range wantNorth {
		if d := vecDist(north[i], wantNorth[i]); d > 0.01 {
			t.Errorf("hollow_north[%d] = %+v, want %+v (d=%.3f)", i, north[i], wantNorth[i], d)
		}
		if d := vecDist(south[i], wantSouth[i]); d > 0.01 {
			t.Errorf("hollow_south[%d] = %+v, want %+v (d=%.3f)", i, south[i], wantSouth[i], d)
		}
	}
	// Scene-local check: the walkway points sit 3.35 m above the yard
	// point (local 3.4 - 0.05) and the fort origin adds 10.2.
	if got := north[1].Y - north[0].Y; math.Abs(got-3.35) > 0.01 {
		t.Errorf("height step = %.3f, want 3.35 (local 3.4 - 0.05)", got)
	}
}

// TestGuardPostsFromScene: the four HollowSpawner markers are the guard
// posts in scene order: the two gate corners are FIXED posts and the two
// east posts patrol hollow_north / hollow_south; all face west (the
// spawner's Basis(UP, PI/2) → yaw +PI/2).
func TestGuardPostsFromScene(t *testing.T) {
	posts := VadoGuardPosts()
	if len(posts) != 4 {
		t.Fatalf("guard posts = %d, want 4", len(posts))
	}
	want := []struct {
		name  string
		pos   Vec3
		route string
	}{
		{"HollowSpawner1", Vec3{-14, 10.25, -14}, ""},
		{"HollowSpawner2", Vec3{-14, 10.25, 14}, ""},
		{"HollowSpawner3", Vec3{12, 10.25, -12}, "hollow_north"},
		{"HollowSpawner4", Vec3{12, 10.25, 12}, "hollow_south"},
	}
	for i, w := range want {
		p := posts[i]
		if p.Name != w.name {
			t.Errorf("post[%d] name = %q, want %q", i, p.Name, w.name)
		}
		if d := vecDist(p.Pos, w.pos); d > 0.01 {
			t.Errorf("post %s pos = %+v, want %+v", p.Name, p.Pos, w.pos)
		}
		if p.RouteName != w.route {
			t.Errorf("post %s route = %q, want %q", p.Name, p.RouteName, w.route)
		}
		if w.route == "" && p.Route != nil {
			t.Errorf("post %s must be a fixed post (nil route)", p.Name)
		}
		if w.route != "" && len(p.Route) != 3 {
			t.Errorf("post %s route points = %d, want 3", p.Name, len(p.Route))
		}
		// facing west: forward (-sin yaw, -cos yaw) = (-1, 0)
		if math.Abs(p.Yaw-math.Pi/2) > 0.01 {
			t.Errorf("post %s yaw = %.4f, want +PI/2 (west toward the gate)", p.Name, p.Yaw)
		}
	}
	// The posts are NOT four identical jobs: two fixed, two with distinct routes.
	if posts[2].RouteName == posts[3].RouteName {
		t.Fatal("east posts must patrol different routes")
	}
	spawns := VadoGuardSpawns()
	if len(spawns) != 4 || vecDist(spawns[2], posts[2].Pos) > 1e-9 {
		t.Fatalf("VadoGuardSpawns must mirror the post positions, got %+v", spawns)
	}
}

func vecDist(a, b Vec3) float64 {
	dx, dy, dz := a.X-b.X, a.Y-b.Y, a.Z-b.Z
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}

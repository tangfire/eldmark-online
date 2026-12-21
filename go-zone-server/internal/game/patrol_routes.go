package game

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

// M6-3A: the fort patrol routes and guard posts come from the REAL scene
// (godot-client/scenes/world/zones/vado_gris/vado_gris.tscn → Fuerte →
// vado_gris_fort.tscn) through tools/export_patrol_routes.gd. Regenerate
// after a scene change:
//
//	godot --headless --path godot-client -s res://tools/export_patrol_routes.gd -- \
//	    --out=../go-zone-server/internal/game/testdata/vado_patrol_routes.json
//
// The fort prop sits at world (0, 10.2, 0) with identity rotation, so the
// scene-local markers map to world by adding (0, 10.2, 0):
//
//	marker            scene-local (x, y, z)      world (x, y, z)
//	PatrolNorth1      (7, 0.05, -7)              (7, 10.25, -7)     yard floor
//	PatrolNorth2      (7, 3.4, -18.77)           (7, 13.6, -18.77)  north walkway (top 13.55)
//	PatrolNorth3      (-12, 3.4, -18.77)         (-12, 13.6, -18.77)
//	PatrolSouth1..3   mirrored (z positive)
//	HollowSpawner1    (-14, 0.05, -14)           (-14, 10.25, -14)  fixed post
//	HollowSpawner2    (-14, 0.05, 14)            (-14, 10.25, 14)   fixed post
//	HollowSpawner3    (12, 0.05, -12)            (12, 10.25, -12)   route hollow_north
//	HollowSpawner4    (12, 0.05, 12)             (12, 10.25, 12)    route hollow_south
//
// The spawners face Basis(UP, PI/2) → yaw +PI/2 (west, toward the gate).
// The yard→walkway way is the RampaNorte/RampaSur slab in the exported
// collision geometry (the north/south_ramp parity routes end at y=13.551).

//go:embed testdata/vado_patrol_routes.json
var vadoPatrolJSON []byte

const (
	patrolRoutesFormat  = "eldmark-patrol-routes"
	patrolRoutesVersion = 1
	// vadoFortNode is the fort prop's node name in the zone scene.
	vadoFortNode = "Fuerte"
)

// GuardPost is one scene GuardSpawn marker (HollowSpawner1..4): world
// position, spawn facing yaw and the patrol route bound to it (nil = fixed
// post). Route slices are shared read-only data.
type GuardPost struct {
	Name      string
	Pos       Vec3
	Yaw       float64
	RouteName string
	Route     []Vec3 // nil = fixed post
}

type patrolRoutesFile struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	Source  string `json:"source"`
	Godot   string `json:"godot"`
	Routes  []struct {
		Name   string `json:"name"`
		Points []struct {
			Name string     `json:"name"`
			Pos  [3]float64 `json:"pos"`
		} `json:"points"`
	} `json:"routes"`
	Spawners []struct {
		Name  string     `json:"name"`
		Fort  string     `json:"fort"`
		NPCID string     `json:"npc_id"`
		Route string     `json:"route"`
		Pos   [3]float64 `json:"pos"`
		Yaw   float64    `json:"yaw"`
	} `json:"spawners"`
}

type vadoPatrolData struct {
	routes     map[string][]Vec3
	routeOrder []string
	posts      []GuardPost
}

var (
	vadoPatrolOnce sync.Once
	vadoPatrol     vadoPatrolData
	vadoPatrolErr  error
)

// VadoPatrol loads (once) the embedded scene export: the named routes and
// the fort's guard posts in scene order.
func VadoPatrol() (map[string][]Vec3, []GuardPost, error) {
	vadoPatrolOnce.Do(func() {
		var doc patrolRoutesFile
		if err := json.Unmarshal(vadoPatrolJSON, &doc); err != nil {
			vadoPatrolErr = fmt.Errorf("patrol routes json: %w", err)
			return
		}
		if doc.Format != patrolRoutesFormat || doc.Version != patrolRoutesVersion {
			vadoPatrolErr = fmt.Errorf("patrol routes: format %q version %d not supported",
				doc.Format, doc.Version)
			return
		}
		routes := make(map[string][]Vec3, len(doc.Routes))
		order := make([]string, 0, len(doc.Routes))
		for _, r := range doc.Routes {
			pts := make([]Vec3, 0, len(r.Points))
			for _, p := range r.Points {
				pts = append(pts, Vec3{X: p.Pos[0], Y: p.Pos[1], Z: p.Pos[2]})
			}
			routes[r.Name] = pts
			order = append(order, r.Name)
		}
		var posts []GuardPost
		for _, s := range doc.Spawners {
			// the fort's GUARD posts are its hollow spawners; the captain
			// spawner and the zone's gate guardians are not guard posts
			if s.Fort != vadoFortNode || s.NPCID != "hollow" {
				continue
			}
			posts = append(posts, GuardPost{
				Name: s.Name, Pos: Vec3{X: s.Pos[0], Y: s.Pos[1], Z: s.Pos[2]},
				Yaw: s.Yaw, RouteName: s.Route, Route: routes[s.Route],
			})
		}
		vadoPatrol = vadoPatrolData{routes: routes, routeOrder: order, posts: posts}
	})
	if vadoPatrolErr != nil {
		return nil, nil, vadoPatrolErr
	}
	return vadoPatrol.routes, vadoPatrol.posts, nil
}

// VadoPatrolRoutes returns every named route (read-only).
func VadoPatrolRoutes() map[string][]Vec3 {
	routes, _, _ := VadoPatrol()
	return routes
}

// VadoPatrolNorth / VadoPatrolSouth: the scene's hollow_north / hollow_south
// route points in world space (nil when the embedded data is corrupt).
func VadoPatrolNorth() []Vec3 { return VadoPatrolRoutes()["hollow_north"] }
func VadoPatrolSouth() []Vec3 { return VadoPatrolRoutes()["hollow_south"] }

// VadoGuardPosts: the fort's guard posts in scene order (HollowSpawner1..4:
// two fixed gate-corner posts, then the two east-ramp posts bound to
// hollow_north and hollow_south).
func VadoGuardPosts() []GuardPost {
	_, posts, _ := VadoPatrol()
	return posts
}

// VadoGuardSpawns: the four post positions (same order as VadoGuardPosts).
func VadoGuardSpawns() []Vec3 {
	posts := VadoGuardPosts()
	out := make([]Vec3, 0, len(posts))
	for _, p := range posts {
		out = append(out, p.Pos)
	}
	return out
}

package game

// Static collision geometry for the real vado_gris map, exported from the
// Godot scene by godot-client/tools/export_collision_geometry.gd (format
// "tickfire-collision", version1). This replaces the hand-copied flat
// VadoCourtyard model for the real map: the Terrain3D heightfield (sampled
// on a grid) plus every CollisionShape3D in world space, so Go and Godot
// walk the same ground, ramps, walls and crates (M6-1B audit).
//
// Coordinate convention: p_world = origin + X*px + Y*py + Z*pz, where
// X/Y/Z are the exported basis vectors (local axes in world space).

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"sync"
)

// Format/version constants; the loader refuses anything else.
const (
	collisionFormat  = "tickfire-collision"
	collisionVersion = 1

	// Capsule constants (CapsuleRadius/CapsuleHeight) live in combat.go:
	// the Collision node of scenes/characters/player_character.tscn
	// (radius0.4, height1.8). The blocking segment runs from feet+radius to
	// feet+(height-radius), measured from CharState.Pos (feet).

	// verticalEps: a box whose local Y axis is within this of world-up is a
	// vertical body (walls, crates, palisade, gate, walkway slabs).
	verticalEps = 0.001
	// floorNormalMinY: top faces whose world normal Y is below this are not
	// walkable floors (steep faces belong to the horizontal blocker path).
	floorNormalMinY = 0.3
	// pushNormalMaxY: capsule pushout ignores contacts whose push direction
	// is this vertical (floors/ceilings) — the floor probe owns those, so
	// standing on a ramp never ejects the capsule out of the ramp solid.
	pushNormalMaxY = 0.5
)

//go:embed testdata/vado_gris_collision.json
var vadoCollisionJSON []byte

type collisionDoc struct {
	Format      string          `json:"format"`
	Version     int             `json:"version"`
	Source      string          `json:"source"`
	ShapeCount  int             `json:"shape_count"`
	Shapes      []geomEntry     `json:"shapes"`
	Heightfield *heightfieldDoc `json:"heightfield"`
}

type geomEntry struct {
	Path      string     `json:"path"`
	Body      string     `json:"body"`
	Groups    []string   `json:"groups"`
	Layer     uint64     `json:"layer"`
	Mask      uint64     `json:"mask"`
	Origin    [3]float64 `json:"origin"`
	BasisCols [9]float64 `json:"basis_cols"`
	Shape     geomShape  `json:"shape"`
}

type geomShape struct {
	Type     string       `json:"type"`
	Size     [3]float64   `json:"size,omitempty"` // box
	Radius   float64      `json:"radius,omitempty"`
	Height   float64      `json:"height,omitempty"`
	Points   [][3]float64 `json:"points,omitempty"`   // convex
	Vertices [][3]float64 `json:"vertices,omitempty"` // concave (triangle pairs)
	Normal   [3]float64   `json:"normal,omitempty"`   // plane
	Distance float64      `json:"distance,omitempty"`
}

type heightfieldDoc struct {
	Origin  [2]float64 `json:"origin"`
	Step    float64    `json:"step"`
	Width   int        `json:"width"`
	Depth   int        `json:"depth"`
	Heights []float64  `json:"heights"`
}

// orientedBox is one box shape with a precomputed world AABB (broadphase).
type orientedBox struct {
	center Vec3
	axes   [3]Vec3 // unit basis vectors X, Y, Z in world space
	half   Vec3
	// vertical is true when the box's Y axis is world-up: those bodies are
	// the walls/crates/palisade/gate the capsule must not pass through.
	vertical bool
	// worldBlock: the box sits on the movement layers (WORLD1 |
	// PLAYER_BLOCKER4) — it always blocks, matching Godot's player mask.
	worldBlock bool
	// realmGate: the box carries realm layers (the fort gate's112): it
	// blocks per owner/broken state through GateBlocker (fort_gate.gd
	// layers_for). Boxes with only other layers (the gate's Vista view
	// body, structure layer8) never block movement — the player mask
	// does not include them.
	realmGate        bool
	path             string
	aabbMin, aabbMax Vec3
}

// verticalCylinder is a cylinder with a world-up axis (tree posts, banners).
type verticalCylinder struct {
	center     Vec3
	radius     float64
	halfY      float64
	worldBlock bool
	path       string
}

// GateBlocker is the movement-blocking state of a realm-layered gate box,
// mirroring FortGate.layers_for(owner, broken): broken = open to everyone;
// neutral (owner0) closed blocks every realm; an owned gate blocks the
// other realms and lets its owner through. Realm-less characters (NPCs,
// realm0) carry no realm bit in the player mask, so a closed gate never
// stops them — exactly what the Godot mask computes.
type GateBlocker struct {
	Owner  int
	Broken bool
}

// blocks reports whether the gate stops a character of the given realm
// (0 = NPC/neutral). A nil state means "no fort knowledge": treat the
// gate as neutral-closed (blocks realms), the safe default.
func (g *GateBlocker) blocks(realm int) bool {
	if g != nil && g.Broken {
		return false
	}
	if realm < 1 || realm > 3 {
		return false
	}
	owner := 0
	if g != nil {
		owner = g.Owner
	}
	return owner == 0 || owner != realm
}

// wallTriangle is one near-vertical triangle of a concave mesh (the keep
// tower), transformed to world space: the capsule collides against its XZ
// projection while the capsule segment overlaps the triangle's height
// range. Horizontal triangles (mesh floors/ceilings) are not blockers —
// the doorway openings of the mesh stay open, which an AABB proxy got
// wrong (it filled the tower door and ejected the spawn point).
type wallTriangle struct {
	v                      [3]Vec3
	minX, maxX, minZ, maxZ float64
	minY, maxY             float64
}

// Geometry is the queryable static collision of one map.
type Geometry struct {
	boxes       []orientedBox
	cylinders   []verticalCylinder
	wallTris    []wallTriangle
	heightfield *heightfieldDoc
	// convex hulls are counted and consumed as their AABB (tents: convex,
	// no openings); concave meshes become wall triangles.
	convexCount, concaveCount int

	// M6-3B: lazily built navigation graph over this geometry (nav.go).
	navOnce sync.Once
	navGrid *navGrid
}

// LoadCollisionGeometry parses the exported JSON and validates the format.
func LoadCollisionGeometry(data []byte) (*Geometry, error) {
	var doc collisionDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("collision geometry: %w", err)
	}
	if doc.Format != collisionFormat {
		return nil, fmt.Errorf("collision geometry: unknown format %q", doc.Format)
	}
	if doc.Version != collisionVersion {
		return nil, fmt.Errorf("collision geometry: unsupported version %d (want %d)",
			doc.Version, collisionVersion)
	}
	if doc.Heightfield == nil || doc.Heightfield.Step <= 0 ||
		doc.Heightfield.Width*doc.Heightfield.Depth != len(doc.Heightfield.Heights) {
		return nil, fmt.Errorf("collision geometry: missing or malformed heightfield")
	}
	g := &Geometry{heightfield: doc.Heightfield}
	for _, e := range doc.Shapes {
		switch e.Shape.Type {
		case "box":
			b := orientedBox{
				center: Vec3{e.Origin[0], e.Origin[1], e.Origin[2]},
				axes: [3]Vec3{
					{e.BasisCols[0], e.BasisCols[1], e.BasisCols[2]},
					{e.BasisCols[3], e.BasisCols[4], e.BasisCols[5]},
					{e.BasisCols[6], e.BasisCols[7], e.BasisCols[8]},
				},
				half: Vec3{e.Shape.Size[0] / 2, e.Shape.Size[1] / 2, e.Shape.Size[2] / 2},
				path: e.Path,
			}
			b.vertical = math.Abs(b.axes[1].Y-1) < verticalEps
			// Movement-layer classification (Godot player mask =
			// WORLD|PLAYER_BLOCKER|realm bits).
			b.worldBlock = e.Layer&(1|4) != 0
			b.realmGate = e.Layer&(16|32|64) != 0
			// World AABB: extent of each axis summed per component.
			ext := [3]float64{}
			for axis := 0; axis < 3; axis++ {
				av := b.axes[axis]
				ah := b.half.Comp(axis)
				ext[0] += math.Abs(av.X) * ah
				ext[1] += math.Abs(av.Y) * ah
				ext[2] += math.Abs(av.Z) * ah
			}
			b.aabbMin = Vec3{b.center.X - ext[0], b.center.Y - ext[1], b.center.Z - ext[2]}
			b.aabbMax = Vec3{b.center.X + ext[0], b.center.Y + ext[1], b.center.Z + ext[2]}
			g.boxes = append(g.boxes, b)
		case "cylinder":
			// The exporter records Godot4's uniform cylinder; tilted
			// cylinders (none on this map) are skipped until phase C.
			if math.Abs(e.BasisCols[4]-1) > 0.01 {
				continue
			}
			g.cylinders = append(g.cylinders, verticalCylinder{
				center:     Vec3{e.Origin[0], e.Origin[1], e.Origin[2]},
				radius:     e.Shape.Radius,
				halfY:      e.Shape.Height / 2,
				worldBlock: e.Layer&(1|4) != 0,
				path:       e.Path,
			})
		case "convex":
			// Convex hulls (tents) become their world-space AABB: solid
			// props without openings, the envelope never fills a doorway.
			points := e.Shape.Points
			if len(points) < 3 {
				continue
			}
			col := hullBasis(e)
			minPt := [3]float64{math.Inf(1), math.Inf(1), math.Inf(1)}
			maxPt := [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
			for _, pt := range points {
				wp := hullToWorld(e, col, pt)
				for c, v := range [3]float64{wp.X, wp.Y, wp.Z} {
					if v < minPt[c] {
						minPt[c] = v
					}
					if v > maxPt[c] {
						maxPt[c] = v
					}
				}
			}
			hb := orientedBox{
				center:     Vec3{(minPt[0] + maxPt[0]) / 2, (minPt[1] + maxPt[1]) / 2, (minPt[2] + maxPt[2]) / 2},
				axes:       [3]Vec3{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}},
				half:       Vec3{(maxPt[0] - minPt[0]) / 2, (maxPt[1] - minPt[1]) / 2, (maxPt[2] - minPt[2]) / 2},
				vertical:   true,
				worldBlock: e.Layer&(1|4) != 0,
				path:       e.Path,
			}
			hb.aabbMin = Vec3{hb.center.X - hb.half.X, hb.center.Y - hb.half.Y, hb.center.Z - hb.half.Z}
			hb.aabbMax = Vec3{hb.center.X + hb.half.X, hb.center.Y + hb.half.Y, hb.center.Z + hb.half.Z}
			g.boxes = append(g.boxes, hb)
			g.convexCount++
		case "concave":
			// Concave meshes (keep tower, bridges) become their near-vertical
			// wall triangles in world space: the capsule collides against the
			// XZ projection, so mesh openings (the tower door at the spawn
			// recess) stay open — an AABB proxy filled the door and ejected
			// the spawn point every tick (m6:448 corrections, max20 m).
			verts := e.Shape.Vertices
			if len(verts) < 3 || len(verts)%3 != 0 {
				continue
			}
			col := hullBasis(e)
			world := make([]Vec3, len(verts))
			for i, pt := range verts {
				world[i] = hullToWorld(e, col, pt)
			}
			for i := 0; i+2 < len(world); i += 3 {
				v0, v1, v2 := world[i], world[i+1], world[i+2]
				n := v1.Sub(v0).Cross(v2.Sub(v0))
				if n.Length() == 0 {
					continue
				}
				if math.Abs(n.Y)/n.Length() >= 0.5 {
					continue // horizontal (mesh floor/ceiling): not a wall
				}
				tr := wallTriangle{v: [3]Vec3{v0, v1, v2}}
				tr.minX = math.Min(v0.X, math.Min(v1.X, v2.X))
				tr.maxX = math.Max(v0.X, math.Max(v1.X, v2.X))
				tr.minZ = math.Min(v0.Z, math.Min(v1.Z, v2.Z))
				tr.maxZ = math.Max(v0.Z, math.Max(v1.Z, v2.Z))
				tr.minY = math.Min(v0.Y, math.Min(v1.Y, v2.Y))
				tr.maxY = math.Max(v0.Y, math.Max(v1.Y, v2.Y))
				g.wallTris = append(g.wallTris, tr)
			}
			g.concaveCount++
		default:
			// planes/spheres: unused on this map; skip.
		}
	}
	return g, nil
}

var (
	vadoGeomOnce sync.Once
	vadoGeom     *Geometry
	vadoGeomErr  error
)

// VadoGeometry loads the embedded vado_gris collision once. An error means
// the committed map data is corrupt: the tests fail on it, and the zone
// refuses to start rather than silently falling back to the flat model.
func VadoGeometry() (*Geometry, error) {
	vadoGeomOnce.Do(func() {
		vadoGeom, vadoGeomErr = LoadCollisionGeometry(vadoCollisionJSON)
	})
	return vadoGeom, vadoGeomErr
}

// VadoArena is the real-map arena backed by the exported geometry. It
// replaces VadoCourtyard as the zone world; VadoCourtyard stays for the
// legacy flat-model unit tests.
func VadoArena() (Arena, error) {
	g, err := VadoGeometry()
	if err != nil {
		return Arena{}, err
	}
	return Arena{HalfX: 151, HalfZ: 151, FloorY: 10.2, Geometry: g}, nil
}

// ---- helpers on the package's Vec3 ---------------------------------------

// Comp returns component i (0=X,1=Y,2=Z).
func (v Vec3) Comp(i int) float64 {
	switch i {
	case 0:
		return v.X
	case 1:
		return v.Y
	default:
		return v.Z
	}
}

// Cross returns the cross product v x o.
func (v Vec3) Cross(o Vec3) Vec3 {
	return Vec3{
		v.Y*o.Z - v.Z*o.Y,
		v.Z*o.X - v.X*o.Z,
		v.X*o.Y - v.Y*o.X,
	}
}

// Normalize returns the unit-length vector (zero vector stays zero).
func (v Vec3) Normalize() Vec3 {
	l := v.Length()
	if l == 0 {
		return v
	}
	return v.Scale(1 / l)
}

// hullBasis reads the entry's three basis vectors (local axes in world
// space) for transforming hull points.
func hullBasis(e geomEntry) [3]Vec3 {
	return [3]Vec3{
		{e.BasisCols[0], e.BasisCols[1], e.BasisCols[2]},
		{e.BasisCols[3], e.BasisCols[4], e.BasisCols[5]},
		{e.BasisCols[6], e.BasisCols[7], e.BasisCols[8]},
	}
}

// hullToWorld maps a local hull point to world space: origin + X*px + Y*py + Z*pz.
func hullToWorld(e geomEntry, col [3]Vec3, pt [3]float64) Vec3 {
	lp := Vec3{pt[0], pt[1], pt[2]}
	return Vec3{e.Origin[0], e.Origin[1], e.Origin[2]}.
		Add(col[0].Scale(lp.X)).Add(col[1].Scale(lp.Y)).Add(col[2].Scale(lp.Z))
}

// SegmentBlocked reports whether the straight line between two eye points
// crosses static geometry — the NPC line of sight against the same shapes
// the movement query uses (walls, closed gate, posts). Sight is blocked
// from either face of a wall (unlike movement's one-sided pushout) and by
// a closed gate regardless of realm; a broken gate is see-through.
//
// Exact crossings, not point sampling: the keep's north wall is ~0.26 m
// thick, so a 0.5 m sample stride stepped over it and the bandit saw its
// target straight through the wall (m6: the chase never gave up).
func (g *Geometry) SegmentBlocked(a, b Vec3, gate *GateBlocker) bool {
	if g == nil {
		return false
	}
	dir := b.Sub(a)
	length := dir.Length()
	if length < 0.01 {
		return false
	}
	dirN := dir.Scale(1 / length)
	for k := range g.boxes {
		bx := &g.boxes[k]
		if !bx.worldBlock && !bx.realmGate {
			continue
		}
		if !segAABB(a, b, bx.aabbMin, bx.aabbMax) {
			continue
		}
		if !segBoxHits(a, b, bx) {
			continue
		}
		if bx.realmGate {
			if gate != nil && gate.Broken {
				continue // open: sight passes
			}
			return true // closed gate (segment enters its box) blocks sight
		}
		return true
	}
	for k := range g.wallTris {
		tr := &g.wallTris[k]
		if !segAABB(a, b, Vec3{tr.minX, tr.minY, tr.minZ}, Vec3{tr.maxX, tr.maxY, tr.maxZ}) {
			continue
		}
		p, ok := segTriCrossing(a, b, tr)
		if !ok {
			continue
		}
		// Deep inside the triangle: genuinely through the wall. Within the
		// graze margin of an edge: probe just past the surface — entering
		// the wall's union (an internal seam or T-junction, m6: the bandit
		// saw through the keep's north wall exactly at a seam) still
		// blocks, while a true corner graze passes (the m5 fight at the
		// keep's corner).
		if triEdgeMinDist(p, tr) >= grazeMargin {
			return true
		}
		if g.probeInWallTri(p.Add(dirN.Scale(grazeProbe))) {
			return true
		}
	}
	for k := range g.cylinders {
		c := &g.cylinders[k]
		if !c.worldBlock {
			continue
		}
		if segCylinderHits(a, b, c) {
			return true
		}
	}
	return false
}

// segAABB: segment vs axis-aligned box overlap (slab method on the
// segment's own AABB — a cheap broadphase before the exact tests).
func segAABB(a, b, lo, hi Vec3) bool {
	return math.Min(a.X, b.X) <= hi.X && math.Max(a.X, b.X) >= lo.X &&
		math.Min(a.Y, b.Y) <= hi.Y && math.Max(a.Y, b.Y) >= lo.Y &&
		math.Min(a.Z, b.Z) <= hi.Z && math.Max(a.Z, b.Z) >= lo.Z
}

// segBoxHits: segment vs oriented box (slab method in box-local space).
func segBoxHits(a, b Vec3, bx *orientedBox) bool {
	la := a.Sub(bx.center)
	lb := b.Sub(bx.center)
	tMin, tMax := 0.0, 1.0
	half := [3]float64{bx.half.X, bx.half.Y, bx.half.Z}
	for i := 0; i < 3; i++ {
		ax := bx.axes[i]
		da := la.Dot(ax)
		db := lb.Dot(ax)
		d := db - da
		if math.Abs(d) < 1e-12 {
			if da < -half[i] || da > half[i] {
				return false
			}
			continue
		}
		t1 := (-half[i] - da) / d
		t2 := (half[i] - da) / d
		if t1 > t2 {
			t1, t2 = t2, t1
		}
		if t1 > tMin {
			tMin = t1
		}
		if t2 < tMax {
			tMax = t2
		}
		if tMin > tMax {
			return false
		}
	}
	return true
}

// Graze rule for sight: a crossing within grazeMargin of the silhouette
// edge is only blocked if the line actually continues into the wall (the
// probe at grazeProbe past the surface); a true corner graze passes —
// the m5 fight at the keep's corner.
const (
	grazeMargin = 0.1
	grazeProbe  = 0.15
)

// segTriCrossing: where the segment crosses the triangle's plane, if that
// point lies inside the triangle (XZ) and within its height span.
func segTriCrossing(a, b Vec3, tr *wallTriangle) (Vec3, bool) {
	u := tr.v[1].Sub(tr.v[0])
	w := tr.v[2].Sub(tr.v[0])
	n := u.Cross(w)
	dir := b.Sub(a)
	denom := n.Dot(dir)
	if math.Abs(denom) < 1e-9 {
		return Vec3{}, false // parallel to the wall plane: no clean crossing
	}
	t := n.Dot(tr.v[0].Sub(a)) / denom
	if t < 0 || t > 1 {
		return Vec3{}, false
	}
	p := a.Add(dir.Scale(t))
	if p.Y < tr.minY || p.Y > tr.maxY {
		return Vec3{}, false
	}
	if !pointInTriangle([2]float64{p.X, p.Z},
		[2]float64{tr.v[0].X, tr.v[0].Z},
		[2]float64{tr.v[1].X, tr.v[1].Z},
		[2]float64{tr.v[2].X, tr.v[2].Z}) {
		return Vec3{}, false
	}
	return p, true
}

// triEdgeMinDist: the crossing point's XZ distance to the nearest of the
// triangle's three edges (small = on the silhouette or an internal seam).
func triEdgeMinDist(p Vec3, tr *wallTriangle) float64 {
	xz := [3][2]float64{
		{tr.v[0].X, tr.v[0].Z},
		{tr.v[1].X, tr.v[1].Z},
		{tr.v[2].X, tr.v[2].Z},
	}
	pt := [2]float64{p.X, p.Z}
	m := math.Inf(1)
	for i := 0; i < 3; i++ {
		cp := closest2D(pt, xz[i], xz[(i+1)%3])
		if d := math.Hypot(pt[0]-cp[0], pt[1]-cp[1]); d < m {
			m = d
		}
	}
	return m
}

// probeInWallTri: is q inside any wall triangle (union of the wall's
// surfaces at q's height)? Used to tell a corner graze from a crossing
// over an internal seam.
func (g *Geometry) probeInWallTri(q Vec3) bool {
	for k := range g.wallTris {
		tr := &g.wallTris[k]
		if q.Y < tr.minY || q.Y > tr.maxY {
			continue
		}
		if q.X < tr.minX || q.X > tr.maxX || q.Z < tr.minZ || q.Z > tr.maxZ {
			continue
		}
		if pointInTriangle([2]float64{q.X, q.Z},
			[2]float64{tr.v[0].X, tr.v[0].Z},
			[2]float64{tr.v[1].X, tr.v[1].Z},
			[2]float64{tr.v[2].X, tr.v[2].Z}) {
			return true
		}
	}
	return false
}

// segCylinderHits: segment vs finite cylinder (XZ circle + y slab).
func segCylinderHits(a, b Vec3, c *verticalCylinder) bool {
	dir := b.Sub(a)
	loY, hiY := c.center.Y-c.halfY, c.center.Y+c.halfY
	dx, dz := dir.X, dir.Z
	rx, rz := a.X-c.center.X, a.Z-c.center.Z
	A := dx*dx + dz*dz
	B := 2 * (rx*dx + rz*dz)
	C := rx*rx + rz*rz - c.radius*c.radius
	if A < 1e-12 {
		// No horizontal motion: inside the circle and within the slab.
		return C <= 0 && a.Y >= loY && a.Y <= hiY
	}
	disc := B*B - 4*A*C
	if disc < 0 {
		return false
	}
	sq := math.Sqrt(disc)
	for _, t := range [2]float64{(-B - sq) / (2 * A), (-B + sq) / (2 * A)} {
		if t < 0 || t > 1 {
			continue
		}
		p := a.Add(dir.Scale(t))
		if p.Y >= loY && p.Y <= hiY {
			return true
		}
	}
	return C <= 0 && a.Y >= loY && a.Y <= hiY
}

// ---- floor queries --------------------------------------------------------

// heightAt bilinearly samples the heightfield at (x, z); ok=false outside.
func (g *Geometry) heightAt(x, z float64) (float64, bool) {
	hf := g.heightfield
	ux := (x - hf.Origin[0]) / hf.Step
	uz := (z - hf.Origin[1]) / hf.Step
	if ux < 0 || uz < 0 || ux > float64(hf.Width-1) || uz > float64(hf.Depth-1) {
		return 0, false
	}
	i := int(math.Floor(ux))
	j := int(math.Floor(uz))
	if i >= hf.Width-1 {
		i = hf.Width - 2
	}
	if j >= hf.Depth-1 {
		j = hf.Depth - 2
	}
	fx := ux - float64(i)
	fz := uz - float64(j)
	at := func(ii, jj int) float64 { return hf.Heights[jj*hf.Width+ii] }
	top := at(i, j) + (at(i+1, j)-at(i, j))*fx
	bottom := at(i, j+1) + (at(i+1, j+1)-at(i, j+1))*fx
	return top + (bottom-top)*fz, true
}

// heightNormal is the finite-difference normal of the heightfield at (x, z).
func (g *Geometry) heightNormal(x, z float64) Vec3 {
	step := g.heightfield.Step
	hl, _ := g.heightAt(x-step, z)
	hr, _ := g.heightAt(x+step, z)
	hd, _ := g.heightAt(x, z-step)
	hu, _ := g.heightAt(x, z+step)
	return Vec3{-(hr - hl) / (2 * step), 1, -(hu - hd) / (2 * step)}.Normalize()
}

// FloorAt returns the highest walkable surface at (x, z) no higher than
// probeY + snap: the heightfield plus the top faces of the oriented boxes
// (walkway slabs, ramp slopes, crate tops...). n is the upward surface
// normal; ok=false when nothing is in reach (outside the map).
func (g *Geometry) FloorAt(x, z, probeY, snap float64) (y float64, n Vec3, ok bool) {
	best := math.Inf(-1)
	var bestN Vec3
	if h, found := g.heightAt(x, z); found && h <= probeY+snap && h > best {
		best = h
		bestN = g.heightNormal(x, z)
	}
	for i := range g.boxes {
		b := &g.boxes[i]
		ny := b.axes[1]
		if ny.Y < floorNormalMinY {
			continue // not a walkable top face (steep or downward)
		}
		// Plane of the local +Y face: ny·(p-center) = half.Y, solved for y.
		py := (b.half.Y + ny.Dot(b.center) - ny.X*x - ny.Z*z) / ny.Y
		if py > probeY+snap || py <= best {
			continue
		}
		local := Vec3{x, py, z}.Sub(b.center)
		if math.Abs(b.axes[0].Dot(local)) > b.half.X+1e-4 ||
			math.Abs(b.axes[2].Dot(local)) > b.half.Z+1e-4 {
			continue // outside the face footprint
		}
		best = py
		bestN = ny.Normalize()
	}
	if math.IsInf(best, -1) {
		return 0, Vec3{}, false
	}
	return best, bestN, true
}

// ---- horizontal blocking --------------------------------------------------

// SlideCapsule pushes the capsule (feet at *pos, radius CapsuleRadius,
// height CapsuleHeight) out of the static solids after a horizontal move
// with no fort knowledge: world-layer shapes block, the gate blocks as
// neutral-closed, structure/view bodies pass. Contacts whose push
// direction is vertical (floors, ceilings) are skipped — the floor probe
// owns them, so standing on a ramp never ejects the capsule. Two
// deterministic passes handle corners; the box order is the export order
// (stable).
func (g *Geometry) SlideCapsule(pos *Vec3, vel *Vec3) {
	g.SlideCapsuleEx(pos, vel, 0, nil)
}

// SlideCapsuleEx is SlideCapsule with the character's realm and the fort's
// gate state: the gate box stops enemy realms, opens for its owner, is
// open when broken and never stops realm-less NPCs (fort_gate.gd
// layers_for — the same rule the Godot character mask applies).
func (g *Geometry) SlideCapsuleEx(pos *Vec3, vel *Vec3, realm int, gate *GateBlocker) {
	lo := Vec3{pos.X - CapsuleRadius, pos.Y, pos.Z - CapsuleRadius}
	hi := Vec3{pos.X + CapsuleRadius, pos.Y + CapsuleHeight, pos.Z + CapsuleRadius}
	for pass := 0; pass < 2; pass++ {
		moved := false
		for i := range g.boxes {
			b := &g.boxes[i]
			if !b.worldBlock && !b.realmGate {
				continue // structure/view bodies never block movement
			}
			if b.realmGate && !gate.blocks(realm) {
				continue // gate open for this realm
			}
			if b.aabbMax.X < lo.X || b.aabbMin.X > hi.X ||
				b.aabbMax.Y < lo.Y || b.aabbMin.Y > hi.Y ||
				b.aabbMax.Z < lo.Z || b.aabbMin.Z > hi.Z {
				continue
			}
			if push, ok := capsuleBoxPush(*pos, b); ok {
				*pos = pos.Add(push)
				cancelVelocity(vel, push)
				moved = true
				lo = Vec3{pos.X - CapsuleRadius, pos.Y, pos.Z - CapsuleRadius}
				hi = Vec3{pos.X + CapsuleRadius, pos.Y + CapsuleHeight, pos.Z + CapsuleRadius}
			}
		}
		for i := range g.cylinders {
			c := &g.cylinders[i]
			if !c.worldBlock {
				continue
			}
			if push, ok := capsuleCylinderPush(*pos, c); ok {
				*pos = pos.Add(push)
				cancelVelocity(vel, push)
				moved = true
				lo = Vec3{pos.X - CapsuleRadius, pos.Y, pos.Z - CapsuleRadius}
				hi = Vec3{pos.X + CapsuleRadius, pos.Y + CapsuleHeight, pos.Z + CapsuleRadius}
			}
		}
		for i := range g.wallTris {
			if push, ok := capsuleTrianglePush(*pos, &g.wallTris[i]); ok {
				*pos = pos.Add(push)
				cancelVelocity(vel, push)
				moved = true
				lo = Vec3{pos.X - CapsuleRadius, pos.Y, pos.Z - CapsuleRadius}
				hi = Vec3{pos.X + CapsuleRadius, pos.Y + CapsuleHeight, pos.Z + CapsuleRadius}
			}
		}
		if !moved {
			break
		}
	}
}

// capsuleTrianglePush separates the capsule from one wall triangle: the
// segment must overlap the triangle's height range, then the XZ circle
// (radius CapsuleRadius) is pushed out of the projected triangle.
//
// The keep's concave shape is ONE-SIDED, like the original scene's
// ConcavePolygonShape3D with backface_collision=false and outward faces
// (route probes: all four walls block an outside approach at ≈4.89 m and
// pass an inside exit — the spawn at (0,-4) walks out through the north
// wall). Front = -(v1-v0)×(v2-v0): the mesh winds its wall faces with
// the cross product pointing inward. A capsule whose center is on the
// back side passes through instead of being pinned inside the tower.
func capsuleTrianglePush(pos Vec3, tr *wallTriangle) (Vec3, bool) {
	segLo := pos.Y + CapsuleRadius
	segHi := pos.Y + CapsuleHeight - CapsuleRadius
	if segLo >= tr.maxY || segHi <= tr.minY {
		return Vec3{}, false
	}
	cx, cz := pos.X, pos.Z
	// Broadphase: circle AABB vs triangle XZ bbox.
	if cx+CapsuleRadius < tr.minX || cx-CapsuleRadius > tr.maxX ||
		cz+CapsuleRadius < tr.minZ || cz-CapsuleRadius > tr.maxZ {
		return Vec3{}, false
	}
	u := tr.v[1].Sub(tr.v[0])
	w := tr.v[2].Sub(tr.v[0])
	n := u.Cross(w)
	nLen := n.Length()
	if nLen == 0 {
		return Vec3{}, false
	}
	front := n.Scale(-1 / nLen)
	mid := Vec3{cx, pos.Y + CapsuleHeight*0.5, cz}
	if mid.Sub(tr.v[0]).Dot(front) < 0 {
		return Vec3{}, false // back side: pass through (one-sided wall)
	}
	frontH := Vec3{front.X, 0, front.Z}
	fhLen := frontH.Length()
	if fhLen < 1e-9 {
		return Vec3{}, false
	}
	frontH = frontH.Scale(1 / fhLen)
	a := [2]float64{tr.v[0].X, tr.v[0].Z}
	b := [2]float64{tr.v[1].X, tr.v[1].Z}
	c := [2]float64{tr.v[2].X, tr.v[2].Z}
	if pointInTriangle([2]float64{cx, cz}, a, b, c) {
		// Inside the footprint on the front side: eject through the face
		// along the front normal — Godot pushes a penetrator out the front
		// (the m6 walk-out was ejected north through the wall), not
		// sideways through a nearest edge.
		d := mid.Sub(tr.v[0]).Dot(front)
		pen := CapsuleRadius - d
		if pen <= 0 {
			return Vec3{}, false
		}
		return frontH.Scale(pen), true
	}
	// Outside: contact detection via the NEAREST EDGE, but the push
	// DIRECTION is the triangle's FACE front (horizontal part), which is
	// tessellation-independent; a nearest-edge normal on a tessellated
	// wall picks diagonal edges and pins bodies instead of sliding them
	// along the wall (m6: the flee pressed at x3.65 with no northward
	// slide). The front-side gate above already guarantees the center is
	// on the colliding face, so no side flip is needed here.
	var bestDist float64 = math.Inf(1)
	edges := [][3][2]float64{
		{{a[0], a[1]}, {b[0], b[1]}, c},
		{{b[0], b[1]}, {c[0], c[1]}, a},
		{{c[0], c[1]}, {a[0], a[1]}, b},
	}
	for _, e := range edges {
		cp := closest2D([2]float64{cx, cz}, e[0], e[1])
		dx, dz := cx-cp[0], cz-cp[1]
		d := math.Hypot(dx, dz)
		if d < bestDist {
			bestDist = d
		}
	}
	if bestDist >= CapsuleRadius {
		return Vec3{}, false
	}
	pen := CapsuleRadius - bestDist
	if pen <= 0 {
		return Vec3{}, false
	}
	return frontH.Scale(pen), true
}

// pointInTriangleEroded is pointInTriangle with a margin: a sight sample
// must be at least margin inside every edge to count as crossing the wall.
// Sight lines that graze a wall's corner (the m5 fight at the keep's SW
// corner, within cm of the edge) are not treated as blocked, while samples
// deep inside the door frame or the keep still are.
func pointInTriangleEroded(p, a, b, c [2]float64, margin float64) bool {
	if !pointInTriangle(p, a, b, c) {
		return false
	}
	d1 := closest2D(p, a, b)
	d2 := closest2D(p, b, c)
	d3 := closest2D(p, c, a)
	dist := func(cp [2]float64) float64 {
		dx, dz := p[0]-cp[0], p[1]-cp[1]
		return math.Hypot(dx, dz)
	}
	m := dist(d1)
	if d := dist(d2); d < m {
		m = d
	}
	if d := dist(d3); d < m {
		m = d
	}
	return m >= margin
}

// pointInTriangle: same-side barycentric test in XZ.
func pointInTriangle(p, a, b, c [2]float64) bool {
	d1 := sign2D(p, a, b)
	d2 := sign2D(p, b, c)
	d3 := sign2D(p, c, a)
	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNeg && hasPos)
}

func sign2D(p1, p2, p3 [2]float64) float64 {
	return (p1[0]-p3[0])*(p2[1]-p3[1]) - (p2[0]-p3[0])*(p1[1]-p3[1])
}

// closest2D returns the closest point on segment p0-p1 to c.
func closest2D(c, p0, p1 [2]float64) [2]float64 {
	dx, dy := p1[0]-p0[0], p1[1]-p0[1]
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return p0
	}
	t := ((c[0]-p0[0])*dx + (c[1]-p0[1])*dy) / lenSq
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	return [2]float64{p0[0] + dx*t, p0[1] + dy*t}
}

// capsuleBoxPush returns the world push that separates the capsule segment
// from the box, ok=false when there is no horizontal contact (or the only
// escape is vertical: floor/ceiling, owned by the floor probe).
func capsuleBoxPush(pos Vec3, b *orientedBox) (Vec3, bool) {
	// Vertical overlap of the capsule segment with the box?
	segLo := pos.Y + CapsuleRadius
	segHi := pos.Y + CapsuleHeight - CapsuleRadius
	if segLo >= b.aabbMax.Y || segHi <= b.aabbMin.Y {
		return Vec3{}, false
	}
	// Closest point between the segment and the box, in box-local space
	// (p_local = Aᵀ·(p-center) — translation alone left rotated boxes such
	// as the audit's crates misaligned). Iterative clamp: fixed iteration
	// count, deterministic.
	dLo := Vec3{pos.X, segLo, pos.Z}.Sub(b.center)
	dHi := Vec3{pos.X, segHi, pos.Z}.Sub(b.center)
	a := Vec3{b.axes[0].Dot(dLo), b.axes[1].Dot(dLo), b.axes[2].Dot(dLo)}
	bp := Vec3{b.axes[0].Dot(dHi), b.axes[1].Dot(dHi), b.axes[2].Dot(dHi)}
	q := clampPointToBox(a.Add(bp).Scale(0.5), b.half)
	var onSeg Vec3
	for iter := 0; iter < 4; iter++ {
		onSeg = closestPointOnSegment(q, a, bp)
		q = clampPointToBox(onSeg, b.half)
	}
	delta := onSeg.Sub(q)
	dist := delta.Length()
	if dist >= CapsuleRadius {
		return Vec3{}, false
	}
	var localPush Vec3
	if dist > 1e-9 {
		localPush = delta.Scale((CapsuleRadius - dist) / dist)
	} else {
		// Segment center inside the box: escape along the shallowest face.
		depths := [3]float64{b.half.X - math.Abs(onSeg.X),
			b.half.Y - math.Abs(onSeg.Y), b.half.Z - math.Abs(onSeg.Z)}
		axis := 0
		if depths[1] < depths[axis] {
			axis = 1
		}
		if depths[2] < depths[axis] {
			axis = 2
		}
		sign := 1.0
		if onSeg.Comp(axis) < 0 {
			sign = -1
		}
		localPush = [3]Vec3{{sign, 0, 0}, {0, sign, 0}, {0, 0, sign}}[axis].Scale(depths[axis] + CapsuleRadius)
	}
	// World push: local axes are the box basis columns.
	world := b.axes[0].Scale(localPush.X).
		Add(b.axes[1].Scale(localPush.Y)).
		Add(b.axes[2].Scale(localPush.Z))
	// Vertical escape (floor/ceiling contact) is owned by the floor probe:
	// standing on a ramp or under a walkway must not eject the capsule.
	if len := world.Length(); len > 1e-12 && math.Abs(world.Y)/len >= pushNormalMaxY {
		return Vec3{}, false
	}
	return world, true
}

// capsuleCylinderPush separates the capsule from a world-up cylinder.
func capsuleCylinderPush(pos Vec3, c *verticalCylinder) (Vec3, bool) {
	segLo := pos.Y + CapsuleRadius
	segHi := pos.Y + CapsuleHeight - CapsuleRadius
	if segLo >= c.center.Y+c.halfY || segHi <= c.center.Y-c.halfY {
		return Vec3{}, false
	}
	dx := pos.X - c.center.X
	dz := pos.Z - c.center.Z
	dist := math.Hypot(dx, dz)
	minDist := c.radius + CapsuleRadius
	if dist >= minDist {
		return Vec3{}, false
	}
	if dist < 1e-9 {
		return Vec3{CapsuleRadius, 0, 0}, true
	}
	push := minDist - dist
	return Vec3{dx / dist * push, 0, dz / dist * push}, true
}

// cancelVelocity removes the velocity component along the push direction
// (the slide: keep the tangential motion).
func cancelVelocity(vel *Vec3, push Vec3) {
	n := push.Normalize()
	into := vel.Dot(n)
	if into < 0 {
		*vel = vel.Sub(n.Scale(into))
	}
}

// clampPointToBox clamps a local point to the box half extents.
func clampPointToBox(p, half Vec3) Vec3 {
	return Vec3{
		X: math.Max(-half.X, math.Min(half.X, p.X)),
		Y: math.Max(-half.Y, math.Min(half.Y, p.Y)),
		Z: math.Max(-half.Z, math.Min(half.Z, p.Z)),
	}
}

// closestPointOnSegment returns the closest point on segment [s0,s1] to p.
func closestPointOnSegment(p, s0, s1 Vec3) Vec3 {
	d := s1.Sub(s0)
	lenSq := d.LengthSq()
	if lenSq == 0 {
		return s0
	}
	t := p.Sub(s0).Dot(d) / lenSq
	t = math.Max(0, math.Min(1, t))
	return s0.Add(d.Scale(t))
}

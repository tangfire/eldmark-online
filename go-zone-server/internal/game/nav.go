package game

// M6-3B: server-side navigation for NPCs on the real exported collision
// geometry (vado_gris). The original server steers through Godot's
// NavigationServer3D navmesh with gate links (scripts/server/ai/
// npc_navigation.gd); the Go slice has no navmesh, so this file builds a
// deterministic walkable cell graph straight from the same Geometry the
// movement uses:
//
//   - cell grid 1 m, built lazily per 8x8 m tile and cached (bounded);
//   - a cell layer is a floor surface (heightfield or a walkable box top:
//     yard, ramp, walkway, crate top) where the real capsule does not
//     intersect any movement blocker (the same push rules as
//     SlideCapsuleEx, including the one-sided keep walls);
//   - an edge connects adjacent layers whose height difference is a step
//     and whose midpoint capsule (at the lower surface, the height the tick
//     uses before the floor snap) is free and whose floor continues (no
//     gap, no ramp side entry); edges that touch the realm gate box are
//     flagged and filtered at query time by GateBlocker + realm;
//   - A* (octile heuristic, deterministic tie-break, bounded expansions)
//     returns the reachable path; a straight-line shortcut pass
//     (string pulling) validates every sample with the same capsule/floor
//     rules, so a shortcut never crosses a ramp side or a wall corner.
//
// Everything is derived from the map data at runtime (no hard-coded
// coordinates). Tiles are built on demand and cached; a search never reads
// files or waits on the network and is bounded by NpcNavMaxExpansions.

import (
	"container/heap"
	"math"
	"sort"
	"sync"
)

const (
	// NpcNavCellSize is the nav grid cell (m). 1 m keeps the 2 m walkway
	// and the 2 m ramp passable (one row / two columns of cells) while
	// keeping the tile build and the A* small.
	NpcNavCellSize = 1.0
	// NpcNavTileCells is the tile edge in cells (8 m tiles).
	NpcNavTileCells = 8
	// NpcNavTileSize is the tile edge in metres.
	NpcNavTileSize = NpcNavCellSize * NpcNavTileCells
	// NpcNavMaxStep is the largest height difference between two connected
	// cells (m): ramp cells rise ~0.49 m per metre, the ramp foot is a
	// ~0.2-0.3 m lip, the walkway edge drops 3.35 m (never an edge).
	NpcNavMaxStep = 0.62
	// NpcNavMinClearance is the minimum vertical room (m) a lower surface
	// layer needs below the next higher surface of the same cell to be a
	// walkable layer (the capsule is 1.8 m tall). It drops the yard
	// "layer" under the low half of a ramp slab (clearance 0.2-1.7 m):
	// the capsule does not fit there and the floor probe snaps it onto the
	// ramp edge, which made a patrolling guard clip the ramp side.
	NpcNavMinClearance = CapsuleHeight
	// NpcNavMaxExpansions bounds one A* search (cells popped).
	NpcNavMaxExpansions = 4096
	// NpcNavMaxTiles bounds the tile cache (FIFO eviction, rebuilt
	// deterministically if a query returns to an evicted area).
	NpcNavMaxTiles = 256
	// NpcNavMaxPathNodes bounds a returned path (grid nodes before smoothing).
	NpcNavMaxPathNodes = 512
	// NpcNavMaxSmoothSkip is how many grid nodes a shortcut may skip.
	NpcNavMaxSmoothSkip = 32
	// NpcNavStartSnap / NpcNavGoalSnap: how far (horizontally) from the
	// requested point a standable cell may be to anchor a search.
	NpcNavStartSnap = 1.5
	NpcNavGoalSnap  = 1.5
	// NpcNavFloorTol is how far the floor under a line may be from the
	// line's height (m) before it counts as a ledge/gap/ramp side.
	NpcNavFloorTol = 0.30
	// NpcNavWalkStep is the straight-line check sampling step (m).
	NpcNavWalkStep = 0.10
	// NpcNavCapsuleSkin is the contact depth (m) treated as resting contact
	// instead of penetration. The capsule is a vertical segment plus the
	// capsule radius while a ramp is sloped (~26° in the fort): resting on
	// the ramp gives 0.04 m of apparent penetration, so 0.08 allows resting
	// on a ramp while a real ceiling (the ramp slab underside / walkway
	// slab through the capsule) is still blocked.
	NpcNavCapsuleSkin = 0.08
	// NpcSameFloorTol is the vertical tolerance (m) for "same walkable
	// floor" decisions outside the grid: patrol/return arrival, waypoint
	// advance and melee reach. A guard can only step NpcNavMaxStep per
	// edge, so two points further apart vertically are on different floors
	// (the yard under the walkway is 3.3 m below it).
	NpcSameFloorTol = NpcNavMaxStep

	// Steering constants from hfsm_brain.gd (_steer).
	NpcDirectDistance  = 4.0 // DIRECT_DISTANCE
	NpcDirectMaxHeight = 1.2 // DIRECT_MAX_HEIGHT
	// NpcRepathTicks is the upstream REPATH_TICKS (45). The Go steering
	// does not repath on a fixed timer while the goal is unchanged: a
	// smoothed path is not prefix-stable, so re-smoothing from between two
	// waypoints sent a guard back to an earlier shortcut node (M6-3B.1).
	// Replans are triggered by a missing path, goal movement, a gate state
	// change, a cleared path (stuck) or the path ending short of the goal.
	NpcRepathTicks        = 45  // REPATH_TICKS (upstream cadence, see above)
	NpcRepathGoalDistance = 1.5 // REPATH_GOAL_DISTANCE
	// NpcNavFailBackoffTicks / Jitter bound repeated searches after a failed
	// search for the same goal (M7-04): airborne/jumping targets and targets
	// in an isolated nav component were re-searching on every 6-tick think
	// (up to 4096 A* expansions each). A failed search now waits 1–2 s
	// (60 ticks + netID phase) before retrying an unchanged goal/gate; a goal
	// move > NpcRepathGoalDistance, a vertical change > NpcSameFloorTol
	// (target landing/changing floor) or a gate change retries immediately.
	// Normal (successful) chase is not affected.
	NpcNavFailBackoffTicks       = 60
	NpcNavFailBackoffJitterTicks = 60
	NpcWaypointDistance          = 0.8 // WAYPOINT_DISTANCE

	// Navigation progress detection (M6-3B.2): while a path exists and the
	// plan asks to move, the distance to the current waypoint must improve
	// by at least NpcNavProgressMin within NpcNavNoProgressTicks; otherwise
	// the path is dropped (one bounded replan on the next steer) and a
	// stall counted. NpcNavStallMax consecutive stalls without any waypoint
	// advance fall back to the same bounded recovery as MAX_STUCK.
	NpcNavProgressMin     = 0.5 // m closer to the current waypoint counts as progress
	NpcNavNoProgressTicks = 300 // 5 s at 60 Hz without progress -> stall
	NpcNavStallMax        = 3   // consecutive stalls -> bounded recovery
)

// --- spatial index ----------------------------------------------------------

// navIndex is the XZ spatial hash over the geometry shapes used by the nav
// queries (the flat 624-box scan of SlideCapsuleEx/FloorAt is too slow for
// on-demand cell/edge probes). Read-only after build; the query stamps are
// only touched while the owning navGrid's mutex is held.
type navIndex struct {
	g     *Geometry
	cell  float64
	boxes map[int64][]int32
	cyls  map[int64][]int32
	tris  map[int64][]int32

	boxStamp, cylStamp, triStamp []uint32
	stamp                        uint32
}

func navKey(ix, iz int) int64 { return int64(ix)<<32 | int64(uint32(iz)) }

func newNavIndex(g *Geometry) *navIndex {
	x := &navIndex{g: g, cell: 4.0, boxes: map[int64][]int32{},
		cyls: map[int64][]int32{}, tris: map[int64][]int32{},
		boxStamp: make([]uint32, len(g.boxes)),
		cylStamp: make([]uint32, len(g.cylinders)),
		triStamp: make([]uint32, len(g.wallTris))}
	add := func(m map[int64][]int32, i int32, minX, maxX, minZ, maxZ float64) {
		ix0, ix1 := int(math.Floor(minX/x.cell)), int(math.Floor(maxX/x.cell))
		iz0, iz1 := int(math.Floor(minZ/x.cell)), int(math.Floor(maxZ/x.cell))
		for ix := ix0; ix <= ix1; ix++ {
			for iz := iz0; iz <= iz1; iz++ {
				k := navKey(ix, iz)
				m[k] = append(m[k], i)
			}
		}
	}
	for i := range g.boxes {
		b := &g.boxes[i]
		add(x.boxes, int32(i), b.aabbMin.X, b.aabbMax.X, b.aabbMin.Z, b.aabbMax.Z)
	}
	for i := range g.cylinders {
		c := &g.cylinders[i]
		add(x.cyls, int32(i), c.center.X-c.radius, c.center.X+c.radius,
			c.center.Z-c.radius, c.center.Z+c.radius)
	}
	for i := range g.wallTris {
		t := &g.wallTris[i]
		add(x.tris, int32(i), t.minX, t.maxX, t.minZ, t.maxZ)
	}
	return x
}

func (x *navIndex) nextStamp() uint32 {
	x.stamp++
	if x.stamp == 0 {
		for i := range x.boxStamp {
			x.boxStamp[i] = 0
		}
		for i := range x.cylStamp {
			x.cylStamp[i] = 0
		}
		for i := range x.triStamp {
			x.triStamp[i] = 0
		}
		x.stamp = 1
	}
	return x.stamp
}

func (x *navIndex) queryBoxes(minX, maxX, minZ, maxZ float64, fn func(i int32)) {
	st := x.nextStamp()
	ix0, ix1 := int(math.Floor(minX/x.cell)), int(math.Floor(maxX/x.cell))
	iz0, iz1 := int(math.Floor(minZ/x.cell)), int(math.Floor(maxZ/x.cell))
	for ix := ix0; ix <= ix1; ix++ {
		for iz := iz0; iz <= iz1; iz++ {
			for _, i := range x.boxes[navKey(ix, iz)] {
				if x.boxStamp[i] == st {
					continue
				}
				x.boxStamp[i] = st
				fn(i)
			}
		}
	}
}

func (x *navIndex) queryCyls(minX, maxX, minZ, maxZ float64, fn func(i int32)) {
	st := x.nextStamp()
	ix0, ix1 := int(math.Floor(minX/x.cell)), int(math.Floor(maxX/x.cell))
	iz0, iz1 := int(math.Floor(minZ/x.cell)), int(math.Floor(maxZ/x.cell))
	for ix := ix0; ix <= ix1; ix++ {
		for iz := iz0; iz <= iz1; iz++ {
			for _, i := range x.cyls[navKey(ix, iz)] {
				if x.cylStamp[i] == st {
					continue
				}
				x.cylStamp[i] = st
				fn(i)
			}
		}
	}
}

func (x *navIndex) queryTris(minX, maxX, minZ, maxZ float64, fn func(i int32)) {
	st := x.nextStamp()
	ix0, ix1 := int(math.Floor(minX/x.cell)), int(math.Floor(maxX/x.cell))
	iz0, iz1 := int(math.Floor(minZ/x.cell)), int(math.Floor(maxZ/x.cell))
	for ix := ix0; ix <= ix1; ix++ {
		for iz := iz0; iz <= iz1; iz++ {
			for _, i := range x.tris[navKey(ix, iz)] {
				if x.triStamp[i] == st {
					continue
				}
				x.triStamp[i] = st
				fn(i)
			}
		}
	}
}

// navCapsuleBoxBlocked reports whether the capsule at pos overlaps a
// movement-blocking box. Unlike capsuleBoxPush (the movement resolver), a
// vertical-dominant contact is NOT ignored when the box is above the
// capsule: a low ceiling/overhang (the underside of a ramp slab or a
// walkway slab through the capsule) leaves no headroom and blocks even
// though the tick skips vertical pushes. A box below the capsule is a floor
// or a step-up within the floor snap (ramp foot, ramp surface).
func navCapsuleBoxBlocked(pos Vec3, b *orientedBox) bool {
	segLo := pos.Y + CapsuleRadius
	segHi := pos.Y + CapsuleHeight - CapsuleRadius
	if segLo >= b.aabbMax.Y || segHi <= b.aabbMin.Y {
		return false
	}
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
		return false
	}
	if dist <= 1e-9 {
		return true // the capsule segment passes through the box volume
	}
	localPush := delta.Scale((CapsuleRadius - dist) / dist)
	world := b.axes[0].Scale(localPush.X).
		Add(b.axes[1].Scale(localPush.Y)).
		Add(b.axes[2].Scale(localPush.Z))
	l := world.Length()
	if l <= 1e-12 {
		return false
	}
	if math.Abs(world.Y)/l < pushNormalMaxY {
		return true // horizontal contact: wall / ramp side
	}
	if world.Y >= 0 {
		return false // box below: floor / step-up handled by the floor snap
	}
	// Box above: a ceiling blocks once the penetration exceeds resting skin.
	return (CapsuleRadius - dist) > NpcNavCapsuleSkin
}

// capsuleAt reports whether the capsule at pos (feet at pos.Y) overlaps any
// movement blocker (horizontal wall/side contact as the tick resolves it,
// plus ceilings: see navCapsuleBoxBlocked), and whether the only contact is
// a realm gate box (flagged, so the caller decides by realm/gate state).
func (x *navIndex) capsuleAt(pos Vec3) (blocked, gate bool) {
	minX, maxX := pos.X-CapsuleRadius, pos.X+CapsuleRadius
	minZ, maxZ := pos.Z-CapsuleRadius, pos.Z+CapsuleRadius
	x.queryBoxes(minX, maxX, minZ, maxZ, func(i int32) {
		b := &x.g.boxes[i]
		if !b.worldBlock && !b.realmGate {
			return
		}
		if b.aabbMax.X < minX || b.aabbMin.X > maxX ||
			b.aabbMax.Z < minZ || b.aabbMin.Z > maxZ {
			return
		}
		if !navCapsuleBoxBlocked(pos, b) {
			return
		}
		if b.realmGate {
			gate = true
			return
		}
		if b.worldBlock {
			blocked = true
		}
	})
	x.queryCyls(minX, maxX, minZ, maxZ, func(i int32) {
		c := &x.g.cylinders[i]
		if !c.worldBlock {
			return
		}
		if _, ok := capsuleCylinderPush(pos, c); ok {
			blocked = true
		}
	})
	x.queryTris(minX, maxX, minZ, maxZ, func(i int32) {
		if _, ok := capsuleTrianglePush(pos, &x.g.wallTris[i]); ok {
			blocked = true
		}
	})
	return blocked, gate
}

// floorLayers enumerates every walkable surface at (x,z): the heightfield
// and the top faces of the boxes whose top is a floor (normal.y above
// floorNormalMinY, same rule as FloorAt). Sorted ascending, deduplicated.
func (x *navIndex) floorLayers(x0, z0 float64) []float64 {
	ys := make([]float64, 0, 4)
	if h, ok := x.g.heightAt(x0, z0); ok {
		ys = append(ys, h)
	}
	x.queryBoxes(x0, x0, z0, z0, func(i int32) {
		b := &x.g.boxes[i]
		ny := b.axes[1]
		if ny.Y < floorNormalMinY {
			return
		}
		py := (b.half.Y + ny.Dot(b.center) - ny.X*x0 - ny.Z*z0) / ny.Y
		local := Vec3{x0, py, z0}.Sub(b.center)
		if math.Abs(b.axes[0].Dot(local)) > b.half.X+1e-4 ||
			math.Abs(b.axes[2].Dot(local)) > b.half.Z+1e-4 {
			return
		}
		ys = append(ys, py)
	})
	sort.Float64s(ys)
	ded := ys[:0]
	for _, y := range ys {
		if len(ded) > 0 && math.Abs(y-ded[len(ded)-1]) < 0.08 {
			continue
		}
		ded = append(ded, y)
	}
	// Keep a layer only if there is capsule-height clearance below the next
	// higher surface (walk from the top down): the yard under the low part
	// of a ramp is not a walkable layer (the capsule does not fit and the
	// floor probe snaps it onto the ramp edge).
	out := make([]float64, 0, len(ded))
	for i := len(ded) - 1; i >= 0; i-- {
		if len(out) > 0 && out[len(out)-1]-ded[i] < NpcNavMinClearance {
			continue
		}
		out = append(out, ded[i])
	}
	// out is descending; return ascending
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// floorBelow is the highest walkable surface at (x,z) not above limit.
func (x *navIndex) floorBelow(x0, z0, limit float64) (float64, bool) {
	best := math.Inf(-1)
	found := false
	if h, ok := x.g.heightAt(x0, z0); ok && h <= limit && h > best {
		best, found = h, true
	}
	x.queryBoxes(x0, x0, z0, z0, func(i int32) {
		b := &x.g.boxes[i]
		ny := b.axes[1]
		if ny.Y < floorNormalMinY {
			return
		}
		py := (b.half.Y + ny.Dot(b.center) - ny.X*x0 - ny.Z*z0) / ny.Y
		if py > limit || py <= best {
			return
		}
		local := Vec3{x0, py, z0}.Sub(b.center)
		if math.Abs(b.axes[0].Dot(local)) > b.half.X+1e-4 ||
			math.Abs(b.axes[2].Dot(local)) > b.half.Z+1e-4 {
			return
		}
		best, found = py, true
	})
	return best, found
}

// --- tile grid --------------------------------------------------------------

// navLayer is one walkable surface of a cell plus its lazily evaluated edge
// cache (8 neighbour directions, bit per target layer of the neighbour).
type navLayer struct {
	y     float64
	gate  bool // capsule at this cell overlaps a realm gate box
	state [8]uint8
	mask  [8]uint8
	egate [8]uint8
}

type navCell struct {
	layers []navLayer
}

type navTile struct {
	tx, tz int
	cells  [NpcNavTileCells * NpcNavTileCells]navCell
}

type navGrid struct {
	g     *Geometry
	idx   *navIndex
	mu    sync.Mutex
	tiles map[[2]int]*navTile
	order [][2]int
	// counters (tests/telemetry)
	tileBuilds    uint64
	tileEvictions uint64
	cellBuilds    uint64
	edgeChecks    uint64
}

var navDirs = [8][2]int{{1, 0}, {1, 1}, {0, 1}, {-1, 1}, {-1, 0}, {-1, -1}, {0, -1}, {1, -1}}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

func newNavGrid(g *Geometry) *navGrid {
	return &navGrid{g: g, idx: newNavIndex(g), tiles: map[[2]int]*navTile{}}
}

func (n *navGrid) cellCenter(gx, gz int) (float64, float64) {
	return (float64(gx) + 0.5) * NpcNavCellSize, (float64(gz) + 0.5) * NpcNavCellSize
}

func (n *navGrid) tile(tx, tz int) *navTile {
	k := [2]int{tx, tz}
	if t := n.tiles[k]; t != nil {
		return t
	}
	t := &navTile{tx: tx, tz: tz}
	for j := 0; j < NpcNavTileCells; j++ {
		for i := 0; i < NpcNavTileCells; i++ {
			cx := (float64(tx*NpcNavTileCells+i) + 0.5) * NpcNavCellSize
			cz := (float64(tz*NpcNavTileCells+j) + 0.5) * NpcNavCellSize
			ys := n.idx.floorLayers(cx, cz)
			cell := &t.cells[j*NpcNavTileCells+i]
			for _, y := range ys {
				blocked, gate := n.idx.capsuleAt(Vec3{X: cx, Y: y, Z: cz})
				if blocked {
					continue
				}
				cell.layers = append(cell.layers, navLayer{y: y, gate: gate})
				n.cellBuilds++
			}
		}
	}
	n.tiles[k] = t
	n.order = append(n.order, k)
	n.tileBuilds++
	if len(n.order) > NpcNavMaxTiles {
		old := n.order[0]
		n.order = n.order[1:]
		delete(n.tiles, old)
		n.tileEvictions++
	}
	return t
}

func (n *navGrid) cell(gx, gz int) *navCell {
	tx, tz := floorDiv(gx, NpcNavTileCells), floorDiv(gz, NpcNavTileCells)
	t := n.tile(tx, tz)
	return &t.cells[(gz-tz*NpcNavTileCells)*NpcNavTileCells+(gx-tx*NpcNavTileCells)]
}

// --- walk checks ------------------------------------------------------------

// gateBlocksRealm mirrors GateBlocker.blocks for a realm code (0 = NPC /
// neutral: never blocked by a gate; broken: open to everyone; owner: passes).
func gateBlocksRealm(realm int, gate *GateBlocker) bool {
	return gate.blocks(realm)
}

// edgeCheck validates the walk between two adjacent grid nodes. The capsule
// is tested at the LOWER endpoint height (what the tick uses before the
// floor snap raises the feet along a ramp): that is what rejects stepping
// onto the side of RampaNorte/RampaSur from the yard. The floor must
// continue along the edge (no gap, no ledge).
func (n *navGrid) edgeCheck(ax, ay, az, bx, by, bz float64) (ok, gate bool) {
	if math.Abs(by-ay) > NpcNavMaxStep {
		return false, false
	}
	low := math.Min(ay, by)
	var samples []float64
	if ax != bx && az != bz {
		samples = []float64{0.2, 0.4, 0.6, 0.8}
	} else {
		samples = []float64{0.25, 0.5, 0.75}
	}
	for _, t := range samples {
		x := ax + (bx-ax)*t
		z := az + (bz-az)*t
		y := ay + (by-ay)*t
		f, okF := n.idx.floorBelow(x, z, y+NpcNavFloorTol)
		if !okF || f < y-NpcNavFloorTol-0.05 || f > y+NpcNavFloorTol {
			return false, false
		}
		bl, g := n.idx.capsuleAt(Vec3{X: x, Y: low - 0.04, Z: z})
		if bl {
			return false, false
		}
		if g {
			gate = true
		}
	}
	return true, gate
}

// hasReachableLayer reports whether the cell (gx,gz) has a layer within a
// step of y; used for the diagonal corner rule.
func (n *navGrid) hasReachableLayer(gx, gz int, y float64) bool {
	for i := range n.cell(gx, gz).layers {
		if math.Abs(n.cell(gx, gz).layers[i].y-y) <= NpcNavMaxStep {
			return true
		}
	}
	return false
}

// layerMask returns the neighbour mask for direction d (cached).
func (n *navGrid) layerMask(gx, gz, li, d int) (uint8, uint8) {
	layer := &n.cell(gx, gz).layers[li]
	if layer.state[d] != 0 {
		return layer.mask[d], layer.egate[d]
	}
	// compute only direction d
	dir := navDirs[d]
	n.edgeChecks++
	ax, az := n.cellCenter(gx, gz)
	nx, nz := gx+dir[0], gz+dir[1]
	nc := n.cell(nx, nz)
	var m, gm uint8
	bx, bz := n.cellCenter(nx, nz)
	for ti := range nc.layers {
		tl := &nc.layers[ti]
		if math.Abs(tl.y-layer.y) > NpcNavMaxStep {
			continue
		}
		if dir[0] != 0 && dir[1] != 0 {
			if !n.hasReachableLayer(gx+dir[0], gz, layer.y) ||
				!n.hasReachableLayer(gx, gz+dir[1], layer.y) {
				continue
			}
		}
		ok, g := n.edgeCheck(ax, layer.y, az, bx, tl.y, bz)
		if !ok {
			continue
		}
		m |= 1 << uint(ti)
		if g {
			gm |= 1 << uint(ti)
		}
	}
	layer.state[d] = 1
	layer.mask[d] = m
	layer.egate[d] = gm
	return m, gm
}

// --- A* ---------------------------------------------------------------------

type navNode struct {
	gx, gz int32
	li     int8
}

type navOpenItem struct {
	node navNode
	idx  int32
	f, h float64
}

type navOpenHeap []navOpenItem

func (h navOpenHeap) Len() int { return len(h) }
func (h navOpenHeap) Less(i, j int) bool {
	if h[i].f != h[j].f {
		return h[i].f < h[j].f
	}
	if h[i].h != h[j].h {
		return h[i].h < h[j].h
	}
	a, b := h[i].node, h[j].node
	if a.gx != b.gx {
		return a.gx < b.gx
	}
	if a.gz != b.gz {
		return a.gz < b.gz
	}
	return a.li < b.li
}
func (h navOpenHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *navOpenHeap) Push(x any)   { *h = append(*h, x.(navOpenItem)) }
func (h *navOpenHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

// snapNode finds the standable node closest to p (horizontally within snap,
// vertically within one navigation step so stacked floors never mix) that
// is usable for realm/gate.
func (n *navGrid) snapNode(p Vec3, snap float64, realm int, gate *GateBlocker) (navNode, bool) {
	blockedGate := gateBlocksRealm(realm, gate)
	cx := int(math.Floor(p.X / NpcNavCellSize))
	cz := int(math.Floor(p.Z / NpcNavCellSize))
	rad := int(math.Ceil(snap / NpcNavCellSize))
	best := math.Inf(1)
	var bestNode navNode
	found := false
	for dx := -rad; dx <= rad; dx++ {
		for dz := -rad; dz <= rad; dz++ {
			gx, gz := cx+dx, cz+dz
			ccx, ccz := n.cellCenter(gx, gz)
			hd := math.Hypot(ccx-p.X, ccz-p.Z)
			if hd > snap {
				continue
			}
			layers := n.cell(gx, gz).layers
			for li := range layers {
				l := &layers[li]
				if math.Abs(l.y-p.Y) > NpcSameFloorTol {
					continue
				}
				if l.gate && blockedGate {
					continue
				}
				d := hd + 0.25*math.Abs(l.y-p.Y)
				if d < best {
					best = d
					bestNode = navNode{int32(gx), int32(gz), int8(li)}
					found = true
				}
			}
		}
	}
	return bestNode, found
}

func navHeuristic(ax, az, bx, bz int32) float64 {
	dx := math.Abs(float64(ax - bx))
	dz := math.Abs(float64(az - bz))
	diag := math.Min(dx, dz)
	return (dx + dz - 2*diag + diag*math.Sqrt2) * NpcNavCellSize
}

// NavFailReason classifies why a bounded navigation search did not reach its
// goal (M7-03 §C: observed failure classification, not inferred from totals).
type NavFailReason uint8

const (
	NavFailNone NavFailReason = iota
	NavFailNoGeometry
	NavFailStartSnap
	NavFailGoalSnap
	NavFailBudget
	NavFailUnreachable
	NavFailPathTooLong
)

func (r NavFailReason) String() string {
	switch r {
	case NavFailNone:
		return "ok"
	case NavFailNoGeometry:
		return "no_geometry"
	case NavFailStartSnap:
		return "start_snap_failed"
	case NavFailGoalSnap:
		return "goal_snap_failed"
	case NavFailBudget:
		return "search_budget_exhausted"
	case NavFailUnreachable:
		return "unreachable"
	case NavFailPathTooLong:
		return "path_too_long"
	}
	return "unknown"
}

// findPath runs the bounded A* from the snapped start to the snapped goal.
// Returns the path of cell centers (start first) and whether the goal node
// was reached; when it was not, the path ends at the explored node closest
// to the goal (the original navmesh returns the reachable point closest to
// the destination too). The failure reason and expansions are returned for
// the M7-03 diagnostics (counters/ring) without changing the path contract.
func (n *navGrid) findPath(from, to Vec3, realm int, gate *GateBlocker) ([]Vec3, bool, NavFailReason, int) {
	start, okS := n.snapNode(from, NpcNavStartSnap, realm, gate)
	if !okS {
		return nil, false, NavFailStartSnap, 0
	}
	goal, okG := n.snapNode(to, NpcNavGoalSnap, realm, gate)
	if !okG {
		return nil, false, NavFailGoalSnap, 0
	}
	blockedGate := gateBlocksRealm(realm, gate)

	index := map[navNode]int32{}
	nodes := make([]navNode, 0, 64)
	gs := make([]float64, 0, 64)
	parent := make([]int32, 0, 64)
	closed := make([]bool, 0, 64)
	add := func(nd navNode, g float64, par int32) int32 {
		index[nd] = int32(len(nodes))
		nodes = append(nodes, nd)
		gs = append(gs, g)
		parent = append(parent, par)
		closed = append(closed, false)
		return int32(len(nodes) - 1)
	}
	h0 := navHeuristic(start.gx, start.gz, goal.gx, goal.gz)
	startIdx := add(start, 0, -1)
	open := &navOpenHeap{{node: start, idx: startIdx, f: h0, h: h0}}
	heap.Init(open)

	bestIdx := startIdx
	bestH := h0
	expansions := 0
	reached := false

	for open.Len() > 0 && expansions < NpcNavMaxExpansions {
		it := heap.Pop(open).(navOpenItem)
		ci := it.idx
		if closed[ci] {
			continue
		}
		closed[ci] = true
		expansions++
		cur := nodes[ci]
		if cur == goal {
			reached = true
			bestIdx = ci
			break
		}
		hCur := navHeuristic(cur.gx, cur.gz, goal.gx, goal.gz)
		if hCur < bestH {
			bestH = hCur
			bestIdx = ci
		}
		curLayers := n.cell(int(cur.gx), int(cur.gz)).layers
		curY := curLayers[cur.li].y
		for d, dir := range navDirs {
			mask, egate := n.layerMask(int(cur.gx), int(cur.gz), int(cur.li), d)
			if mask == 0 {
				continue
			}
			nx, nz := int(cur.gx)+dir[0], int(cur.gz)+dir[1]
			nLayers := n.cell(nx, nz).layers
			stepCost := NpcNavCellSize
			if dir[0] != 0 && dir[1] != 0 {
				stepCost = NpcNavCellSize * math.Sqrt2
			}
			for ti := range nLayers {
				if mask&(1<<uint(ti)) == 0 {
					continue
				}
				tl := &nLayers[ti]
				if tl.gate && blockedGate {
					continue
				}
				if egate&(1<<uint(ti)) != 0 && blockedGate {
					continue
				}
				nd := navNode{int32(nx), int32(nz), int8(ti)}
				g := gs[ci] + stepCost + 0.05*math.Abs(tl.y-curY)
				if idx, seen := index[nd]; seen {
					if closed[idx] || g >= gs[idx] {
						continue
					}
					gs[idx] = g
					parent[idx] = ci
					h := navHeuristic(nd.gx, nd.gz, goal.gx, goal.gz)
					heap.Push(open, navOpenItem{node: nd, idx: idx, f: g + h, h: h})
					continue
				}
				ni := add(nd, g, ci)
				h := navHeuristic(nd.gx, nd.gz, goal.gx, goal.gz)
				heap.Push(open, navOpenItem{node: nd, idx: ni, f: g + h, h: h})
			}
		}
	}
	// reconstruct
	var chain []int32
	for i := bestIdx; i >= 0; i = parent[i] {
		chain = append(chain, i)
	}
	reason := NavFailNone
	if !reached {
		if expansions >= NpcNavMaxExpansions {
			reason = NavFailBudget
		} else {
			reason = NavFailUnreachable
		}
	}
	if len(chain) > NpcNavMaxPathNodes {
		return nil, false, NavFailPathTooLong, expansions
	}
	path := make([]Vec3, 0, len(chain))
	for i := len(chain) - 1; i >= 0; i-- {
		nd := nodes[chain[i]]
		cx, cz := n.cellCenter(int(nd.gx), int(nd.gz))
		y := n.cell(int(nd.gx), int(nd.gz)).layers[nd.li].y
		path = append(path, Vec3{X: cx, Y: y, Z: cz})
	}
	return path, reached, reason, expansions
}

// --- straight-line walk check + smoothing ------------------------------------

// walkCheck reports whether the capsule can walk the straight line a→b on
// the real geometry: the floor continues under the line, no step above the
// floor snap, no drop and the capsule is free at every sample (gate-aware:
// a line through a gate the realm cannot pass is rejected).
func (n *navGrid) walkCheck(a, b Vec3, realm int, gate *GateBlocker) bool {
	dist := horizontalDist(a, b)
	// slope bound: the line may not climb steeper than the steps allow.
	// It also applies with (near) zero horizontal distance: two stacked
	// floors with the same projection (the yard under the walkway, 3.3 m
	// apart) are not connected by a walk, and the sampling loop below
	// rejects any remaining vertical gap at the end.
	if math.Abs(b.Y-a.Y) > NpcNavMaxStep*math.Max(1.0, dist) {
		return false
	}
	blockedGate := gateBlocksRealm(realm, gate)
	steps := int(math.Ceil(dist / NpcNavWalkStep))
	if steps < 1 {
		steps = 1
	}
	ds := dist / float64(steps)
	feet := a.Y
	for s := 1; s <= steps; s++ {
		t := float64(s) / float64(steps)
		x := a.X + (b.X-a.X)*t
		z := a.Z + (b.Z-a.Z)*t
		y := a.Y + (b.Y-a.Y)*t
		bl, g := n.idx.capsuleAt(Vec3{X: x, Y: feet - 0.04, Z: z})
		if bl {
			return false
		}
		if g && blockedGate {
			return false
		}
		f, ok := n.idx.floorBelow(x, z, feet+FloorSnap-0.02)
		if !ok {
			return false
		}
		if f < feet-0.40 {
			return false
		}
		if f > y+NpcNavFloorTol {
			return false
		}
		// The floor may only rise as fast as the walkable slope allows
		// between samples: a side entry onto a ramp slab (a jump larger
		// than the slope allows within 0.1 m) is rejected, so a shortcut
		// enters a ramp only from its foot. (The 0.02 m allowance absorbs
		// heightfield sampling noise.)
		if f > feet+NpcNavMaxStep*ds+0.02 {
			return false
		}
		feet = f
	}
	return math.Abs(feet-b.Y) <= 0.45
}

// smooth shortens a grid path by skipping nodes whenever the straight line
// between the kept node and the candidate passes walkCheck (greedy string
// pulling; the line is validated at 0.1 m, so it never clips a ramp side or
// a wall corner).
func (n *navGrid) smooth(path []Vec3, realm int, gate *GateBlocker) []Vec3 {
	if len(path) <= 2 {
		return path
	}
	out := make([]Vec3, 0, len(path))
	i := 0
	out = append(out, path[i])
	for i < len(path)-1 {
		next := i + 1
		maxJ := i + NpcNavMaxSmoothSkip
		if maxJ >= len(path) {
			maxJ = len(path) - 1
		}
		for j := maxJ; j > i+1; j-- {
			if n.walkCheck(path[i], path[j], realm, gate) {
				next = j
				break
			}
		}
		out = append(out, path[next])
		i = next
	}
	return out
}

// directOK is the short-range direct-walk test used by the steering "close"
// rule (hfsm DIRECT_DISTANCE/DIRECT_MAX_HEIGHT): the segment must actually
// be walkable on the geometry, so a target on the other side of a wall or a
// ramp side is not walked into directly.
func (n *navGrid) directOK(from, to Vec3, realm int, gate *GateBlocker) bool {
	return n.walkCheck(from, to, realm, gate)
}

// --- Geometry / World wiring -------------------------------------------------

func (g *Geometry) nav() *navGrid {
	g.navOnce.Do(func() { g.navGrid = newNavGrid(g) })
	return g.navGrid
}

// NavPath finds a walkable path for an NPC of the given realm from `from` to
// `to` on the world's geometry, filtered by the current gate state. Returns
// nil when there is no geometry or no standable node near the endpoints.
// Counters: searches, failures (goal node not reached), search time.
func (w *World) NavPath(from, to Vec3, realm int) []Vec3 {
	path, _ := w.navPathWithContext(nil, from, to, realm)
	return path
}

// navPathFromNPC is the NPC steering entry: it records the requesting body,
// target state and per-search cache work in the bounded M7-04 nav slow trace.
func (w *World) navPathFromNPC(self *Entity, from, to Vec3, realm int) ([]Vec3, NavFailReason) {
	return w.navPathWithContext(self, from, to, realm)
}

func (w *World) navPathWithContext(self *Entity, from, to Vec3, realm int) ([]Vec3, NavFailReason) {
	g := w.Arena.Geometry
	if g == nil {
		return nil, NavFailNoGeometry
	}
	ng := g.nav()
	gate := w.gateBlocker()
	ng.mu.Lock()
	tilesBefore := len(ng.tiles)
	buildsBefore := ng.tileBuilds
	evictBefore := ng.tileEvictions
	cellsBefore := ng.cellBuilds
	edgesBefore := ng.edgeChecks
	start := monotonicNanos()
	rawPath, reached, reason, expansions := ng.findPath(from, to, realm, gate)
	path := rawPath
	if len(path) > 0 {
		path = ng.smooth(path, realm, gate)
	}
	elapsed := monotonicNanos() - start
	tilesCached := len(ng.tiles)
	tileBuilds := ng.tileBuilds - buildsBefore
	tileEvictions := ng.tileEvictions - evictBefore
	cellBuilds := ng.cellBuilds - cellsBefore
	edgeChecks := ng.edgeChecks - edgesBefore
	ng.mu.Unlock()
	if elapsed < 0 {
		elapsed = 0
	}
	w.navSearches.Add(1)
	if elapsed == 0 {
		w.navSearchZero.Add(1)
	}
	w.navSearchNanos.Add(uint64(elapsed))
	for {
		cur := w.navSearchMax.Load()
		if uint64(elapsed) <= cur || w.navSearchMax.CompareAndSwap(cur, uint64(elapsed)) {
			break
		}
	}
	var rec NavSlowSearchRecord
	slowTrace := w.navSlowThresholdNs > 0 && elapsed >= w.navSlowThresholdNs
	if slowTrace {
		rec = NavSlowSearchRecord{
			Tick: w.Tick, From: from, To: to, Realm: realm,
			Reached: reached, Reason: reason.String(),
			Expansions: expansions, RawPathLen: len(rawPath), PathLen: len(path),
			ElapsedNs: elapsed, TilesCached: tilesCached,
			TilesBefore: tilesBefore, TileBuilds: tileBuilds, TileEvictions: tileEvictions,
			CellBuilds: cellBuilds, EdgeChecks: edgeChecks,
			GateBlocked: gateBlocksRealm(realm, gate),
			GateOwner: func() int {
				if gate != nil {
					return gate.Owner
				}
				return 0
			}(),
			GateBroken: gate != nil && gate.Broken,
		}
		if self != nil {
			rec.NPCNetID, rec.NPCName = self.NetID, self.Name
			if self.Npc != nil {
				rec.NPCState = uint8(self.Npc.State)
				if tid := self.Npc.targetID; tid != 0 {
					rec.TargetNetID = tid
					if te := w.Entity(tid); te != nil {
						rec.TargetName = te.Name
						rec.TargetDead = te.Dead
						rec.TargetGrounded = te.Char.Grounded
						rec.TargetY = te.Char.Pos.Y
						if te.Npc != nil {
							rec.TargetState = uint8(te.Npc.State)
						}
					}
				}
			}
		}
		w.navSlowSearches.Add(1)
		w.recordNavSlow(rec)
	}
	if !reached {
		w.navFailures.Add(1)
		switch reason {
		case NavFailStartSnap:
			w.navFailStart.Add(1)
		case NavFailGoalSnap:
			w.navFailGoal.Add(1)
		case NavFailBudget:
			w.navFailBudget.Add(1)
		case NavFailUnreachable:
			w.navFailUnreachable.Add(1)
		case NavFailPathTooLong:
			w.navFailPathLen.Add(1)
		}
		fr := NavFailureRecord{
			Tick: w.Tick, From: from, To: to, Realm: realm,
			Reason: reason.String(), Expansions: expansions,
			GateBlocked: gateBlocksRealm(realm, gate),
		}
		if self != nil {
			fr.NPCNetID, fr.NPCName = self.NetID, self.Name
			if self.Npc != nil {
				fr.TargetID = self.Npc.targetID
			}
		}
		w.recordNavFailure(fr)
	}
	return path, reason
}

// NavStats reports the navigation grid cache work: tiles built (each tile
// is built once per cache residency; eviction rebuilds), walkable cell
// layers built and edge checks evaluated. Cold searches build the tiles
// around the endpoints/corridor; warm searches reuse them.
func (g *Geometry) NavStats() (tiles, cells, edges uint64) {
	if g == nil {
		return 0, 0, 0
	}
	ng := g.nav()
	ng.mu.Lock()
	defer ng.mu.Unlock()
	return ng.tileBuilds, ng.cellBuilds, ng.edgeChecks
}

// navDirectOK reports whether the short straight line between two points is
// walkable for the realm under the current gate state (nil geometry: true).
func (w *World) navDirectOK(from, to Vec3, realm int) bool {
	g := w.Arena.Geometry
	if g == nil {
		return true
	}
	ng := g.nav()
	ng.mu.Lock()
	ok := ng.directOK(from, to, realm, w.gateBlocker())
	ng.mu.Unlock()
	return ok
}

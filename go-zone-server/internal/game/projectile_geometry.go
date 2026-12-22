package game

import "math"

// M6-4 §F geometry helpers for projectiles: continuous segment tests against
// the vertical capsule (HitShapes.segment_capsule_fraction), the oriented
// boxes/cylinders/triangles of the static map and the walkable floor.

// segPointDistanceSq returns the squared distance between point p and the
// segment a-b (Vector3 distance_to_segment squared).
func pointSegmentDistSq(p, a, b Vec3) float64 {
	ab := b.Sub(a)
	l2 := ab.LengthSq()
	if l2 < 1e-18 {
		return p.Sub(a).LengthSq()
	}
	t := p.Sub(a).Dot(ab) / l2
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	c := a.Add(ab.Scale(t))
	return p.Sub(c).LengthSq()
}

func segmentSphereEntry(a, dir, center Vec3, radiusSq float64) float64 {
	oc := a.Sub(center)
	b := oc.Dot(dir)
	c := oc.LengthSq() - radiusSq
	if c <= 0 {
		return 0
	}
	disc := b*b - c*dir.LengthSq()
	if disc < 0 {
		return -1
	}
	sq := math.Sqrt(disc)
	t1 := (-b - sq) / dir.LengthSq()
	if t1 >= 0 && t1 <= 1 {
		return t1
	}
	t2 := (-b + sq) / dir.LengthSq()
	if t2 >= 0 && t2 <= 1 {
		return t2
	}
	return -1
}

// SegmentCapsuleFraction is HitShapes.segment_capsule_fraction: the first
// fraction in [0,1] where segment a-b enters the vertical capsule resting at
// feet, or -1 when it does not touch it.
func SegmentCapsuleFraction(a, b, feet Vec3, radius, height float64) float64 {
	bottomY := feet.Y + math.Min(radius, height*0.5)
	topY := feet.Y + math.Max(height-radius, height*0.5)
	axisA := Vec3{feet.X, bottomY, feet.Z}
	axisB := Vec3{feet.X, topY, feet.Z}
	r2 := radius * radius
	if pointSegmentDistSq(a, axisA, axisB) <= r2+1e-9 {
		return 0
	}
	dir := b.Sub(a)
	best := math.Inf(1)
	fx, fz := dir.X, dir.Z
	ox, oz := a.X-feet.X, a.Z-feet.Z
	qa := fx*fx + fz*fz
	if qa > 1e-12 {
		qb := 2 * (ox*fx + oz*fz)
		qc := ox*ox + oz*oz - r2
		disc := qb*qb - 4*qa*qc
		if disc >= 0 {
			entry := (-qb - math.Sqrt(disc)) / (2 * qa)
			entryY := a.Y + dir.Y*entry
			if entry >= 0 && entry <= 1 && entryY >= bottomY && entryY <= topY {
				best = entry
			}
		}
	}
	for _, center := range []Vec3{axisA, axisB} {
		if e := segmentSphereEntry(a, dir, center, r2); e >= 0 && e < best {
			best = e
		}
	}
	if best <= 1 {
		return best
	}
	return -1
}

// segBoxFraction is the slab method in the oriented box's local space; it
// returns the entry fraction (0 when the segment starts inside).
func segBoxFraction(a, b Vec3, bx *orientedBox) (float64, bool) {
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
				return 0, false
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
			return 0, false
		}
	}
	return tMin, true
}

func segCylinderFraction(a, b Vec3, c *verticalCylinder) (float64, bool) {
	dir := b.Sub(a)
	loY, hiY := c.center.Y-c.halfY, c.center.Y+c.halfY
	dx, dz := dir.X, dir.Z
	rx, rz := a.X-c.center.X, a.Z-c.center.Z
	A := dx*dx + dz*dz
	B := 2 * (rx*dx + rz*dz)
	C := rx*rx + rz*rz - c.radius*c.radius
	if A < 1e-12 {
		if C <= 0 && a.Y >= loY && a.Y <= hiY {
			return 0, true
		}
		return 0, false
	}
	disc := B*B - 4*A*C
	if disc < 0 {
		return 0, false
	}
	sq := math.Sqrt(disc)
	best := math.Inf(1)
	for _, t := range [2]float64{(-B - sq) / (2 * A), (-B + sq) / (2 * A)} {
		if t < 0 || t > 1 {
			continue
		}
		p := a.Add(dir.Scale(t))
		if p.Y >= loY && p.Y <= hiY && t < best {
			best = t
		}
	}
	if best <= 1 {
		return best, true
	}
	if C <= 0 && a.Y >= loY && a.Y <= hiY {
		return 0, true
	}
	return 0, false
}

// SegmentWorldFraction is the first static-geometry hit fraction of the
// segment a-b (boxes on the world layers, closed realm gates for the given
// realm, wall triangles and vertical cylinders). ok=false when nothing is hit.
func (g *Geometry) SegmentWorldFraction(a, b Vec3, gate *GateBlocker, realm int) (float64, bool) {
	if g == nil {
		return 0, false
	}
	best := math.Inf(1)
	hit := false
	dir := b.Sub(a)
	length := dir.Length()
	if length < 1e-9 {
		return 0, false
	}
	for k := range g.boxes {
		bx := &g.boxes[k]
		if !bx.worldBlock && !bx.realmGate {
			continue
		}
		if bx.realmGate && !gate.blocks(realm) {
			continue // open for this realm (broken or owned by it)
		}
		if !segAABB(a, b, bx.aabbMin, bx.aabbMax) {
			continue
		}
		if f, ok := segBoxFraction(a, b, bx); ok && f < best {
			best, hit = f, true
		}
	}
	for k := range g.wallTris {
		tr := &g.wallTris[k]
		if !segAABB(a, b, Vec3{tr.minX, tr.minY, tr.minZ}, Vec3{tr.maxX, tr.maxY, tr.maxZ}) {
			continue
		}
		if p, ok := segTriCrossing(a, b, tr); ok {
			f := p.Sub(a).Length() / length
			if f < 0 {
				f = 0
			} else if f > 1 {
				f = 1
			}
			if f < best {
				best, hit = f, true
			}
		}
	}
	for k := range g.cylinders {
		c := &g.cylinders[k]
		if !c.worldBlock {
			continue
		}
		if f, ok := segCylinderFraction(a, b, c); ok && f < best {
			best, hit = f, true
		}
	}
	if !hit {
		return 0, false
	}
	return best, true
}

// projectileFloorAt returns the walkable surface height at (x,z) below
// probeY, if any (flat arena floor or the map's heightfield + box tops).
func (w *World) projectileFloorAt(x, z, probeY float64) (float64, bool) {
	if w.Arena.Geometry == nil {
		return w.Arena.FloorY, true
	}
	y, _, ok := w.Arena.Geometry.FloorAt(x, z, probeY, 0)
	return y, ok
}

// projectileFloorFraction finds where the segment crosses the walkable floor
// (descending through it), or ok=false when it stays above.
func (w *World) projectileFloorFraction(a, b Vec3) (float64, bool) {
	probe := math.Max(a.Y, b.Y) + 0.01
	fb, okB := w.projectileFloorAt(b.X, b.Z, probe)
	if !okB || b.Y > fb {
		return 0, false
	}
	fa, okA := w.projectileFloorAt(a.X, a.Z, probe)
	if okA && a.Y <= fa {
		return 0, true
	}
	lo, hi := 0.0, 1.0
	for i := 0; i < 40; i++ {
		mid := (lo + hi) * 0.5
		p := a.Add(b.Sub(a).Scale(mid))
		fm, ok := w.projectileFloorAt(p.X, p.Z, probe)
		if ok && p.Y <= fm {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi, true
}

// segmentOBBCenterFraction is the entry fraction of the segment a-b against
// a box given by its center, three orthonormal axes and half extents
// (0 when a starts inside; -1 when it misses).
func segmentOBBCenterFraction(a, b, center Vec3, axes [3]Vec3, half Vec3) float64 {
	la := a.Sub(center)
	lb := b.Sub(center)
	tMin, tMax := 0.0, 1.0
	hs := [3]float64{half.X, half.Y, half.Z}
	for i := 0; i < 3; i++ {
		da := la.Dot(axes[i])
		db := lb.Dot(axes[i])
		d := db - da
		if math.Abs(d) < 1e-12 {
			if da < -hs[i] || da > hs[i] {
				return -1
			}
			continue
		}
		t1 := (-hs[i] - da) / d
		t2 := (hs[i] - da) / d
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
			return -1
		}
	}
	return tMin
}

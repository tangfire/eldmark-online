package game

import (
	"math"
	"sort"

	"github.com/tangfire/tickfire/protocol"
)

// M6-4 §F: server-authoritative projectiles (original
// scripts/server/projectile_system.gd, projectile_launch.gd, ballistics.gd).
//
// Firing happens on the commit tick of a bow attack or of an ability with a
// projectile: the shot leaves the chest towards the aimed point along the
// canonical camera ray, with convergence on the hostile closest to the
// crosshair. Origin and velocity are quantized to 1 cm / 1 cm/s exactly as
// they travel in the spawn event; the flight uses the quantized values.
// Each tick the flight tests the whole segment [pos(n), pos(n+1)] against
// the static map (thin walls, closed gates, cylinders and the floor) and the
// vertical capsules of hostile bodies, so a fast arrow cannot tunnel.
// The nearest touch wins; a projectile despawns on its first impact and can
// never settle against the same target twice.

const (
	CombatAimPivotHeight       = 1.6
	CombatAimShoulderOffset    = 0.6
	CombatAimCameraVOffset     = 0.1
	CombatAimRangeM            = 150.0
	CombatAimConvergeDeg       = 12.0
	CombatMuzzleHeight         = 1.4
	CombatMuzzleMinAimDistance = 0.01
	CombatVoidLimitY           = -100.0

	// Despawn reasons of projectiles (original DespawnReason IMPACT=4,
	// EXPIRED=5) carried in the existing EventDespawn.Reason uint8 field.
	DespawnImpact  uint8 = 4
	DespawnExpired uint8 = 5

	// Projectile ids live in a high range disjoint from the entity ids the
	// world allocates at 1.. so the frozen tickfire snapshot/entity channel
	// can never confuse an arrow with a body. Released ids stay in
	// quarantine for 600 ticks (10 s) so a straggling despawn is never
	// attributed to a newer projectile.
	FirstProjectileID      uint16 = 60000
	ProjectileIDRange      int    = 4000
	ProjectileQuarantineTk uint32 = 600
	ProjectileEventName           = "arrow"
)

// ProjectileCounters are cumulative per-world counters for tests/metrics.
type ProjectileCounters struct {
	Fired          int
	Impact         int
	Expired        int
	Evicted        int
	WorldHits      int
	GateHits       int
	WallBlocks     int
	CharacterHits  int
	Invulnerable   int
	Harmless       int
	RewindRejected int
	Segments       int
	CapsuleTests   int
	Peak           int
}

// Projectile is one live arrow (or ability projectile) with the copy of its
// author taken on leaving: damage never reads the shooter's current state.
type Projectile struct {
	ID            uint16
	OwnerID       uint16
	OwnerRealm    int
	OwnerIsPlayer bool
	OwnerType     EntityType
	OwnerUserID   string
	OwnerCharID   string
	OwnerCharRef  string
	OwnerName     string

	Attack      *AttackDef
	Def         *ProjectileDef
	ChargeTicks int
	DamageScale float64
	VolleyIndex int
	Harmless    bool
	Rewind      int

	SpawnTick    uint32
	Origin       Vec3
	Velocity     Vec3
	ReachedTicks uint32
	Reached      Vec3
	Ignored      map[uint16]bool
}

// PositionAt is Ballistics.position with ticks (whole or fractional).
func (p *Projectile) PositionAt(ticks float64) Vec3 {
	t := ticks / 60.0
	g := 0.0
	if p.Def != nil {
		g = p.Def.Gravity
	}
	return Vec3{
		X: p.Origin.X + p.Velocity.X*t,
		Y: p.Origin.Y + p.Velocity.Y*t - 0.5*g*t*t,
		Z: p.Origin.Z + p.Velocity.Z*t,
	}
}

// VelocityAt is the velocity (m/s) after ticks of flight.
func (p *Projectile) VelocityAt(ticks float64) Vec3 {
	g := 0.0
	if p.Def != nil {
		g = p.Def.Gravity
	}
	return Vec3{X: p.Velocity.X, Y: p.Velocity.Y - g*ticks/60.0, Z: p.Velocity.Z}
}

func projectileQuantizePos(v Vec3) Vec3 {
	q := func(x float64) float64 {
		if math.IsNaN(x) {
			return 0
		}
		s := math.Round(x * 100)
		if s < -524288 {
			s = -524288
		}
		if s > 524287 {
			s = 524287
		}
		return s / 100
	}
	return Vec3{X: q(v.X), Y: q(v.Y), Z: q(v.Z)}
}

func projectileQuantizeVelAxis(x float64) float64 {
	if math.IsNaN(x) {
		return 0
	}
	s := math.Round(x * 100)
	if s < -32768 {
		s = -32768
	}
	if s > 32767 {
		s = 32767
	}
	return s / 100
}

func projectileQuantizeVel(v Vec3) Vec3 {
	return Vec3{
		X: projectileQuantizeVelAxis(v.X),
		Y: projectileQuantizeVelAxis(v.Y),
		Z: projectileQuantizeVelAxis(v.Z),
	}
}

func vecNormalize(v Vec3) Vec3 {
	l := v.Length()
	if l < 1e-12 {
		return Vec3{}
	}
	return v.Scale(1 / l)
}

func vecRotateY(v Vec3, rad float64) Vec3 {
	if rad == 0 {
		return v
	}
	c, s := math.Cos(rad), math.Sin(rad)
	return Vec3{X: v.X*c + v.Z*s, Y: v.Y, Z: -v.X*s + v.Z*c}
}

// aimCanonical is AimRay.canonical: the canonical camera ray origin and unit
// forward from the feet position, look yaw/pitch and the shoulder bit.
func aimCanonical(feet Vec3, lookYaw, lookPitch float64, leftShoulder bool) (Vec3, Vec3) {
	cy, sy := math.Cos(lookYaw), math.Sin(lookYaw)
	cp, sp := math.Cos(lookPitch), math.Sin(lookPitch)
	// B = Basis(UP, yaw) * Basis(RIGHT, pitch)
	basis := func(v Vec3) Vec3 {
		x1 := v.X
		y1 := v.Y*cp - v.Z*sp
		z1 := v.Y*sp + v.Z*cp
		return Vec3{X: x1*cy + z1*sy, Y: y1, Z: -x1*sy + z1*cy}
	}
	side := 1.0
	if leftShoulder {
		side = -1
	}
	origin := feet.Add(Vec3{0, CombatAimPivotHeight, 0}).Add(
		basis(Vec3{X: side * CombatAimShoulderOffset, Y: CombatAimCameraVOffset, Z: 0}))
	forward := basis(Vec3{Z: -1})
	return origin, forward
}

// AimLookFor is AimRay.look_for: the (look_yaw, look_pitch) whose canonical
// ray passes through point (used by tests and future bot aiming).
func AimLookFor(feet, point Vec3, leftShoulder bool) (float64, float64) {
	side := CombatAimShoulderOffset
	if leftShoulder {
		side = -side
	}
	lift := CombatAimCameraVOffset
	target := point.Sub(feet.Add(Vec3{0, CombatAimPivotHeight, 0}))
	depthSq := target.LengthSq() - side*side - lift*lift
	if depthSq <= 0 {
		flat := math.Hypot(target.X, target.Z)
		yaw := math.Atan2(-target.X, -target.Z)
		pitch := math.Atan2(target.Y, flat)
		return yaw, pitch
	}
	depth := math.Sqrt(depthSq)
	radius := math.Sqrt(lift*lift + depth*depth)
	ratio := target.Y / radius
	if ratio > 1 {
		ratio = 1
	} else if ratio < -1 {
		ratio = -1
	}
	pitch := math.Asin(ratio) - math.Atan2(lift, depth)
	localZ := lift*math.Sin(pitch) - depth*math.Cos(pitch)
	yaw := math.Atan2(target.X, target.Z) - math.Atan2(side, localZ)
	return WrapPi(yaw), pitch
}

// projectileWorldRayFraction is the first world hit fraction along a-b for
// the world/floor collision of in-flight arrows.
func (w *World) projectileWorldRayFraction(a, b Vec3, realm int) (float64, bool) {
	best := math.Inf(1)
	hit := false
	if w.Arena.Geometry != nil {
		gate := w.gateBlocker()
		if gate == nil {
			gate = w.Arena.GateState
		}
		if f, ok := w.Arena.Geometry.SegmentWorldFraction(a, b, gate, realm); ok && f < best {
			best, hit = f, true
		}
	}
	if f, ok := w.projectileFloorFraction(a, b); ok && f < best {
		best, hit = f, true
	}
	if w.Arena.Geometry == nil {
		// Flat test arena: the bounds act as world walls so an arrow cannot
		// leave the playable square (matches the grounded capsule bounds).
		if f, ok := flatArenaBoundsFraction(w.Arena, a, b); ok && f < best {
			best, hit = f, true
		}
	}
	if !hit {
		return 0, false
	}
	return best, true
}

func flatArenaBoundsFraction(arena Arena, a, b Vec3) (float64, bool) {
	best := math.Inf(1)
	hit := false
	for _, bound := range []struct {
		axis int
		val  float64
	}{
		{0, arena.HalfX}, {0, -arena.HalfX}, {2, arena.HalfZ}, {2, -arena.HalfZ},
	} {
		av := a.X
		bv := b.X
		if bound.axis == 2 {
			av, bv = a.Z, b.Z
		}
		if (av-bound.val)*(bv-bound.val) > 0 || av == bv {
			continue
		}
		t := (bound.val - av) / (bv - av)
		if t >= 0 && t <= 1 && t < best {
			best, hit = t, true
		}
	}
	return best, hit
}

func (w *World) aimCandidateFeet(e *Entity, camera, forward Vec3, viewTick uint32) []Vec3 {
	coneCos := math.Cos(CombatAimConvergeDeg * math.Pi / 180)
	coneSin := math.Sin(CombatAimConvergeDeg * math.Pi / 180)
	var out []Vec3
	radius := 0.9 // swept box as a sphere radius (capsule half height)
	for _, tid := range w.order {
		if tid == e.NetID {
			continue
		}
		t := w.entities[tid]
		if t.Dead || !CanDamage(e.Side, t.Side) {
			continue
		}
		feet, _ := w.stateAt(tid, viewTick)
		center := feet.Add(Vec3{0, CapsuleHeight * 0.5, 0})
		toCenter := center.Sub(camera)
		depth := toCenter.Dot(forward)
		if depth <= -radius || depth-radius >= CombatAimRangeM {
			continue
		}
		perpendicular := math.Sqrt(math.Max(toCenter.LengthSq()-depth*depth, 0))
		if perpendicular > radius && perpendicular*coneCos-depth*coneSin > radius {
			continue
		}
		out = append(out, feet)
	}
	return out
}

// projectileAimPoint is AimRay.aim_point: the first capsule hit before the
// world, else convergence on the hostile closest to the crosshair.
func (w *World) projectileAimPoint(camera, forward Vec3, feet []Vec3, realm int) Vec3 {
	reach := CombatAimRangeM
	if w.Arena.Geometry != nil || w.Arena.FloorY != 0 || w.Arena.HalfX > 0 {
		end := camera.Add(forward.Scale(reach))
		if f, ok := w.projectileWorldRayFraction(camera, end, realm); ok {
			reach = f * CombatAimRangeM
			if reach < 0 {
				reach = 0
			}
		}
	}
	end := camera.Add(forward.Scale(reach))
	nearest := math.Inf(1)
	for _, f := range feet {
		fr := SegmentCapsuleFraction(camera, end, f, CapsuleRadius, CapsuleHeight)
		if fr >= 0 {
			d := fr * reach
			if d < nearest {
				nearest = d
			}
		}
	}
	if !math.IsInf(nearest, 1) {
		return camera.Add(forward.Scale(nearest))
	}
	limit := math.Cos(CombatAimConvergeDeg * math.Pi / 180)
	bestCos := math.Inf(-1)
	bestDepth := reach
	for _, f := range feet {
		toCenter := f.Add(Vec3{0, MeleeSightToHeight, 0}).Sub(camera)
		depth := toCenter.Dot(forward)
		if depth <= 0 || depth >= reach {
			continue
		}
		cosA := depth / toCenter.Length()
		if cosA >= limit && cosA > bestCos {
			bestCos = cosA
			bestDepth = depth
		}
	}
	return camera.Add(forward.Scale(bestDepth))
}

func (w *World) projectileRewind(e *Entity, tick uint32) (int, bool) {
	lead := int(e.TypicalLead)
	allowed := e.RTTTicks + lead + 4 + 2
	if allowed > MaxRewindTicks {
		allowed = MaxRewindTicks
	}
	if allowed < 0 {
		allowed = 0
	}
	viewOffset := int(e.ViewOffsetQ) / 16
	if viewOffset > allowed+RewindRejectSlackTicks {
		w.hitsRejected.Add(1)
		w.projectileCounters.RewindRejected++
		return 0, true
	}
	rewind := viewOffset
	if rewind > allowed {
		rewind = allowed
	}
	if rewind < 0 {
		rewind = 0
	}
	return rewind, false
}

// fireProjectiles spawns the shots whose commit tick is this tick (step 3).
func (w *World) fireProjectiles(tick uint32, inputs map[uint16]Input) {
	for _, id := range w.order {
		e := w.entities[id]
		if e == nil || e.Dead || e.Combat == nil {
			continue
		}
		var attack *AttackDef
		var projDefID uint16
		speed := 0.0
		count := 1
		spread := 0.0
		charge := 0
		isAbility := false
		if e.Combat.Action == ActionAbility && e.Combat.Ability != nil {
			ab := e.Combat.Ability
			if int(tick-e.Combat.ActionTick) != ab.CastTicks || ab.ProjectileID == 0 || ab.Hit == nil {
				continue
			}
			attack, projDefID = ab.Hit, ab.ProjectileID
			speed = ab.ProjectileSpeedMPS
			count = ab.ProjectileCount
			if count < 1 {
				count = 1
			}
			if count > 5 {
				count = 5
			}
			spread = ab.ProjectileSpreadDeg
			isAbility = true
		} else {
			atk := e.Combat.ActiveAttackAt(tick)
			if atk == nil || atk.ProjectileID == 0 {
				continue
			}
			if int(tick-e.Combat.ActionTick) != atk.ActiveFrom() {
				continue
			}
			attack, projDefID = atk, atk.ProjectileID
			speed = atk.ProjectileSpeedMPS
			if atk.Heavy && e.Combat.Action == ActionHeavy {
				charge = e.Combat.ChargeTicks
			}
		}
		def := ProjectileByID(projDefID)
		if def == nil || attack == nil {
			continue
		}
		// Charge speed: projectile_speed_mps * lerp(1, charge_speed_scale, f).
		if !isAbility && attack.Heavy && attack.ChargeMaxTicks > attack.ChargeMinTicks {
			f := float64(charge-attack.ChargeMinTicks) / float64(attack.ChargeMaxTicks-attack.ChargeMinTicks)
			if f < 0 {
				f = 0
			} else if f > 1 {
				f = 1
			}
			scale := attack.ChargeSpeedScale
			if scale <= 0 {
				scale = 1
			}
			speed *= 1 + (scale-1)*f
		}

		lookYaw, lookPitch := e.Char.Yaw, 0.0
		left := false
		if in, ok := inputs[id]; ok {
			lookYaw, lookPitch = in.LookYaw(), in.LookPitch()
			left = in.Buttons&btnAimLeft != 0
		}

		rewind, harmless := w.projectileRewind(e, tick)
		camera, forward := aimCanonical(e.Char.Pos, lookYaw, lookPitch, left)
		var feet []Vec3
		viewTick := tick
		if rewind > 0 && uint32(rewind) <= tick {
			viewTick = tick - uint32(rewind)
		}
		if !harmless {
			feet = w.aimCandidateFeet(e, camera, forward, viewTick)
		}
		point := w.projectileAimPoint(camera, forward, feet, e.Side)
		muzzle := e.Char.Pos.Add(Vec3{0, CombatMuzzleHeight, 0})
		dir := point.Sub(muzzle)
		if dir.Length() <= CombatMuzzleMinAimDistance {
			dir = forward
		} else {
			dir = vecNormalize(dir)
		}
		damageScale := e.Stats.DamageScale
		if damageScale <= 0 {
			damageScale = 1.0
		}
		// Copy the shooter's status damage scale (DAMAGE_UP / WEAKEN) at
		// launch, like the original ProjectileSystem.fire.
		damageScale *= w.statusDamageScale(e)
		for index := 0; index < count; index++ {
			offsetDeg := (float64(index) - float64(count-1)*0.5) * spread
			d := vecRotateY(dir, offsetDeg*math.Pi/180)
			originQ := projectileQuantizePos(muzzle)
			velQ := projectileQuantizeVel(d.Scale(speed))
			w.makeProjectileRoom(e.NetID, tick)
			pid := w.allocateProjectileID(tick)
			if pid == 0 {
				continue
			}
			p := &Projectile{
				ID: pid, OwnerID: e.NetID, OwnerRealm: e.Side,
				OwnerIsPlayer: e.Type == EntityPlayer, OwnerType: e.Type,
				OwnerUserID: e.UserID, OwnerCharID: e.CharacterID,
				OwnerCharRef: e.CharRef, OwnerName: e.Name,
				Attack: attack, Def: def, ChargeTicks: charge,
				DamageScale: damageScale, VolleyIndex: index, Harmless: harmless,
				Rewind: rewind, SpawnTick: tick, Origin: originQ, Velocity: velQ,
				Reached: originQ, ReachedTicks: 0, Ignored: map[uint16]bool{},
			}
			w.projectiles = append(w.projectiles, p)
			w.projectileCounters.Fired++
			if harmless {
				w.projectileCounters.Harmless++
			}
			if len(w.projectiles) > w.projectileCounters.Peak {
				w.projectileCounters.Peak = len(w.projectiles)
			}
			yaw := math.Atan2(-velQ.X, -velQ.Z)
			if yaw < 0 {
				yaw += 2 * math.Pi
			}
			w.emit(EventBody{
				Tick: tick, Kind: protocol.EventSpawn, Target: p.ID,
				Name: ProjectileEventName, X: originQ.X, Y: originQ.Y, Z: originQ.Z,
				Yaw: yaw, MaxHealth: 0, Realm: uint8(e.Side),
			})
		}
	}
}

func (w *World) allocateProjectileID(tick uint32) uint16 {
	if w.projectileQuarantine == nil {
		w.projectileQuarantine = map[uint16]uint32{}
	}
	for i := 0; i < ProjectileIDRange; i++ {
		id := FirstProjectileID + uint16((int(w.nextProjectileID-FirstProjectileID)+i)%ProjectileIDRange)
		if rid, ok := w.projectileQuarantine[id]; ok && tick-rid < ProjectileQuarantineTk {
			continue
		}
		live := false
		for _, p := range w.projectiles {
			if p.ID == id {
				live = true
				break
			}
		}
		if live {
			continue
		}
		w.nextProjectileID = FirstProjectileID + uint16((int(id-FirstProjectileID)+1)%ProjectileIDRange)
		delete(w.projectileQuarantine, id)
		return id
	}
	return 0
}

func (w *World) makeProjectileRoom(ownerID uint16, tick uint32) {
	ownCount := 0
	var ownOldest *Projectile
	for _, p := range w.projectiles {
		if p.OwnerID != ownerID {
			continue
		}
		ownCount++
		if ownOldest == nil || projectileOlder(p, ownOldest) {
			ownOldest = p
		}
	}
	if ownOldest != nil && ownCount >= CombatMaxProjectilesPerShooter {
		w.evictProjectile(ownOldest, tick)
	}
	if len(w.projectiles) >= CombatMaxProjectilesPerZone {
		var oldest *Projectile
		for _, p := range w.projectiles {
			if oldest == nil || projectileOlder(p, oldest) {
				oldest = p
			}
		}
		if oldest != nil {
			w.evictProjectile(oldest, tick)
		}
	}
}

func projectileOlder(a, b *Projectile) bool {
	return a.SpawnTick < b.SpawnTick || (a.SpawnTick == b.SpawnTick && a.ID < b.ID)
}

func (w *World) evictProjectile(p *Projectile, tick uint32) {
	for i, live := range w.projectiles {
		if live == p {
			w.projectiles = append(w.projectiles[:i], w.projectiles[i+1:]...)
			break
		}
	}
	w.projectileCounters.Evicted++
	w.endProjectile(p, tick, DespawnExpired)
}

func (w *World) endProjectile(p *Projectile, tick uint32, reason uint8) {
	if w.projectileQuarantine == nil {
		w.projectileQuarantine = map[uint16]uint32{}
	}
	w.projectileQuarantine[p.ID] = tick
	w.emit(EventBody{Tick: tick, Kind: protocol.EventDespawn, Target: p.ID, Reason: reason})
}

// removeProjectilesByOwner withdraws every arrow of a leaving/removed body
// (combat_director.remove -> forget_owner, DESPAWN 5).
func (w *World) removeProjectilesByOwner(ownerID uint16, tick uint32) {
	if len(w.projectiles) == 0 {
		return
	}
	kept := w.projectiles[:0]
	for _, p := range w.projectiles {
		if p.OwnerID == ownerID {
			w.projectileCounters.Expired++
			w.endProjectile(p, tick, DespawnExpired)
			continue
		}
		kept = append(kept, p)
	}
	w.projectiles = kept
}

// ClearProjectiles removes every live projectile without events (zone
// shutdown / world reset).
func (w *World) ClearProjectiles() {
	w.projectiles = nil
	w.projectileQuarantine = map[uint16]uint32{}
}

type projectileTouch struct {
	fraction float64
	kind     int // 0 world, 1 shield wall, 2 character
	entity   *Entity
}

// stepProjectiles flies every live projectile one tick (step 4) and applies
// the first impact (step 5).
func (w *World) stepProjectiles(tick uint32) {
	if len(w.projectiles) == 0 {
		return
	}
	flying := append([]*Projectile(nil), w.projectiles...)
	sort.SliceStable(flying, func(i, j int) bool {
		if flying[i].OwnerID != flying[j].OwnerID {
			return flying[i].OwnerID < flying[j].OwnerID
		}
		return flying[i].ID < flying[j].ID
	})
	ended := make(map[uint16]uint8)
	for _, p := range flying {
		if reason, done := w.flyProjectile(p, tick); done {
			ended[p.ID] = reason
		}
	}
	if len(ended) == 0 {
		return
	}
	kept := w.projectiles[:0]
	for _, p := range w.projectiles {
		if reason, ok := ended[p.ID]; ok {
			if reason == DespawnImpact {
				w.projectileCounters.Impact++
			} else {
				w.projectileCounters.Expired++
			}
			w.endProjectile(p, tick, reason)
			continue
		}
		kept = append(kept, p)
	}
	w.projectiles = kept
}

func (w *World) flyProjectile(p *Projectile, tick uint32) (uint8, bool) {
	flown := tick - p.SpawnTick
	from := p.Origin
	if p.ReachedTicks == flown {
		from = p.Reached
	} else {
		from = p.PositionAt(float64(flown))
	}
	to := p.PositionAt(float64(flown + 1))
	p.ReachedTicks = flown + 1
	p.Reached = to
	w.projectileCounters.Segments++

	var touches []projectileTouch
	if f, ok := w.projectileWorldRayFraction(from, to, p.OwnerRealm); ok {
		touches = append(touches, projectileTouch{fraction: f, kind: 0})
	}
	if !p.Harmless {
		viewTick := tick
		rewind := p.Rewind
		if rewind > 0 && uint32(rewind) <= tick {
			viewTick = tick - uint32(rewind)
		}
		radius := p.Def.RadiusM
		// Shield wall boxes of hostile holders: only arrows arriving head-on
		// (against the holder's facing) are stopped; the wall covers the front.
		for _, tid := range w.order {
			holder := w.entities[tid]
			if holder == nil || holder.Dead || holder.Combat == nil || tid == p.OwnerID {
				continue
			}
			if !CanDamage(p.OwnerRealm, holder.Side) || !holder.Combat.IsBlockingChannel(tick) {
				continue
			}
			ab := holder.Combat.Ability
			if ab == nil || ab.WallHalfExtents == (Vec3{}) {
				continue
			}
			yaw := holder.Char.Yaw
			forward := Vec3{X: -math.Sin(yaw), Z: -math.Cos(yaw)}
			if to.Sub(from).Dot(forward) >= 0 {
				continue
			}
			right := Vec3{X: math.Cos(yaw), Z: -math.Sin(yaw)}
			back := Vec3{X: -forward.X, Z: -forward.Z}
			center := holder.Char.Pos.Add(forward.Scale(ab.WallForwardM)).Add(Vec3{0, ab.WallHalfExtents.Y, 0})
			f := segmentOBBCenterFraction(from, to, center,
				[3]Vec3{right, {Y: 1}, back},
				ab.WallHalfExtents.Add(Vec3{radius, radius, radius}))
			if f >= 0 {
				touches = append(touches, projectileTouch{fraction: f, kind: 1, entity: holder})
			}
		}
		for _, tid := range w.order {
			target := w.entities[tid]
			if target == nil || tid == p.OwnerID || target.Dead || p.Ignored[tid] {
				continue
			}
			if !CanDamage(p.OwnerRealm, target.Side) {
				continue
			}
			feet, _ := w.stateAt(tid, viewTick)
			w.projectileCounters.CapsuleTests++
			f := SegmentCapsuleFraction(from, to, feet.Add(Vec3{0, -radius, 0}),
				CapsuleRadius+radius, CapsuleHeight+2*radius)
			if f >= 0 {
				touches = append(touches, projectileTouch{fraction: f, kind: 2, entity: target})
			}
		}
	}
	if len(touches) > 1 {
		sort.SliceStable(touches, func(i, j int) bool {
			if touches[i].fraction != touches[j].fraction {
				return touches[i].fraction < touches[j].fraction
			}
			if touches[i].kind != touches[j].kind {
				return touches[i].kind < touches[j].kind
			}
			var a, b uint16
			if touches[i].entity != nil {
				a = touches[i].entity.NetID
			}
			if touches[j].entity != nil {
				b = touches[j].entity.NetID
			}
			return a < b
		})
	}
	viewTick := tick
	if p.Rewind > 0 && uint32(p.Rewind) <= tick {
		viewTick = tick - uint32(p.Rewind)
	}
	for _, touch := range touches {
		if touch.kind == 0 {
			w.projectileCounters.WorldHits++
			point := from.Add(to.Sub(from).Scale(touch.fraction))
			if w.projectileGateHit(p, point, tick) {
				w.projectileCounters.GateHits++
			}
			return DespawnImpact, true
		}
		if touch.kind == 1 {
			holder := touch.entity
			if holder == nil || w.entities[holder.NetID] == nil || holder.Dead {
				continue
			}
			w.projectileCounters.WallBlocks++
			holderPos, holderYaw := w.stateAt(holder.NetID, viewTick)
			impactVel := p.VelocityAt(float64(flown) + touch.fraction)
			horiz := Vec3{X: impactVel.X, Z: impactVel.Z}
			sourcePos := holderPos
			if hl := math.Hypot(horiz.X, horiz.Z); hl > 1e-6 {
				sourcePos = holderPos.Sub(Vec3{X: horiz.X / hl, Z: horiz.Z / hl})
			}
			w.applyHitCore(w.projectileOwnerEntity(p), holder, p.Attack, tick, sourcePos, holderPos, holderYaw, hitOptions{
				projectile: true, charge: p.ChargeTicks, damageScale: p.DamageScale,
				noParry: true, forceCritical: true, critical: false, wallBlock: true,
			})
			return DespawnImpact, true
		}
		target := touch.entity
		if target == nil || w.entities[target.NetID] == nil {
			continue
		}
		if target.Combat.InvulnerableAt(tick) {
			w.projectileCounters.Invulnerable++
			p.Ignored[target.NetID] = true
			continue
		}
		if target.Npc != nil && target.Npc.State == NpcReturn {
			p.Ignored[target.NetID] = true
			continue
		}
		targetPos, targetYaw := w.stateAt(target.NetID, viewTick)
		impactVel := p.VelocityAt(float64(flown) + touch.fraction)
		horiz := Vec3{X: impactVel.X, Z: impactVel.Z}
		sourcePos := targetPos
		if hl := math.Hypot(horiz.X, horiz.Z); hl > 1e-6 {
			sourcePos = targetPos.Sub(Vec3{X: horiz.X / hl, Z: horiz.Z / hl})
		}
		attacker := w.projectileOwnerEntity(p)
		w.applyHitCore(attacker, target, p.Attack, tick, sourcePos, targetPos, targetYaw, hitOptions{
			projectile: true, charge: p.ChargeTicks, damageScale: p.DamageScale,
			noParry: true, forceCritical: true, critical: false,
		})
		w.projectileCounters.CharacterHits++
		return DespawnImpact, true
	}
	if flown+1 >= uint32(p.Def.LifetimeTicks) || to.Y < CombatVoidLimitY {
		return DespawnExpired, true
	}
	return 0, false
}

func (w *World) projectileOwnerEntity(p *Projectile) *Entity {
	if e := w.entities[p.OwnerID]; e != nil {
		return e
	}
	return &Entity{
		NetID: p.OwnerID, Type: p.OwnerType, Side: p.OwnerRealm,
		Name: p.OwnerName, UserID: p.OwnerUserID, CharacterID: p.OwnerCharID,
		CharRef: p.OwnerCharRef, Char: CharState{Pos: p.Origin},
	}
}

// projectileGateHit applies arrow damage to a fort gate the shot can damage
// (structure multiplier, no defense/crit). Returns true when the hit was a
// gate impact.
func (w *World) projectileGateHit(p *Projectile, point Vec3, tick uint32) bool {
	if len(w.fortOrder) == 0 || p.OwnerRealm < SideVardheim || p.OwnerRealm > SideAskarra {
		return false
	}
	for _, site := range w.fortOrder {
		st := site.State
		if st.IsGateBroken() || st.Owner == p.OwnerRealm {
			continue
		}
		c, h := site.Layout.GateCenter, site.Layout.GateHalf
		margin := 0.15
		if point.X < c.X-h.X-margin || point.X > c.X+h.X+margin ||
			point.Y < c.Y-h.Y-margin || point.Y > c.Y+h.Y+margin ||
			point.Z < c.Z-h.Z-margin || point.Z > c.Z+h.Z+margin {
			continue
		}
		raw := ComputeDamageFormula(p.Attack.BaseDamage, p.ChargeTicks, p.Attack.ChargeMinTicks,
			p.Attack.ChargeMaxTicks, p.Attack.ChargeDamageScale, false, false, 0, 0, 0).Damage
		dmg := int(math.Round(float64(raw) * StructureDamageMultiplier(p.Attack.DamageType)))
		if raw > 0 && dmg < 1 {
			dmg = 1
		}
		w.hitsResolved.Add(1)
		w.emit(EventBody{
			Tick: tick, Kind: protocol.EventHit,
			Attacker: p.OwnerID, Target: site.NetID,
			Amount: uint16(dmg), DamageType: p.Attack.DamageType, AttackID: uint32(p.Attack.ID),
		})
		if w.score != nil {
			w.score.AddGateDamage(p.OwnerID, dmg)
		}
		for _, ev := range st.OnGateDamaged(int64(tick), dmg) {
			w.emitWarNotice(site, ev, tick, p.OwnerRealm)
		}
		return true
	}
	return false
}

// LiveProjectiles returns a copy of the live projectile list (tests/metrics).
func (w *World) LiveProjectiles() []Projectile {
	out := make([]Projectile, 0, len(w.projectiles))
	for _, p := range w.projectiles {
		out = append(out, *p)
	}
	return out
}

// Projectiles returns the internal live list (read-only).
func (w *World) Projectiles() []*Projectile { return w.projectiles }

// ProjectileCounters returns the cumulative projectile counters.
func (w *World) ProjectileCounters() ProjectileCounters { return w.projectileCounters }

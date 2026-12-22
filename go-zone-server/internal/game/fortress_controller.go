package game

import (
	"math"

	"github.com/tangfire/tickfire/protocol"
)

// The fortress controller: the port of scripts/server/war/fortress_controller.gd
// (docs/fortress.md sections 1.6 and 1.7) onto the Go World. World.Step calls
// stepFortresses as step 4b; combat (step 3) reports gate hits and defender
// damage/death through tryHitGate/noteDefenderHit/noteDefenderDeath. The
// snapshot/notice carriers are adapted to the frozen protocol (see
// architecture/FORTRESS_MIGRATION.md section 2).

// FortressLayout is the marker geometry of one fort (the scene's
// CaptureCircle, FortGate, CaptainSpawn and GuardSpawn nodes).
type FortressLayout struct {
	CircleCenter Vec3
	CircleRadius float64
	GateCenter   Vec3
	GateHalf     Vec3
	CaptainSpawn Vec3
	// GuardPosts are the guard markers in scene order: world position,
	// spawn facing and the patrol route bound to each (nil = fixed post).
	GuardPosts []GuardPost
}

// FortressSite is the controller's knowledge of one fort.
type FortressSite struct {
	ID          string
	Def         FortressDefinition
	State       *FortressState
	Layout      FortressLayout
	NetID       uint16
	CreatedTick uint32

	// Presence from the last recount (kept in between), plus the candidates
	// themselves for the capture reward list.
	Presence    [4]int
	lastPresent []PresenceCandidate

	// Registered NPCs: the captain and the garrison guards by marker.
	captainNetID      uint16
	guards            map[uint16]int
	defenders         map[uint16]bool
	repairPending     bool
	guardsDueNotified bool
}

// record builds this fort's snapshot EntityRecord: gate health in Health,
// owner/phase/contested/under-attack/empty/captain in Flags, capture
// progress percent in Action and the capturing realm in Yaw (field mapping
// forced by the frozen protocol; FORTRESS_MIGRATION.md section 2).
func (s *FortressSite) record(tick int64) protocol.EntityRecord {
	st := s.State
	flags := uint8(st.Owner) & 0x03
	flags |= (uint8(st.Phase) & 0x03) << 2
	if st.Contested {
		flags |= 1 << 4
	}
	if tick < st.UnderAttackUntilTick {
		flags |= 1 << 5
	}
	if st.EmptySinceTick != NoTick {
		flags |= 1 << 6
	}
	if st.CaptainAlive {
		flags |= 1 << 7
	}
	pct := 0
	if st.ProgressMax > 0 {
		pct = st.ProgressAt(tick) * 100 / st.ProgressMax
	}
	health := st.GateHealth
	if health < 0 {
		health = 0
	}
	if health > math.MaxUint16 {
		health = math.MaxUint16
	}
	return protocol.EntityRecord{
		NetID:  s.NetID,
		X:      float32(s.Layout.CircleCenter.X),
		Y:      float32(s.Layout.CircleCenter.Y),
		Z:      float32(s.Layout.CircleCenter.Z),
		Yaw:    uint16(st.CaptureRealm),
		Health: uint16(health),
		Flags:  flags,
		Action: uint8(pct),
	}
}

// AddFortress registers a fort, allocates its structure net id and spawns
// the neutral garrison (the Hollow and its Ford Captain), exactly like the
// original controller's startup. Call it before players join; returns nil
// for an empty or repeated id.
func (w *World) AddFortress(def FortressDefinition, layout FortressLayout, tick uint32) *FortressSite {
	if def.ID == "" {
		return nil
	}
	if w.forts == nil {
		w.forts = map[string]*FortressSite{}
	}
	if _, dup := w.forts[def.ID]; dup {
		return nil
	}
	site := &FortressSite{
		ID: def.ID, Def: def, Layout: layout,
		State:       InitialFortressState(def, int64(tick)),
		NetID:       w.NextNetID,
		CreatedTick: tick,
		guards:      map[uint16]int{},
		defenders:   map[uint16]bool{},
	}
	w.NextNetID++
	w.forts[def.ID] = site
	w.fortOrder = append(w.fortOrder, site)
	if w.score == nil {
		w.score = NewWarScore()
	}
	w.spawnGarrison(site, tick, true)
	w.emitFortSpawn(site)
	return site
}

// SetRespawnTable installs the zone's respawn markers (camps first, then the
// fort markers); without it players keep respawning at their join spawn.
func (w *World) SetRespawnTable(points []RespawnPoint) {
	w.respawnTable = points
}

// Score exposes the war scoreboard (nil until a fortress is added).
func (w *World) Score() *WarScore { return w.score }

// Fortress returns the fort by id (tests and metrics).
func (w *World) Fortress(id string) *FortressSite {
	if w.forts == nil {
		return nil
	}
	return w.forts[id]
}

// Forts returns the forts in registration order.
func (w *World) Forts() []*FortressSite { return w.fortOrder }

func (w *World) fortStates() map[string]*FortressState {
	m := make(map[string]*FortressState, len(w.fortOrder))
	for _, s := range w.fortOrder {
		m[s.ID] = s.State
	}
	return m
}

// fortSpawnBody announces the structure: the "struct:" name prefix is the
// slice's convention for the client to build a fortress view instead of a
// character (FORTRESS_MIGRATION.md section 2); MaxHealth carries gate_max.
func fortSpawnBody(site *FortressSite) EventBody {
	return EventBody{
		Tick:      site.CreatedTick,
		Kind:      protocol.EventSpawn,
		Target:    site.NetID,
		Name:      "struct:" + site.Def.ID,
		X:         float64(site.Layout.CircleCenter.X),
		Y:         float64(site.Layout.CircleCenter.Y),
		Z:         float64(site.Layout.CircleCenter.Z),
		MaxHealth: uint16(min(site.State.GateMax, math.MaxUint16)),
	}
}

// emitFortSpawn queues the structure announcement for broadcast.
func (w *World) emitFortSpawn(site *FortressSite) {
	w.emit(fortSpawnBody(site))
}

// emitWarNotice broadcasts one war event as an EVENT Despawn of the fortress
// with reason = code | realm<<4 (FORTRESS_MIGRATION.md section 2).
func (w *World) emitWarNotice(site *FortressSite, event int, tick uint32, callerRealm int) {
	realm := site.State.EventRealm(event, callerRealm)
	w.emit(EventBody{
		Tick:   tick,
		Kind:   protocol.EventDespawn,
		Target: site.NetID,
		Reason: uint8(event&0x0F) | uint8(realm&0x0F)<<4,
	})
}

// stepFortresses is step 4b of the tick: presence every6 ticks, then each
// fort's advance plus effects (fortress_controller.step).
func (w *World) stepFortresses(tick uint32) {
	if len(w.fortOrder) == 0 {
		return
	}
	t := int64(tick)
	var cands []PresenceCandidate
	recount := tick%PresenceRecountTicks == 0
	if recount {
		cands = w.presenceCandidates()
	}
	for _, site := range w.fortOrder {
		if recount {
			site.lastPresent = site.lastPresent[:0]
			var counts [4]int
			for _, c := range cands {
				if IsPresent(site.Def, site.Layout.CircleCenter, site.Layout.CircleRadius, c, t) {
					counts[c.Realm]++
					site.lastPresent = append(site.lastPresent, c)
				}
			}
			site.Presence = counts
			if w.score != nil && site.State.IsCircleActive() {
				for _, c := range site.lastPresent {
					w.score.AddCircleTicks(c.NetID, PresenceRecountTicks)
				}
			}
		}
		w.stepSite(site, tick, t)
	}
}

// presenceCandidates are the living players (NPCs never count).
func (w *World) presenceCandidates() []PresenceCandidate {
	out := make([]PresenceCandidate, 0, 8)
	for _, id := range w.order {
		e := w.entities[id]
		if e.Type != EntityPlayer {
			continue
		}
		out = append(out, PresenceCandidate{
			NetID: e.NetID, Realm: e.Side, Feet: e.Char.Pos,
			Alive: !e.Dead, Connected: true, LastInputTick: e.LastRealInputTick,
		})
	}
	return out
}

func (w *World) stepSite(site *FortressSite, tick uint32, t int64) {
	st := site.State
	// Living guards feed the state before it arms the respawn timer; a whole
	// garrison clears the "due" announcement for the next gap.
	living := w.livingGuards(site)
	st.SetGuardsAlive(living)
	if st.GuardsRespawnTick == NoTick {
		site.guardsDueNotified = false
	}
	prevOwner, prevPhase := st.Owner, st.Phase
	healthBefore, lastDamageBefore := st.GateHealth, st.GateLastDamageTick

	events := st.Advance(site.Def, t, site.Presence)

	// Phase and owner effects (controller._note_transitions).
	if containsWar(events, WarFortReset) {
		w.retireDefenders(site, tick)
		w.spawnGarrison(site, tick, true)
	} else {
		if st.Owner != prevOwner {
			w.retireDefenders(site, tick)
		}
		if prevPhase != PhaseGarrisoned && st.Phase == PhaseGarrisoned {
			w.spawnGarrison(site, tick, prevPhase == PhaseConsolidating)
		}
	}
	if containsWar(events, WarFortCaptured) {
		w.onCaptured(site, tick)
	}
	for _, ev := range events {
		w.emitWarNotice(site, ev, tick, SideNeutral)
	}

	// Gate repair: a state-driven repair of a broken gate with someone in
	// the doorway is undone and waits; a due repair runs when clear.
	w.holdRepairIfBlocked(site, healthBefore, lastDamageBefore)
	w.repairGateIfDue(site, t)

	// Guards replenish after guard_respawn_s, announced once per gap.
	if st.GuardsRespawnDue(t) && !site.guardsDueNotified {
		site.guardsDueNotified = true
		w.spawnMissingGuards(site, tick)
	}
}

// onCaptured pays the capture reward: everyone of the new owner who was in
// the circle at the completing tick (score_keeper.add_capture + the
// fortress_captured signal of docs/platform.md section 8) and reports them
// to the capture sink (quest progress on the Nakama side).
func (w *World) onCaptured(site *FortressSite, tick uint32) {
	owner := site.State.Owner
	ids := make([]uint16, 0, len(site.lastPresent))
	for _, c := range site.lastPresent {
		if c.Realm == owner {
			ids = append(ids, c.NetID)
		}
	}
	if w.score != nil {
		w.score.AwardCaptures(ids)
	}
	if w.onFortCapture != nil && len(ids) > 0 {
		w.onFortCapture(site.ID, ids, tick)
	}
}

// --- NPCs of the fort ------------------------------------------------------------------------

// spawnGarrison creates the defenders: full also places the guards (startup,
// reset, new owner after consolidation); partial only the captain (the
// garrison is still standing).
func (w *World) spawnGarrison(site *FortressSite, tick uint32, full bool) {
	if full {
		w.spawnMissingGuards(site, tick)
	}
	w.spawnFortCaptain(site, tick)
}

// spawnFortCaptain places (or replaces the corpse of) the fort's captain:
// the Ford Captain while neutral, the owner's captain otherwise.
func (w *World) spawnFortCaptain(site *FortressSite, tick uint32) {
	if site.captainNetID != 0 {
		if e := w.Entity(site.captainNetID); e != nil {
			if !e.Dead {
				return // a living captain already stands
			}
			w.RemoveEntity(site.captainNetID, protocol.DespawnKick)
		}
	}
	def := FordCaptain()
	name := "Ford Captain"
	if site.State.Owner != SideNeutral {
		def = GarrisonCaptain()
		name = "Garrison Captain"
	}
	e := w.SpawnNpc(name, def, site.Layout.CaptainSpawn,
		yawToward(site.Layout.CaptainSpawn, site.Layout.GateCenter), tick)
	applyDefenderMode(e, site.Def)
	e.Side = site.State.Owner
	site.captainNetID = e.NetID
	site.defenders[e.NetID] = true
}

// spawnMissingGuards replaces the fallen guards at their markers (dead
// corpses are removed first so the marker frees up).
func (w *World) spawnMissingGuards(site *FortressSite, tick uint32) {
	// Remove the corpses of registered guards.
	for id := range site.guards {
		if e := w.Entity(id); e == nil || e.Dead {
			if e != nil {
				w.RemoveEntity(id, protocol.DespawnKick)
			}
			delete(site.guards, id)
			delete(site.defenders, id)
		}
	}
	missing := len(site.Layout.GuardPosts) - len(site.guards)
	if missing <= 0 {
		return
	}
	used := map[int]bool{}
	for _, marker := range site.guards {
		used[marker] = true
	}
	side := site.State.Owner
	name := "Hollow Guard"
	def := HollowGuard()
	if side != SideNeutral {
		name = "Garrison Guard"
		def = GarrisonGuard()
	}
	spawned := 0
	for marker := 0; marker < len(site.Layout.GuardPosts) && spawned < missing; marker++ {
		if used[marker] {
			continue
		}
		// Each post is its own job (M6-3A): the two gate corners are fixed
		// posts, the two east posts patrol hollow_north/hollow_south — the
		// same posts and routes for the neutral Hollow and the owner's
		// garrison (npc_spawner_system.gd: "the garrison comes out of the
		// same posts ... with the same patrol route").
		post := site.Layout.GuardPosts[marker]
		def.Route = post.Route
		e := w.SpawnNpc(name, def, post.Pos, post.Yaw, tick)
		applyDefenderMode(e, site.Def)
		e.Side = side
		site.guards[e.NetID] = marker
		site.defenders[e.NetID] = true
		spawned++
	}
}

// retireDefenders withdraws every registered NPC of the fort (owner change,
// reset; defenders_retired signal).
func (w *World) retireDefenders(site *FortressSite, tick uint32) {
	for id := range site.defenders {
		if w.Entity(id) != nil {
			w.RemoveEntity(id, protocol.DespawnKick)
		}
	}
	site.defenders = map[uint16]bool{}
	site.guards = map[uint16]int{}
	site.captainNetID = 0
	site.guardsDueNotified = false
	// The Captain's reinforcements leave with the defenders (capture,
	// owner change, full reset: npc_spawner_system._retire_extras).
	w.retireExtras(site.ID)
}

// applyDefenderMode is the PassiveDefenders E2E knob: statue brain and a
// quick-to-kill body (FORTRESS_MIGRATION section 3).
func applyDefenderMode(e *Entity, def FortressDefinition) {
	if !def.PassiveDefenders || e.Npc == nil {
		return
	}
	e.Npc.Def.Passive = true
	e.Npc.Def.PerceptionRadius = 0
	e.Npc.Def.AwarenessRadius = 0
	e.Health = 100
	e.MaxHealth = 100
}

func (w *World) livingGuards(site *FortressSite) int {
	n := 0
	for id := range site.guards {
		if e := w.Entity(id); e != nil && !e.Dead {
			n++
		}
	}
	return n
}

// siteOfDefender finds the fort that registered this NPC (nil otherwise).
func (w *World) siteOfDefender(netID uint16) *FortressSite {
	for _, site := range w.fortOrder {
		if site.defenders[netID] {
			return site
		}
	}
	return nil
}

// noteDefenderHit: a hit on a registered defender marks the fort under
// attack and may raise the throttled notice (controller._on_defender_hit).
func (w *World) noteDefenderHit(target, attacker *Entity, tick uint32) {
	if len(w.fortOrder) == 0 {
		return
	}
	site := w.siteOfDefender(target.NetID)
	if site == nil {
		return
	}
	t := int64(tick)
	site.State.OnDefenderDamaged(t)
	if site.State.ClaimAttackNotice(t) {
		w.emitWarNotice(site, WarUnderAttack, tick, attacker.Side)
	}
}

// noteDefenderDeath: the registered captain's death opens the circle
// (controller._on_death).
func (w *World) noteDefenderDeath(target, attacker *Entity, tick uint32) {
	if len(w.fortOrder) == 0 {
		return
	}
	site := w.siteOfDefender(target.NetID)
	if site == nil {
		return
	}
	delete(site.defenders, target.NetID)
	if target.NetID == site.captainNetID {
		for _, ev := range site.State.OnCaptainDied(int64(tick)) {
			w.emitWarNotice(site, ev, tick, attacker.Side)
		}
	}
}

// --- Gate -------------------------------------------------------------------------------------

// tryHitGate resolves an active attack window against the forts' gates:
// static target, no rewind, no crits, only realms that are not the owner
// (structure_target.can_be_hit_by + fortress.md3.3).
func (w *World) tryHitGate(attacker *Entity, atk *AttackDef, tick uint32, origin Vec3, yaw float64) {
	if len(w.fortOrder) == 0 || attacker.Dead {
		return
	}
	if attacker.Side < SideVardheim || attacker.Side > SideAskarra {
		return // the Hollow and NPCs do not batter gates
	}
	for _, site := range w.fortOrder {
		st := site.State
		if st.IsGateBroken() || st.Owner == attacker.Side {
			continue
		}
		if attacker.Combat.HitTargets[site.NetID] {
			continue
		}
		if !SectorHitsBox(origin, yaw, atk.Shape, site.Layout.GateCenter, site.Layout.GateHalf) {
			continue
		}
		attacker.Combat.HitTargets[site.NetID] = true
		charge := 0
		if attacker.Combat.Action == ActionHeavy && attacker.Combat.Attack == atk {
			charge = attacker.Combat.ChargeTicks
		}
		raw := ComputeDamageFormula(atk.BaseDamage, charge, atk.ChargeMinTicks, atk.ChargeMaxTicks,
			atk.ChargeDamageScale, false, false, 0, 0, 0).Damage
		dmg := int(math.Round(float64(raw) * StructureDamageMultiplier(atk.DamageType)))
		if raw > 0 && dmg < 1 {
			dmg = 1
		}
		w.hitsResolved.Add(1)
		w.emit(EventBody{
			Tick: tick, Kind: protocol.EventHit,
			Attacker: attacker.NetID, Target: site.NetID,
			Amount: uint16(dmg), DamageType: atk.DamageType, AttackID: uint32(atk.ID),
		})
		if w.score != nil {
			w.score.AddGateDamage(attacker.NetID, dmg)
		}
		for _, ev := range st.OnGateDamaged(int64(tick), dmg) {
			w.emitWarNotice(site, ev, tick, attacker.Side)
		}
	}
}

// holdRepairIfBlocked undoes a state-driven repair (capture or reset) of a
// broken gate while a character overlaps the doorway; the repair waits.
func (w *World) holdRepairIfBlocked(site *FortressSite, healthBefore int, lastDamageBefore int64) {
	st := site.State
	if healthBefore <= 0 && st.GateHealth > healthBefore && w.doorwayBlocked(site) {
		st.GateHealth = healthBefore
		st.GateLastDamageTick = lastDamageBefore
		site.repairPending = true
	}
}

// repairGateIfDue repairs on gate_repair_after_s without damage or when a
// postponed repair finds the doorway clear.
func (w *World) repairGateIfDue(site *FortressSite, t int64) {
	st := site.State
	if !site.repairPending && !st.GateRepairDue(t) {
		return
	}
	if st.IsGateBroken() && w.doorwayBlocked(site) {
		site.repairPending = true
		return
	}
	if st.GateHealth < st.GateMax {
		st.RepairGate()
	}
	site.repairPending = false
}

// doorwayBlocked reports whether any living character overlaps the closed
// gate's box (capsule radius padding).
func (w *World) doorwayBlocked(site *FortressSite) bool {
	c, h := site.Layout.GateCenter, site.Layout.GateHalf
	for _, id := range w.order {
		e := w.entities[id]
		if e.Dead {
			continue
		}
		p := e.Char.Pos
		if p.X < c.X-h.X-CapsuleRadius || p.X > c.X+h.X+CapsuleRadius {
			continue
		}
		if p.Z < c.Z-h.Z-CapsuleRadius || p.Z > c.Z+h.Z+CapsuleRadius {
			continue
		}
		if p.Y > c.Y+h.Y || p.Y+CapsuleHeight < c.Y-h.Y {
			continue
		}
		return true
	}
	return false
}

func containsWar(events []int, want int) bool {
	for _, ev := range events {
		if ev == want {
			return true
		}
	}
	return false
}

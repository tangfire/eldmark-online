package game

import (
	"math"
	"sort"

	"github.com/tangfire/tickfire/protocol"
)

// EntityType distinguishes replicated bodies.
type EntityType uint8

const (
	EntityPlayer EntityType = iota
	EntityDummy
)

// History sizing: enough for MaxRewindTicks (24) plus slack.
const (
	historySize    = 32
	MaxRewindTicks = 24
	// RewindRejectSlackTicks is how far beyond the allowed rewind a hit's view
	// offset may go before the hit is rejected outright (combat_resolver.gd).
	RewindRejectSlackTicks = 8
	// RespawnDelayTicks is the Go slice's respawn delay (original flow uses the
	// downed system; 5 s at 60 Hz).
	RespawnDelayTicks = 300
	// DummyHealTicks is how long a training dummy waits before healing fully
	// (zone_bodies.gd: heals fully after 5 s).
	DummyHealTicks = 300
	// MaxEntities bounds a zone's replicated bodies (slice limit).
	MaxEntities = 64
)

// EventBody is a server-decided event before per-session sequencing.
type EventBody struct {
	Tick       uint32
	Kind       uint8
	Attacker   uint16
	Target     uint16
	Amount     uint16
	DamageType uint8
	HitFlags   uint8
	AttackID   uint32
	Killer     uint16
	Name       string
	X, Y, Z    float64
	Yaw        float64
	MaxHealth  uint16
	Reason     uint8
}

// Entity is one replicated body in the zone.
type Entity struct {
	NetID uint16
	Type  EntityType
	// SpawnTick is the tick the entity appeared at; re-announcements reuse it
	// so receivers can deduplicate (RemoteWorld ignores equal spawn ticks).
	SpawnTick   uint32
	Name        string
	Char        CharState
	Combat      *CombatState
	Health      int
	MaxHealth   int
	Dead        bool
	RespawnTick uint32
	// Dummy bookkeeping.
	LastDamagedTick uint32
	// Rewind inputs the actor refreshes every tick from the player's input
	// queue (view offset in quantized ticks, lead of the input being applied).
	ViewOffsetQ int16
	InputLead   int32
	TypicalLead int32
	// RTTTicks is the smoothed RTT in ticks (0 until the first ping).
	RTTTicks int
	// LastPitch is the pitch of the most recently applied input (snapshot only).
	LastPitch int16
	// SpawnPos is where this entity respawns.
	SpawnPos Vec3
	SpawnYaw float64
}

type histEntry struct {
	tick uint32
	pos  Vec3
	yaw  float64
}

type entityHistory struct {
	entries [historySize]histEntry
}

func (h *entityHistory) record(tick uint32, pos Vec3, yaw float64) {
	h.entries[tick&(historySize-1)] = histEntry{tick: tick, pos: pos, yaw: yaw}
}

// at returns the recorded state for tick, or false when it is outside the ring.
func (h *entityHistory) at(tick uint32) (Vec3, float64, bool) {
	e := h.entries[tick&(historySize-1)]
	if e.tick != tick {
		return Vec3{}, 0, false
	}
	return e.pos, e.yaw, true
}

// World owns every entity in one zone plus the pending event stream.
type World struct {
	Arena     Arena
	NextNetID uint16
	Tick      uint32

	entities map[uint16]*Entity
	order    []uint16 // deterministic iteration (ascending net id)
	history  map[uint16]*entityHistory

	pending []EventBody

	// Counters surfaced through metrics.
	AttacksStarted uint64
	HitsResolved   uint64
	HitsRejected   uint64
	Deaths         uint64
	Respawns       uint64
}

// NewWorld creates an empty world.
func NewWorld(arena Arena) *World {
	return &World{
		Arena:     arena,
		NextNetID: 1,
		entities:  make(map[uint16]*Entity),
		history:   make(map[uint16]*entityHistory),
	}
}

// Entity looks a body up by net id.
func (w *World) Entity(netID uint16) *Entity {
	return w.entities[netID]
}

// Entities returns all bodies in ascending net id order.
func (w *World) Entities() []*Entity {
	out := make([]*Entity, 0, len(w.order))
	for _, id := range w.order {
		out = append(out, w.entities[id])
	}
	return out
}

func (w *World) add(e *Entity) *Entity {
	w.entities[e.NetID] = e
	w.history[e.NetID] = &entityHistory{}
	i := sort.Search(len(w.order), func(i int) bool { return w.order[i] > e.NetID })
	w.order = append(w.order, 0)
	copy(w.order[i+1:], w.order[i:])
	w.order[i] = e.NetID
	return e
}

// SpawnPlayer adds a player body at pos facing yaw.
func (w *World) SpawnPlayer(name string, pos Vec3, yaw float64, spawnTick uint32) *Entity {
	id := w.NextNetID
	w.NextNetID++
	e := &Entity{
		NetID: id, Type: EntityPlayer, Name: name, SpawnTick: spawnTick,
		Char:   CharState{Pos: pos, Yaw: yaw, Grounded: pos.Y <= 0},
		Combat: NewCombatState(),
		Health: 100, MaxHealth: 100,
		SpawnPos: pos, SpawnYaw: yaw,
	}
	w.add(e)
	w.emitSpawn(e)
	return e
}

// SpawnDummy adds an immortal training dummy (still mode, neutral side).
func (w *World) SpawnDummy(pos Vec3, yaw float64, spawnTick uint32) *Entity {
	id := w.NextNetID
	w.NextNetID++
	e := &Entity{
		NetID: id, Type: EntityDummy, Name: "training_dummy", SpawnTick: spawnTick,
		Char:   CharState{Pos: pos, Yaw: yaw, Grounded: true},
		Combat: NewCombatState(),
		Health: 300, MaxHealth: 300,
		SpawnPos: pos, SpawnYaw: yaw,
	}
	w.add(e)
	w.emitSpawn(e)
	return e
}

// RemoveEntity despawns a body (leave or kick).
func (w *World) RemoveEntity(netID uint16, reason uint8) {
	if _, ok := w.entities[netID]; !ok {
		return
	}
	delete(w.entities, netID)
	delete(w.history, netID)
	for i, id := range w.order {
		if id == netID {
			w.order = append(w.order[:i], w.order[i+1:]...)
			break
		}
	}
	w.emit(EventBody{Kind: protocol.EventDespawn, Target: netID, Reason: reason})
}

func (w *World) emit(e EventBody) {
	w.pending = append(w.pending, e)
}

// emitSpawn queues the SPAWN of an entity with its ORIGINAL spawn tick, so a
// re-announcement deduplicates on the receiver (equal spawn tick = repeat).
func (w *World) emitSpawn(e *Entity) {
	w.pending = append(w.pending, EventBody{
		Kind: protocol.EventSpawn, Target: e.NetID, Name: e.Name,
		Tick: e.SpawnTick,
		X:    e.Char.Pos.X, Y: e.Char.Pos.Y, Z: e.Char.Pos.Z,
		Yaw: e.Char.Yaw, MaxHealth: uint16(e.MaxHealth),
	})
}

// AnnounceExisting queues SPAWN events for every entity already in the world:
// what a late joiner must learn about bodies that spawned before it arrived.
func (w *World) AnnounceExisting() {
	for _, e := range w.Entities() {
		w.emitSpawn(e)
	}
}

// DrainEvents returns and clears the pending event bodies.
func (w *World) DrainEvents() []EventBody {
	out := w.pending
	w.pending = nil
	return out
}

// Step advances the whole world one tick: input-driven characters, combat
// resolution with lag compensation, deaths and respawns. inputs maps net id to
// the input applied this tick (players only; entities absent are neutral).
func (w *World) Step(tick uint32, inputs map[uint16]Input) {
	w.Tick = tick

	// 1. Movement + action machine, ascending net id (deterministic order).
	for _, id := range w.order {
		e := w.entities[id]
		if e.Dead {
			continue
		}
		in, has := inputs[id]
		if !has {
			in = Input{Tick: tick}
		}
		action := e.Combat.Step(in, e.Char.Grounded, tick, e.Char.PrevButtons)
		if e.Combat.Action == ActionLight && e.Combat.ActionTick == tick {
			w.AttacksStarted++
		}
		e.Char.Simulate(in, action, w.Arena)
		e.LastPitch = in.Pitch
	}

	// 2. Record post-move history for rewind.
	for _, id := range w.order {
		e := w.entities[id]
		w.history[id].record(tick, e.Char.Pos, e.Char.Yaw)
	}

	// 3. Combat: resolve active-window hits with lag compensation.
	w.resolveHits(tick)

	// 4. Deaths, respawns and dummy self-heal.
	w.stepLifecycle(tick)
}

// resolveHits ports the active-window hit test of CombatResolver (simplified:
// no line-of-sight world geometry in the flat arena, no block/parry/dodge).
func (w *World) resolveHits(tick uint32) {
	for _, id := range w.order {
		attacker := w.entities[id]
		if attacker.Dead || attacker.Combat.Action != ActionLight {
			continue
		}
		atk := attacker.Combat.Attack
		rel := int(tick - attacker.Combat.ActionTick)
		if rel < atk.ActiveFrom() || rel >= atk.ActiveTo() {
			continue
		}

		// Rewind budget (combat_resolver.gd): min(MaxRewindTicks, rtt + lead +
		// clamp(ceil(interp/8),4,12) + 2). The Go slice has no client interp
		// delay, so the clamp's lower bound (4) stands in for it.
		lead := int(attacker.TypicalLead)
		allowed := attacker.RTTTicks + lead + 4 + 2
		if allowed > MaxRewindTicks {
			allowed = MaxRewindTicks
		}
		if allowed < 0 {
			allowed = 0
		}
		viewOffset := int(attacker.ViewOffsetQ) / 16 // VIEW_OFFSET_Q_SCALE
		if viewOffset > allowed+RewindRejectSlackTicks {
			w.HitsRejected++
			continue
		}
		rewind := viewOffset
		if rewind > allowed {
			rewind = allowed
		}
		if rewind < 0 {
			rewind = 0
		}
		viewTick := tick - uint32(rewind)

		attPos, attYaw := w.stateAt(id, viewTick)
		for _, tid := range w.order {
			if tid == id {
				continue
			}
			target := w.entities[tid]
			if target.Dead || attacker.Combat.HitTargets[tid] {
				continue
			}
			tPos, _ := w.stateAt(tid, viewTick)
			if !SectorHitsCapsule(attPos, attYaw, atk.Shape, tPos) {
				continue
			}
			attacker.Combat.HitTargets[tid] = true
			w.applyHit(attacker, target, atk, tick)
		}
	}
}

// stateAt returns the historical (or current) position/yaw of an entity.
func (w *World) stateAt(id uint16, tick uint32) (Vec3, float64) {
	e := w.entities[id]
	if e == nil {
		return Vec3{}, 0
	}
	if pos, yaw, ok := w.history[id].at(tick); ok {
		return pos, yaw
	}
	return e.Char.Pos, e.Char.Yaw
}

// computeDamage is DamageFormula with the Go slice's stat defaults (no block,
// no armor, no resistance): final = round(raw * (1000+armor_ref)/(1000+armor)).
func computeDamage(base int) int {
	const armorRef, armor = 0, 0
	final := float64(base) * float64(1000+armorRef) / float64(1000+armor)
	d := int(math.Round(final))
	if d < 1 {
		d = 1
	}
	return d
}

func (w *World) applyHit(attacker, target *Entity, atk *AttackDef, tick uint32) {
	damage := computeDamage(atk.BaseDamage)
	w.HitsResolved++

	if target.Type == EntityDummy {
		// Immortal training dummy: health never drops below 1, full heal after 5 s.
		target.Health -= damage
		if target.Health < 1 {
			target.Health = 1
		}
		target.LastDamagedTick = tick
	} else {
		target.Health -= damage
	}
	w.emit(EventBody{
		Tick: tick, Kind: protocol.EventHit,
		Attacker: attacker.NetID, Target: target.NetID,
		Amount: uint16(damage), DamageType: atk.DamageType, AttackID: attacker.Combat.AttackID,
	})

	if target.Type != EntityDummy && target.Health <= 0 && !target.Dead {
		target.Dead = true
		target.RespawnTick = tick + RespawnDelayTicks
		target.Combat.Reset()
		w.Deaths++
		w.emit(EventBody{Tick: tick, Kind: protocol.EventDeath, Target: target.NetID, Killer: attacker.NetID})
		w.emit(EventBody{Tick: tick, Kind: protocol.EventKill, Target: target.NetID, Killer: attacker.NetID})
	}
}

func (w *World) stepLifecycle(tick uint32) {
	for _, id := range w.order {
		e := w.entities[id]
		switch e.Type {
		case EntityDummy:
			if e.Health < e.MaxHealth && tick-e.LastDamagedTick >= DummyHealTicks {
				e.Health = e.MaxHealth
			}
		case EntityPlayer:
			if e.Dead && tick >= e.RespawnTick {
				e.Dead = false
				e.Health = e.MaxHealth
				e.Char.Pos = e.SpawnPos
				e.Char.Vel = Vec3{}
				e.Char.Yaw = e.SpawnYaw
				e.Char.Grounded = e.SpawnPos.Y <= 0
				e.Char.PrevButtons = 0
				e.Char.CoyoteTicks = 0
				e.Char.JumpBufferTicks = 0
				e.Combat.Reset()
				w.Respawns++
				w.emit(EventBody{Tick: tick, Kind: protocol.EventRespawn, Target: id})
			}
		}
	}
}

// BuildOwnState fills the snapshot's local player state.
func (w *World) BuildOwnState(e *Entity, tick uint32) protocol.OwnState {
	flags := uint8(0)
	if e.Char.Grounded {
		flags |= protocol.StateGrounded
	}
	if e.Dead {
		flags |= protocol.StateDead
	}
	health := e.Health
	if health < 0 {
		health = 0
	}
	combo := e.Combat.ComboStep
	if e.Combat.Action == ActionNone {
		combo = 0
	}
	action := protocol.ActionNone
	if e.Combat.Action == ActionLight {
		action = protocol.ActionLight
	}
	return protocol.OwnState{
		X: float32(e.Char.Pos.X), Y: float32(e.Char.Pos.Y), Z: float32(e.Char.Pos.Z),
		VX: float32(e.Char.Vel.X), VY: float32(e.Char.Vel.Y), VZ: float32(e.Char.Vel.Z),
		Yaw:         QuantizeYaw(e.Char.Yaw),
		Pitch:       e.LastPitch,
		Flags:       flags,
		Action:      action,
		ActionTick:  e.Combat.ActionTick,
		ComboStep:   uint8(combo),
		Health:      uint16(health),
		MaxHealth:   uint16(e.MaxHealth),
		Coyote:      uint8(e.Char.CoyoteTicks),
		JumpBuffer:  uint8(e.Char.JumpBufferTicks),
		RespawnTick: e.RespawnTick,
	}
}

// EntityRecords fills every replicated body except the recipient's own.
func (w *World) EntityRecords(exclude uint16) []protocol.EntityRecord {
	out := make([]protocol.EntityRecord, 0, len(w.order))
	for _, id := range w.order {
		if id == exclude {
			continue
		}
		e := w.entities[id]
		flags := uint8(0)
		if e.Dead {
			flags |= protocol.EntFlagDead
		}
		if e.Type == EntityPlayer {
			flags |= protocol.EntFlagPlayer
		}
		health := e.Health
		if health < 0 {
			health = 0
		}
		action := protocol.ActionNone
		if e.Combat.Action == ActionLight {
			action = protocol.ActionLight
		}
		out = append(out, protocol.EntityRecord{
			NetID:  id,
			X:      float32(e.Char.Pos.X),
			Y:      float32(e.Char.Pos.Y),
			Z:      float32(e.Char.Pos.Z),
			Yaw:    QuantizeYaw(e.Char.Yaw),
			Health: uint16(health),
			Flags:  flags,
			Action: action,
		})
	}
	return out
}

// QuantizeYaw maps a yaw in radians to the wire's u16 (fposmod(yaw, TAU) /
// TAU * 65536), matching PlayerInput._quantize_yaw.
func QuantizeYaw(yaw float64) uint16 {
	if math.IsNaN(yaw) || math.IsInf(yaw, 0) {
		return 0
	}
	tau := 2 * math.Pi
	wrapped := math.Mod(yaw, tau)
	if wrapped < 0 {
		wrapped += tau
	}
	q := int(math.Round(wrapped/tau*65536)) % 65536
	return uint16(q)
}

// UnquantizeYaw is the inverse of QuantizeYaw (client-side prediction mirror).
func UnquantizeYaw(q uint16) float64 {
	return float64(q) / 65536 * 2 * math.Pi
}

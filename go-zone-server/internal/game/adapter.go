package game

import (
	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/zone"
)

// SpawnPoint is one entry of the zone's round-robin spawn table.
type SpawnPoint struct {
	Pos Vec3
	Yaw float64
}

// Adapter exposes an Eldmark World through the tickfire zone.Game interface.
// It owns the spawn table and converts between the framework's wire types and
// the simulation's internal types; the rules stay in World.
type Adapter struct {
	world      *World
	spawns     []SpawnPoint
	spawnRound int
}

// NewAdapter wraps a world with a spawn table (at least one entry).
func NewAdapter(world *World, spawns []SpawnPoint) *Adapter {
	if len(spawns) == 0 {
		spawns = []SpawnPoint{{Pos: Vec3{}, Yaw: 0}}
	}
	return &Adapter{world: world, spawns: spawns}
}

// Join spawns the player's entity at the next spawn point. The late-join
// roster is NOT broadcast from here — JoinEvents hands it to the joining
// session only (zone.JoinEvents capability, M6-1C §1.3).
func (a *Adapter) Join(tick uint32, who zone.Identity) (zone.EntityID, bool) {
	// The verifier attached the game-interpreted app-data (M6-2A §1.6):
	// the legacy storage key and the VERIFIED realm. Every production
	// ticket carries it since ticket pv2; without a valid realm the body
	// cannot be placed and the join is refused (the auth path already
	// rejected the ticket with RejectRealm before this point).
	ad, err := auth.DecodeAppData(who.AppData)
	if err != nil {
		return 0, false
	}
	if ad.Realm < 1 || ad.Realm > 3 {
		return 0, false
	}
	legacyCID := ad.LegacyCharacterID
	if legacyCID == "" {
		legacyCID = who.CharacterID
	}
	sp := a.spawns[a.spawnRound%len(a.spawns)]
	a.spawnRound++
	e := a.world.SpawnPlayer(who.CharacterName, int(ad.Realm), sp.Pos, sp.Yaw, tick)
	e.UserID = who.UserID
	e.CharacterID = legacyCID
	return zone.EntityID(e.NetID), true
}

// JoinEvents returns the late-join roster — every body and structure that
// existed before this join, excluding the joiner's own SPAWN (broadcast by
// SpawnPlayer). The actor delivers it to the joining session only, through
// the same sequencing/retransmission path as broadcast events; old sessions
// never receive the roster again.
func (a *Adapter) JoinEvents(tick uint32, who zone.Identity, entity zone.EntityID) []protocol.Event {
	bodies := a.world.RosterSpawns(uint16(entity))
	if len(bodies) == 0 {
		return nil
	}
	out := make([]protocol.Event, 0, len(bodies))
	for _, b := range bodies {
		out = append(out, eventFromBody(b))
	}
	return out
}

// Leave despawns an entity.
func (a *Adapter) Leave(entity zone.EntityID, reason uint8) {
	a.world.RemoveEntity(uint16(entity), reason)
}

// Step converts wire inputs into simulation inputs, refreshes the rewind
// parameters the combat resolver reads and advances the world one tick.
func (a *Adapter) Step(tick uint32, inputs map[zone.EntityID]protocol.Input, rewind map[zone.EntityID]zone.RewindParams) {
	converted := make(map[uint16]Input, len(inputs))
	for id, in := range inputs {
		converted[uint16(id)] = FromProtocol(in)
	}
	for id, rw := range rewind {
		if e := a.world.Entity(uint16(id)); e != nil {
			e.ViewOffsetQ = rw.ViewOffsetQ
			e.InputLead = rw.Lead
			e.TypicalLead = rw.TypicalLead
		}
	}
	a.world.Step(tick, converted)
}

// DrainEvents returns world events in wire form (Seq left for the actor).
func (a *Adapter) DrainEvents() []protocol.Event {
	bodies := a.world.DrainEvents()
	if len(bodies) == 0 {
		return nil
	}
	out := make([]protocol.Event, 0, len(bodies))
	for _, b := range bodies {
		out = append(out, eventFromBody(b))
	}
	return out
}

// eventFromBody maps a simulation event body to its wire form (Seq left for
// the actor; shared by DrainEvents and JoinEvents).
func eventFromBody(b EventBody) protocol.Event {
	return protocol.Event{
		Seq: 0, Tick: b.Tick, Kind: b.Kind,
		Attacker: b.Attacker, Target: b.Target, Amount: b.Amount,
		DamageType: b.DamageType, HitFlags: b.HitFlags, AttackID: b.AttackID,
		Killer: b.Killer, Name: b.Name,
		X: float32(b.X), Y: float32(b.Y), Z: float32(b.Z), Yaw: float32(b.Yaw),
		MaxHealth: b.MaxHealth, Reason: b.Reason,
	}
}

// OwnState is the recipient's authoritative snapshot state.
func (a *Adapter) OwnState(entity zone.EntityID, tick uint32) (protocol.OwnState, bool) {
	e := a.world.Entity(uint16(entity))
	if e == nil {
		return protocol.OwnState{}, false
	}
	return a.world.BuildOwnState(e, tick), true
}

// EntityRecords lists the other entities the recipient can see.
func (a *Adapter) EntityRecords(entity zone.EntityID) []protocol.EntityRecord {
	return a.world.EntityRecords(uint16(entity))
}

// World exposes the underlying simulation (tests and metrics use it).
func (a *Adapter) World() *World { return a.world }

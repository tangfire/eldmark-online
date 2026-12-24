package game

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/tangfire/tickfire/protocol"
)

// EntityType distinguishes replicated bodies.
type EntityType uint8

const (
	EntityPlayer EntityType = iota
	EntityDummy
	// EntityNpc is a server-driven body with an NpcBrain (M5 slice).
	EntityNpc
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

// Corpse and reinforcement rules (npc_spawner_system.gd, M6-3C §E).
const (
	// NpcCorpseTicks is CORPSE_TICKS: a dead NPC body stays in the world for
	// 5 s and is then removed (its own respawn clock is separate).
	NpcCorpseTicks = 300
	// ReinforcementRadius is REINFORCEMENT_RADIUS: where the adds appear
	// around the boss that called them.
	ReinforcementRadius = 3.5
	// The spawner seeds each reinforcement brain with
	// 900001 + reinforcements_total * 7919 (deterministic regardless of id).
	ReinforcementSeedBase = 900001
	ReinforcementSeedStep = 7919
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
	// Realm rides SPAWN events only (the tickfire codec writes it in
	// that branch): the verified faction of the spawned body, read by
	// the client to build SocialTarget (M6-2A §1.6 / M6-2C-05 item17).
	Realm uint8
}

// Entity is one replicated body in the zone.
type Entity struct {
	NetID uint16
	Type  EntityType
	// Side is the faction code (0 = the Hollow/neutral, 1..3 = the realm;
	// faction_rules.gd). Players get their realm at spawn, NPCs at spawn time
	// (the fortress garrison sets it to the owner).
	Side int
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
	// DeathTick is the tick the entity died (corpse clock, M6-3C §E); 0 = alive.
	DeathTick uint32
	// LastRealInputTick is when this entity last produced an input without
	// the substituted bit (presence in the capture circle, section 1.2).
	LastRealInputTick int64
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
	// SpawnPos is where this entity respawns (for NPCs: the leash post).
	SpawnPos Vec3
	SpawnYaw float64
	// UserID/CharacterID come from the verified join ticket (players only);
	// the combat reward settler needs them to attribute kills.
	UserID      string
	CharacterID string
	// CharRef is the GLOBAL character reference (M6-2A): the session key
	// the verifier passed as Identity.CharacterID. CharacterID above stays
	// the LEGACY storage key (settlement/quests read it unchanged);
	// CharRef is what the chat router and online presence publish
	// (CHAT_MIGRATION §5). Empty for NPCs.
	CharRef string
	// Npc is the AI brain; nil for players and the training dummy.
	Npc *NpcBrain
	// DamageFrom is the upstream Combatant ledger (damage received per
	// attacker); NPC target scoring reads it.
	DamageFrom map[uint16]uint32
	// Stats is the authoritative combat snapshot (M6-4 §D/E): armor by class,
	// per-type resistances (permille), outgoing damage scale and level.
	Stats CombatStats
	// consumeRevisionFloor is the Nakama Revision of the latest accepted
	// consumable confirmation (M7-01 §C): an older snapshot fetched before
	// the consume must not roll the consumable counts back.
	consumeRevisionFloor int64
	// Effects are the active server status effects (M6-4 §G), sorted by
	// status id, at most CombatMaxEffectsPerEntity.
	Effects []ActiveEffect
}

// CombatStats is a body's combat attributes. Defaults are the rules
// reference armor (393 physical / 347 elemental) and scale 1.0, which keep
// the pre-M6-4 damage numbers unchanged until real equipment arrives.
type CombatStats struct {
	PhysicalArmor  int
	ElementalArmor int
	Resistances    [6]int // permille by damage type (0..5)
	DamageScale    float64
	Level          int
	Version        int64
}

// DefaultCombatStats returns the neutral reference stats.
func DefaultCombatStats() CombatStats {
	return CombatStats{
		PhysicalArmor:  CombatArmorReference,
		ElementalArmor: CombatArmorReferenceElemental,
		Resistances:    [6]int{},
		DamageScale:    1.0,
		Level:          1,
	}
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

// pendingSpawn is a spawner respawn waiting for its clock after the corpse
// was removed at CORPSE_TICKS: the replacement is a NEW body (new net id,
// fresh brain) at the post, like the original spawner creating a member.
type pendingSpawn struct {
	at   uint32
	name string
	def  NpcDefinition
	pos  Vec3
	yaw  float64
	side int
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

	// npcTokens is the attack-token table (attack_tokens.gd): at most
	// NpcMaxTokensPerTarget live claims per target, TTL NpcTokenTTLTicks.
	npcTokens map[uint16][]npcToken

	// Fortress slice (nil/empty until AddFortress; fortress_controller.go).
	forts        map[string]*FortressSite
	fortOrder    []*FortressSite
	respawnTable []RespawnPoint
	score        *WarScore

	// onNPCKill is the combat reward sink (nil = off): fired when a player
	// kills an NPC; the main package maps it to the Nakama settler.
	onNPCKill func(killer, victim *Entity, tick uint32)
	// onFortCapture reports the capture's in-circle capturers (M5-4 quest
	// progress); nil = off.
	onFortCapture func(fortID string, capturerIDs []uint16, tick uint32)

	// InstanceID is this zone instance's identity for the contribution
	// rules (M6-2C.1b): the same-instance check of SOC-23 and the Zone
	// half of NpcLifeID. The zone host sets it before ticking; "" is the
	// single implicit instance of tests and small slices.
	InstanceID string
	// contributions holds the per-NPC-life contribution ledgers
	// (npcs.md §4.4), keyed by net id with the current life generation;
	// nil until first use, bounded by the live NPC count.
	contributions map[uint16]*npcContribution

	// Counters surfaced through metrics. Atomics: the metrics HTTP
	// handler and the e2e tests read them while the actor goroutine
	// ticks (a plain uint64 read there is a data race — M6-3A §D3).
	attacksStarted atomic.Uint64
	hitsResolved   atomic.Uint64
	hitsRejected   atomic.Uint64
	deaths         atomic.Uint64
	respawns       atomic.Uint64
	patrolStuck    atomic.Uint64
	// M6-3B: forced resets of an NPC (the RETURN teleport after
	// RETURN_MAX_TICKS / MAX_STUCK) and the navigation counters.
	npcTeleports   atomic.Uint64
	navSearches    atomic.Uint64
	navFailures    atomic.Uint64
	navReplans     atomic.Uint64
	navStalls      atomic.Uint64
	navSearchNanos atomic.Uint64
	navSearchMax   atomic.Uint64
	navSearchZero  atomic.Uint64
	// M7-03 navigation failure classification + recent failure ring.
	navFailStart       atomic.Uint64
	navFailGoal        atomic.Uint64
	navFailBudget      atomic.Uint64
	navFailUnreachable atomic.Uint64
	navFailPathLen     atomic.Uint64
	navFailBackoffs    atomic.Uint64
	navFailMu          sync.Mutex
	navFailRing        []NavFailureRecord
	navFailRingLimit   int
	// M7-04 bounded slow navigation-search trace (same-tick correlation).
	navSlowMu          sync.Mutex
	navSlowThresholdNs int64
	navSlowMax         int
	navSlowRing        []NavSlowSearchRecord
	navSlowSearches    atomic.Uint64
	// M7-03 NPC load / combat accounting.
	npcEngaged        atomic.Uint64
	npcCombatTicks    atomic.Uint64
	npcDeaths         atomic.Uint64
	playerDeaths      atomic.Uint64
	npcRespawns       atomic.Uint64
	playerRespawns    atomic.Uint64
	npcReinforcements atomic.Uint64
	npcTargetLost     atomic.Uint64
	// M7-04 NPC accounting split: registered bodies (including dead
	// corpses waiting for cleanup), living NPCs, corpses and engaged living
	// NPCs are tracked separately, with cumulative per-tick counts and an
	// alive-count histogram so validation never infers per-frame survival
	// from 1 s samples.
	npcRegistered  atomic.Uint64
	npcCorpses     atomic.Uint64
	npcStepTicks   atomic.Uint64
	npcCorpseTicks atomic.Uint64
	npcAliveAny    atomic.Uint64
	npcAliveHist   [NpcAliveHistogramBuckets]atomic.Uint64
	// M7-03 bounded tick diagnostics (nil = zero overhead normal path).
	diag *TickDiagnostics
	// M7-02 live gauges + projectile/status counters for standalone /metrics.
	liveEntities      atomic.Uint64
	liveNpcs          atomic.Uint64
	liveProjectiles   atomic.Uint64
	liveStatusEffects atomic.Uint64
	projFired         atomic.Uint64
	projImpact        atomic.Uint64
	projExpired       atomic.Uint64
	projPeak          atomic.Uint64
	statusApplied     atomic.Uint64
	statusRemoved     atomic.Uint64
	statusPulses      atomic.Uint64

	// Reinforcements (M6-3C §E): living and dead adds called by a boss,
	// keyed by the fortress they belong to ("" for a standalone boss) and a
	// bounded queue of spawner respawns whose body expired before its clock.
	extras             map[string][]uint16
	reinforcementTotal int
	pendingSpawns      []pendingSpawn

	// InputDebug logs one line per player tick that carries buttons or an
	// active combat action (cmd flag -debug-inputs): the E2E trace that
	// aligns a client swing with what Combat.Step actually received
	// (M6-1A §4.2). Off by default; print-only, no behaviour change.
	InputDebug bool

	// Projectiles (M6-4 §F): live arrows in spawn order, the id allocator
	// with its quarantine table and cumulative counters. Owned by the
	// simulation goroutine only.
	projectiles          []*Projectile
	nextProjectileID     uint16
	projectileQuarantine map[uint16]uint32
	projectileCounters   ProjectileCounters
	statusCounters       StatusCounters

	// Consumable confirmation (M6-4 §I): when a sink is installed the potion
	// effect waits for Nakama's signed consume confirmation; a rejection
	// rolls the local charge/cooldown back. Without a sink the effect is
	// applied immediately (standalone world tests).
	onConsumeSink    func(ConsumeEvent)
	pendingConsumes  map[string]*pendingConsume
	consumePre       map[uint16]consumePreState
	consumeConfirmed int
	consumeRejected  int
	consumeStale     int

	// FortressPersistence saves the fortress state after step 4b when set
	// (M6-4 §L; nil = no persistence).
	fortressPersistence *FortressPersistence
}

// NewWorld creates an empty world.
func NewWorld(arena Arena) *World {
	return &World{
		Arena:                arena,
		NextNetID:            1,
		entities:             make(map[uint16]*Entity),
		history:              make(map[uint16]*entityHistory),
		npcTokens:            make(map[uint16][]npcToken),
		nextProjectileID:     FirstProjectileID,
		projectileQuarantine: make(map[uint16]uint32),
		pendingConsumes:      make(map[string]*pendingConsume),
		consumePre:           make(map[uint16]consumePreState),
	}
}

// AttacksStarted, HitsResolved, HitsRejected, Deaths and Respawns are
// the metrics counters read from other goroutines (HTTP scrape, tests):
// atomic loads, never a plain field read.
func (w *World) AttacksStarted() uint64 { return w.attacksStarted.Load() }
func (w *World) HitsResolved() uint64   { return w.hitsResolved.Load() }
func (w *World) HitsRejected() uint64   { return w.hitsRejected.Load() }
func (w *World) Deaths() uint64         { return w.deaths.Load() }
func (w *World) Respawns() uint64       { return w.respawns.Load() }

// M7-02 standalone /metrics gauges (updated once per Step on the tick
// goroutine; HTTP readers only load atomics).
func (w *World) LiveEntities() uint64        { return w.liveEntities.Load() }
func (w *World) LiveNpcs() uint64            { return w.liveNpcs.Load() }
func (w *World) LiveProjectileCount() uint64 { return w.liveProjectiles.Load() }
func (w *World) LiveStatusEffects() uint64   { return w.liveStatusEffects.Load() }
func (w *World) ProjectilesFired() uint64    { return w.projFired.Load() }
func (w *World) ProjectilesImpact() uint64   { return w.projImpact.Load() }
func (w *World) ProjectilesExpired() uint64  { return w.projExpired.Load() }
func (w *World) ProjectilesPeak() uint64     { return w.projPeak.Load() }
func (w *World) StatusesApplied() uint64     { return w.statusApplied.Load() }
func (w *World) StatusesRemoved() uint64     { return w.statusRemoved.Load() }
func (w *World) StatusPulses() uint64        { return w.statusPulses.Load() }

func (w *World) publishLiveStats() {
	var registered, alive, corpses, engaged, effects uint64
	for _, e := range w.entities {
		if e.Type == EntityNpc {
			registered++
			if e.Dead {
				// M7-04 fix: a dead NPC body waiting for corpse cleanup or
				// same-body respawn is NOT alive. It is counted separately
				// as a registered corpse.
				corpses++
			} else {
				alive++
				if e.Npc != nil && e.Npc.State == NpcCombat {
					engaged++
				}
			}
		}
		effects += uint64(len(e.Effects))
	}
	w.liveEntities.Store(uint64(len(w.entities)))
	w.npcRegistered.Store(registered)
	w.liveNpcs.Store(alive)
	w.npcCorpses.Store(corpses)
	w.npcEngaged.Store(engaged)
	w.npcStepTicks.Add(1)
	if alive > 0 {
		w.npcAliveAny.Add(1)
	}
	if corpses > 0 {
		w.npcCorpseTicks.Add(1)
	}
	bucket := alive
	if bucket >= NpcAliveHistogramBuckets {
		bucket = NpcAliveHistogramBuckets - 1
	}
	w.npcAliveHist[bucket].Add(1)
	if engaged > 0 {
		w.npcCombatTicks.Add(1)
	}
	w.liveProjectiles.Store(uint64(len(w.projectiles)))
	w.liveStatusEffects.Store(effects)
	w.projFired.Store(uint64(w.projectileCounters.Fired))
	w.projImpact.Store(uint64(w.projectileCounters.Impact))
	w.projExpired.Store(uint64(w.projectileCounters.Expired))
	w.projPeak.Store(uint64(w.projectileCounters.Peak))
	w.statusApplied.Store(uint64(w.statusCounters.Applied))
	w.statusRemoved.Store(uint64(w.statusCounters.Removed))
	w.statusPulses.Store(uint64(w.statusCounters.Pulses))
}

// PatrolStuck counts bounded-recovery events: a patrolling NPC that could
// not advance for MAX_STUCK checks skipped the unreachable point (M6-3A).
func (w *World) PatrolStuck() uint64 { return w.patrolStuck.Load() }

// NpcTeleports counts forced resets of an NPC (M6-3B): the RETURN teleport
// after RETURN_MAX_TICKS or MAX_STUCK consecutive stuck checks. Normal
// reachable returns must not use it.
func (w *World) NpcTeleports() uint64 { return w.npcTeleports.Load() }

// NavSearches, NavFailures and NavReplans are the navigation counters
// (M6-3B): path searches started, searches that found no path, and
// recomputations of a path that already existed (goal moved, gate state
// changed, stuck repath or deadline).
func (w *World) NavSearches() uint64 { return w.navSearches.Load() }
func (w *World) NavFailures() uint64 { return w.navFailures.Load() }
func (w *World) NavReplans() uint64  { return w.navReplans.Load() }

// NavStalls counts navigation progress stalls (M6-3B.2): a moving NPC that
// did not get NpcNavProgressMin closer to its current waypoint within
// NpcNavNoProgressTicks had its path dropped for a bounded replan.
func (w *World) NavStalls() uint64 { return w.navStalls.Load() }

// NavSearchNanos is the accumulated wall time of the path searches
// (monotonicNanos: QPC on Windows, nanosecond time.Since elsewhere).
func (w *World) NavSearchNanos() uint64 { return w.navSearchNanos.Load() }

// NavSearchMaxNanos is the longest single path search observed.
func (w *World) NavSearchMaxNanos() uint64 { return w.navSearchMax.Load() }

// NavSearchZeroSamples counts searches whose measured wall time was zero
// (below the clock resolution): a non-zero value means the clock is too
// coarse for the timer in use, not that the search was free.
func (w *World) NavSearchZeroSamples() uint64 { return w.navSearchZero.Load() }

// M7-03 navigation failure classification counters (same meaning as
// NavFailures, split by the actual findPath reason).
func (w *World) NavFailStartSnap() uint64   { return w.navFailStart.Load() }
func (w *World) NavFailGoalSnap() uint64    { return w.navFailGoal.Load() }
func (w *World) NavFailBudget() uint64      { return w.navFailBudget.Load() }
func (w *World) NavFailUnreachable() uint64 { return w.navFailUnreachable.Load() }
func (w *World) NavFailPathLen() uint64     { return w.navFailPathLen.Load() }
func (w *World) NavFailBackoffs() uint64    { return w.navFailBackoffs.Load() }

// NavFailureRecord is one bounded navigation failure event for replay.
type NavFailureRecord struct {
	Tick        uint32 `json:"tick"`
	From        Vec3   `json:"from"`
	To          Vec3   `json:"to"`
	Realm       int    `json:"realm"`
	Reason      string `json:"reason"`
	Expansions  int    `json:"expansions"`
	GateBlocked bool   `json:"gate_blocked"`
	// M7-04 NPC/target context when the search came from NPC steering.
	NPCNetID uint16 `json:"npc_net_id,omitempty"`
	NPCName  string `json:"npc_name,omitempty"`
	TargetID uint16 `json:"target_id,omitempty"`
}

// NavSlowSearchRecord is one slow path search with the requesting NPC, target
// state, result, expansion/path sizes, tile-cache work and gate state. It is
// bounded and only recorded when nav diagnostics are armed.
type NavSlowSearchRecord struct {
	Tick           uint32  `json:"tick"`
	From           Vec3    `json:"from"`
	To             Vec3    `json:"to"`
	Realm          int     `json:"realm"`
	NPCNetID       uint16  `json:"npc_net_id,omitempty"`
	NPCName        string  `json:"npc_name,omitempty"`
	NPCState       uint8   `json:"npc_state"`
	TargetNetID    uint16  `json:"target_net_id,omitempty"`
	TargetName     string  `json:"target_name,omitempty"`
	TargetState    uint8   `json:"target_state"`
	TargetDead     bool    `json:"target_dead"`
	TargetGrounded bool    `json:"target_grounded"`
	TargetY        float64 `json:"target_y"`
	Reached        bool    `json:"reached"`
	Reason         string  `json:"reason"`
	Expansions     int     `json:"expansions"`
	RawPathLen     int     `json:"raw_path_len"`
	PathLen        int     `json:"path_len"`
	ElapsedNs      int64   `json:"elapsed_ns"`
	ElapsedUs      int64   `json:"elapsed_us"`
	TilesBefore    int     `json:"tiles_before"`
	TilesCached    int     `json:"tiles_cached"`
	TileBuilds     uint64  `json:"tile_builds"`
	TileEvictions  uint64  `json:"tile_evictions"`
	CellBuilds     uint64  `json:"cell_builds"`
	EdgeChecks     uint64  `json:"edge_checks"`
	GateBlocked    bool    `json:"gate_blocked"`
	GateOwner      int     `json:"gate_owner"`
	GateBroken     bool    `json:"gate_broken"`
}

const navFailureRingCap = 64

// SetNavFailureRingSize changes the bounded failure ring capacity (values
// below the default 64 are ignored). Used by acceptance runs to keep a fuller
// stratified sample without changing the production default.
func (w *World) SetNavFailureRingSize(n int) {
	if n < navFailureRingCap {
		n = navFailureRingCap
	}
	w.navFailMu.Lock()
	w.navFailRingLimit = n
	if len(w.navFailRing) > n {
		w.navFailRing = append([]NavFailureRecord(nil), w.navFailRing[len(w.navFailRing)-n:]...)
	}
	w.navFailMu.Unlock()
}

// SetNavDiagnostics arms the bounded slow-search trace (thresholdNs <= 0
// disables it).
func (w *World) SetNavDiagnostics(thresholdNs int64, maxSlow int) {
	if maxSlow <= 0 {
		maxSlow = 128
	}
	w.navSlowMu.Lock()
	defer w.navSlowMu.Unlock()
	w.navSlowThresholdNs = thresholdNs
	w.navSlowMax = maxSlow
}

func (w *World) recordNavFailure(r NavFailureRecord) {
	limit := w.navFailRingLimit
	if limit < navFailureRingCap {
		limit = navFailureRingCap
	}
	w.navFailMu.Lock()
	defer w.navFailMu.Unlock()
	if len(w.navFailRing) < limit {
		w.navFailRing = append(w.navFailRing, r)
		return
	}
	copy(w.navFailRing, w.navFailRing[1:])
	w.navFailRing[len(w.navFailRing)-1] = r
}

// NavFailureLog returns a copy of the recent navigation failures (bounded).
func (w *World) NavFailureLog() []NavFailureRecord {
	w.navFailMu.Lock()
	defer w.navFailMu.Unlock()
	out := make([]NavFailureRecord, len(w.navFailRing))
	copy(out, w.navFailRing)
	return out
}

func (w *World) recordNavSlow(r NavSlowSearchRecord) {
	r.ElapsedUs = r.ElapsedNs / 1000
	w.navSlowMu.Lock()
	defer w.navSlowMu.Unlock()
	maxSlow := w.navSlowMax
	if maxSlow <= 0 {
		maxSlow = 128
	}
	if len(w.navSlowRing) < maxSlow {
		w.navSlowRing = append(w.navSlowRing, r)
		return
	}
	copy(w.navSlowRing, w.navSlowRing[1:])
	w.navSlowRing[len(w.navSlowRing)-1] = r
}

// NavSlowLog returns the armed threshold and a bounded copy of slow searches.
func (w *World) NavSlowLog() (int64, []NavSlowSearchRecord) {
	w.navSlowMu.Lock()
	defer w.navSlowMu.Unlock()
	out := make([]NavSlowSearchRecord, len(w.navSlowRing))
	copy(out, w.navSlowRing)
	return w.navSlowThresholdNs, out
}

// NavSlowSearches counts searches that met the armed slow threshold.
func (w *World) NavSlowSearches() uint64 { return w.navSlowSearches.Load() }

// M7-03/M7-04 NPC load / combat counters.
//
// LiveNpcs is the number of LIVING NPC entities (dead bodies awaiting
// cleanup/respawn are excluded; see NpcCorpses/RegisteredNpcs).
func (w *World) LiveNpcsEngaged() uint64   { return w.npcEngaged.Load() }
func (w *World) RegisteredNpcs() uint64    { return w.npcRegistered.Load() }
func (w *World) NpcCorpses() uint64        { return w.npcCorpses.Load() }
func (w *World) NpcStepTicks() uint64      { return w.npcStepTicks.Load() }
func (w *World) NpcCorpseTicks() uint64    { return w.npcCorpseTicks.Load() }
func (w *World) NpcAliveAnyTicks() uint64  { return w.npcAliveAny.Load() }
func (w *World) NpcCombatTicks() uint64    { return w.npcCombatTicks.Load() }
func (w *World) NpcDeaths() uint64         { return w.npcDeaths.Load() }
func (w *World) PlayerDeaths() uint64      { return w.playerDeaths.Load() }
func (w *World) NpcRespawns() uint64       { return w.npcRespawns.Load() }
func (w *World) PlayerRespawns() uint64    { return w.playerRespawns.Load() }
func (w *World) NpcReinforcements() uint64 { return w.npcReinforcements.Load() }
func (w *World) NpcTargetLost() uint64     { return w.npcTargetLost.Load() }

// NpcAliveHistogramBuckets is the number of live-NPC count buckets: index
// 0..15 hold exact counts and index 16 is "16 or more".
const NpcAliveHistogramBuckets = 17

// NpcAliveHistogram returns a copy of the cumulative per-Step distribution
// of living NPC counts (index = alive count, last bucket = 16+). The sum is
// NpcStepTicks.
func (w *World) NpcAliveHistogram() [NpcAliveHistogramBuckets]uint64 {
	var out [NpcAliveHistogramBuckets]uint64
	for i := range w.npcAliveHist {
		out[i] = w.npcAliveHist[i].Load()
	}
	return out
}

// SetTickDiagnostics enables bounded per-tick diagnostics (nil disables).
func (w *World) SetTickDiagnostics(d *TickDiagnostics) { w.diag = d }

// NpcDebugState is one NPC's brain state published for the acceptance
// harness (M6-3B; /debug/npcs, opt-in): the server-side proof of which
// guard chased which target and in what order the states changed.
type NpcDebugState struct {
	NetID      uint16     `json:"net_id"`
	Name       string     `json:"name"`
	State      uint8      `json:"state"`
	TargetID   uint16     `json:"target_id"`
	RouteIndex int        `json:"route_index"`
	StuckCount int        `json:"stuck_count"`
	PathLen    int        `json:"path_len"`
	Pos        [3]float64 `json:"pos"`
	Dead       bool       `json:"dead"`
}

// NpcDebugSnapshot is the immutable per-tick debug view (net id order,
// world fields copied; never a live reference to the world).
type NpcDebugSnapshot struct {
	Tick        uint32          `json:"tick"`
	NPCs        []NpcDebugState `json:"npcs"`
	Teleports   uint64          `json:"teleports"`
	PatrolStuck uint64          `json:"patrol_stuck"`
	NavSearches uint64          `json:"nav_searches"`
	NavFailures uint64          `json:"nav_failures"`
	NavReplans  uint64          `json:"nav_replans"`
	NavStalls   uint64          `json:"nav_stalls"`
}

// NpcDebugSnapshot builds the immutable NPC debug view of this tick.
func (w *World) NpcDebugSnapshot(tick uint32) *NpcDebugSnapshot {
	snap := &NpcDebugSnapshot{Tick: tick,
		Teleports:   w.npcTeleports.Load(),
		PatrolStuck: w.patrolStuck.Load(),
		NavSearches: w.navSearches.Load(),
		NavFailures: w.navFailures.Load(),
		NavReplans:  w.navReplans.Load(),
		NavStalls:   w.navStalls.Load(),
	}
	for _, id := range w.order {
		e := w.entities[id]
		if e.Type != EntityNpc || e.Npc == nil {
			continue
		}
		snap.NPCs = append(snap.NPCs, NpcDebugState{
			NetID: e.NetID, Name: e.Name, State: uint8(e.Npc.State),
			TargetID: e.Npc.targetID, RouteIndex: e.Npc.routeIndex,
			StuckCount: e.Npc.stuckCount, PathLen: len(e.Npc.path),
			Pos:  [3]float64{e.Char.Pos.X, e.Char.Pos.Y, e.Char.Pos.Z},
			Dead: e.Dead,
		})
	}
	return snap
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

// SpawnPlayer adds a player body at pos facing yaw with the VERIFIED realm
// side the caller resolved from the ticket (M6-2A §1): join order has no
// say — the same character is side-stable across zones, restarts and entry
// order. Simulation tests pass their faction explicitly as a fixture.
func (w *World) SpawnPlayer(name string, side int, pos Vec3, yaw float64, spawnTick uint32) *Entity {
	id := w.NextNetID
	w.NextNetID++
	e := &Entity{
		NetID: id, Type: EntityPlayer, Name: name, SpawnTick: spawnTick,
		Side:   side,
		Char:   CharState{Pos: pos, Yaw: yaw, Grounded: pos.Y <= 0},
		Combat: NewCombatState(),
		Stats:  DefaultCombatStats(),
		Health: 100, MaxHealth: 100,
		SpawnPos: pos, SpawnYaw: yaw,
		LastRealInputTick: int64(spawnTick),
	}
	w.add(e)
	w.emitSpawn(e)
	return e
}

// SpawnDummy adds an immortal training dummy (still mode, neutral side).
// SpawnNpc adds a hostile NPC driven by an NpcBrain (M5: aggro/attack/leash
// domain). The spawn position doubles as the leash post.
func (w *World) SpawnNpc(name string, def NpcDefinition, pos Vec3, yaw float64, spawnTick uint32) *Entity {
	seed := int64(0)
	return w.spawnNpcInternal(name, def, pos, yaw, spawnTick, SideNeutral, seed)
}

// spawnNpcInternal builds an NPC body with an explicit side before its SPAWN
// is queued and an optional explicit RNG seed (0 = the identity seed).
func (w *World) spawnNpcInternal(name string, def NpcDefinition, pos Vec3, yaw float64,
	spawnTick uint32, side int, seed int64) *Entity {
	id := w.NextNetID
	w.NextNetID++
	e := &Entity{
		NetID: id, Type: EntityNpc, Name: name, SpawnTick: spawnTick,
		Side:   side,
		Char:   CharState{Pos: pos, Yaw: yaw, Grounded: true},
		Combat: NewCombatState(),
		Stats:  DefaultCombatStats(),
		Health: def.MaxHealth, MaxHealth: def.MaxHealth,
		SpawnPos: pos, SpawnYaw: yaw,
	}
	if def.Weapon != nil {
		e.Combat.SetWeapon(def.Weapon)
	} else if wdef := NpcWeapon(def.WeaponID); wdef != nil {
		e.Combat.SetWeapon(wdef)
	}
	if seed == 0 {
		e.Npc = newNpcBrain(def, id, spawnTick)
	} else {
		e.Npc = newNpcBrainSeeded(def, id, spawnTick, seed)
	}
	e.Npc.restYaw = yaw
	e.Npc.stuckRef = pos
	w.add(e)
	w.emitSpawn(e)
	return e
}

// requestReinforcements is NpcSpawnerSystem._spawn_reinforcements: it spawns
// up to count adds of definition defID ("hollow" -> HollowGuard) around the
// caller, minus the adds of its fortress that are still alive (never more
// than count alive at once), on the caller's side, yawed outward and already
// alerted with the caller's target. Returns how many it created.
func (w *World) requestReinforcements(caller *Entity, defID string, count int, tick uint32) int {
	if caller == nil || count <= 0 || defID != "hollow" {
		return 0
	}
	def := HollowGuard()
	if w.extras == nil {
		w.extras = make(map[string][]uint16)
	}
	fortID := ""
	if site := w.siteOfDefender(caller.NetID); site != nil {
		fortID = site.ID
	}
	wanted := count - w.aliveExtras(fortID)
	created := 0
	for index := 0; index < wanted; index++ {
		angle := 2*math.Pi*float64(index)/float64(count) + 0.5
		pos := caller.Char.Pos.Add(Vec3{X: math.Cos(angle) * ReinforcementRadius, Z: math.Sin(angle) * ReinforcementRadius})
		seed := int64(ReinforcementSeedBase + w.reinforcementTotal*ReinforcementSeedStep)
		e := w.spawnNpcInternal("Hollow Guard", def, pos, angle+math.Pi, tick, caller.Side, seed)
		w.extras[fortID] = append(w.extras[fortID], e.NetID)
		w.reinforcementTotal++
		w.npcReinforcements.Add(1)
		created++
		// The spawner alerts the add with the caller's target (if still valid).
		e.Npc.receiveAlert(caller.Npc.targetID, tick, e, w)
	}
	return created
}

// aliveExtras counts the living reinforcement adds of a fortress.
func (w *World) aliveExtras(fortID string) int {
	total := 0
	for _, id := range w.extras[fortID] {
		if e := w.entities[id]; e != nil && !e.Dead {
			total++
		}
	}
	return total
}

// retireExtras withdraws every reinforcement add of a fortress (living and
// corpses) when the defenders are retired, the owner changes or the fort
// resets.
func (w *World) retireExtras(fortID string) {
	for _, id := range w.extras[fortID] {
		if w.entities[id] != nil {
			w.RemoveEntity(id, protocol.DespawnKick)
		}
	}
	delete(w.extras, fortID)
}

// removeExtraRef drops a removed body from the reinforcement registry.
func (w *World) removeExtraRef(netID uint16) {
	for fortID, ids := range w.extras {
		for i, id := range ids {
			if id == netID {
				w.extras[fortID] = append(ids[:i], ids[i+1:]...)
				break
			}
		}
	}
}

func (w *World) SpawnDummy(pos Vec3, yaw float64, spawnTick uint32) *Entity {
	id := w.NextNetID
	w.NextNetID++
	e := &Entity{
		NetID: id, Type: EntityDummy, Name: "training_dummy", SpawnTick: spawnTick,
		Char:   CharState{Pos: pos, Yaw: yaw, Grounded: true},
		Combat: NewCombatState(),
		Stats:  DefaultCombatStats(),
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
	// The removed body's arrows leave the air with DESPAWN 5
	// (combat_director.remove -> projectile_system.forget_owner); the
	// effects it applied to others are removed and its own cleared.
	w.removeProjectilesByOwner(netID, w.Tick)
	if removed := w.entities[netID]; removed != nil {
		w.ClearStatuses(removed)
	}
	w.forgetStatusAuthor(netID)
	delete(w.entities, netID)
	delete(w.history, netID)
	delete(w.contributions, netID) // the life's ledger dies with the body
	w.removeExtraRef(netID)
	// A leaver/zone-switch body cannot receive a late consumable effect:
	// drop its pending confirmations (the next zone's snapshot reconciles
	// the authoritative item count).
	w.dropPendingConsumesFor(netID)
	// A removed body neither holds attack tokens nor keeps claims against
	// it (a leaver/retired NPC must not leave stale entries in the table).
	w.releaseNpcTokens(netID)
	delete(w.npcTokens, netID)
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

// spawnBody builds the SPAWN of an entity with its ORIGINAL spawn tick, so a
// re-announcement deduplicates on the receiver (equal spawn tick = repeat).
func spawnBody(e *Entity) EventBody {
	return EventBody{
		Kind: protocol.EventSpawn, Target: e.NetID, Name: e.Name,
		Tick: e.SpawnTick,
		X:    e.Char.Pos.X, Y: e.Char.Pos.Y, Z: e.Char.Pos.Z,
		Yaw: e.Char.Yaw, MaxHealth: uint16(e.MaxHealth),
		Realm: uint8(e.Side),
	}
}

// emitSpawn queues the SPAWN for broadcast (see spawnBody).
func (w *World) emitSpawn(e *Entity) {
	w.pending = append(w.pending, spawnBody(e))
}

// RosterSpawns returns the SPAWN bodies for every body and structure that
// already exists, excluding exclude — the joiner's own SPAWN stays on the
// broadcast path (SpawnPlayer) so old sessions learn about the newcomer
// exactly once. Pure: nothing is queued. The actor delivers the result to
// the joining session ONLY (zone.JoinEvents): broadcasting this roster on
// every join re-sent the whole world to everyone, each copy on the
// retransmit rotation until individually acked (M6-1C §1.3 — Eldmark
// 55-client join wave: 286452 control-queue drops, tick p50 50ms).
func (w *World) RosterSpawns(exclude uint16) []EventBody {
	var out []EventBody
	for _, e := range w.Entities() {
		if e.NetID == exclude {
			continue
		}
		out = append(out, spawnBody(e))
	}
	for _, site := range w.fortOrder {
		out = append(out, fortSpawnBody(site))
	}
	return out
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
	diag := w.diag
	if diag != nil {
		diag.BeginWorld(tick, uint64(len(inputs)), w.navSearches.Load(), w.navFailures.Load(),
			w.navStalls.Load(), w.navSearchNanos.Load())
	}

	// 0. NPC brains think and push their synthetic inputs (upstream step 0:
	// run_npc_brains pushes into the NPC input queue).
	w.stepNpcInputs(tick, inputs)
	if diag != nil {
		diag.WorldPhase(DiagPhaseNpcInputs)
	}

	// 1. Movement + action machine, ascending net id (deterministic order).
	for _, id := range w.order {
		e := w.entities[id]
		if w.InputDebug && e.Type == EntityPlayer {
			w.debugPlayerInput(tick, id, e, inputs)
		}
		if e.Dead {
			continue
		}
		in, has := inputs[id]
		if !has {
			in = Input{Tick: tick}
		}
		// Presence (fortress.md1.2): only a real input refreshes the clock;
		// the server-side substitute carries the substituted bit.
		if in.Buttons&btnSubstituted == 0 {
			e.LastRealInputTick = int64(tick)
		}
		var pre *consumePreState
		if w.onConsumeSink != nil && e.Combat.Action == ActionAbility && e.Combat.Ability != nil &&
			e.Combat.Ability.ConsumableIndex >= 0 &&
			int(tick-e.Combat.ActionTick) == e.Combat.Ability.CastTicks {
			p := consumePreState{
				slot: e.Combat.Ability.ConsumableIndex, stamina: e.Combat.Stamina,
				exhausted: e.Combat.Exhausted, ready: e.Combat.ConsumableReadyTick,
				charges: e.Combat.chargesOf(e.Combat.Ability.ConsumableIndex),
			}
			pre = &p
		}
		action := e.Combat.Step(in, e.Char.Grounded, tick, e.Char.PrevButtons)
		if pre != nil {
			// Defer the stamina restore/effect until Nakama confirms the
			// consumed item; the local charge/cooldown stay reserved.
			e.Combat.Stamina = pre.stamina
			e.Combat.Exhausted = pre.exhausted
			w.consumePre[id] = *pre
		}
		if (e.Combat.Action == ActionLight || e.Combat.Action == ActionHeavy) && e.Combat.ActionTick == tick {
			w.attacksStarted.Add(1)
		}
		// One shared simulation path for players and NPCs: the realm feeds
		// the gate rule, the refreshed gate state feeds the collision
		// query (M6-1B phase C — nobody walks the flat-model world).
		e.Char.Realm = e.Side
		e.Char.Simulate(in, action, w.Arena)
		e.LastPitch = in.Pitch
	}

	if diag != nil {
		diag.WorldPhase(DiagPhaseMovement)
	}
	// 2. Record post-move history for rewind.
	for _, id := range w.order {
		e := w.entities[id]
		w.history[id].record(tick, e.Char.Pos, e.Char.Yaw)
	}
	if diag != nil {
		diag.WorldPhase(DiagPhaseHistory)
	}

	// 2b. Ability commits and projectile shots (step 3 of the original
	// director): self statuses/heals and the shots of attacks/abilities
	// with a projectile on their commit tick. Origin/velocity are quantized
	// and copied with the author.
	w.processAbilityCommits(tick)
	w.fireProjectiles(tick, inputs)
	if diag != nil {
		diag.WorldPhase(DiagPhaseAbilityFire)
	}

	// 3. Combat: resolve active-window hits with lag compensation (melee
	// attacks and melee abilities such as shield_bash/shield_rush).
	w.resolveHits(tick)
	if diag != nil {
		diag.WorldPhase(DiagPhaseResolveHits)
	}

	// 3b. Projectile flight and first impacts (original steps 4-5).
	w.stepProjectiles(tick)
	if diag != nil {
		diag.WorldPhase(DiagPhaseProjectiles)
	}

	// 3c. Status effects step 6: exact pulses (DoT/HoT) then expiry.
	w.StepStatuses(tick)
	if diag != nil {
		diag.WorldPhase(DiagPhaseStatuses)
	}

	// 4. Deaths, respawns and dummy self-heal.
	w.stepLifecycle(tick)
	if diag != nil {
		diag.WorldPhase(DiagPhaseLifecycle)
	}

	// 4b. Fortress step (docs/fortress.md1.7): presence, advance, effects.
	w.stepFortresses(tick)
	if diag != nil {
		diag.WorldPhase(DiagPhaseFortresses)
	}
	if w.fortressPersistence != nil {
		w.fortressPersistence.Step(tick)
	}
	if diag != nil {
		diag.WorldPhase(DiagPhasePersist)
	}

	// Refresh the shared gate state from the fortress result, so the next
	// movement step sees this tick's breakage/ownership (deterministic:
	// written once per step, after the fortress step). An arena without a
	// fort site keeps an externally supplied GateState (test geometry).
	if len(w.fortOrder) > 0 {
		w.Arena.GateState = w.gateBlocker()
	}
	w.publishLiveStats()
	if diag != nil {
		diag.EndWorld(tick, len(w.entities), int(w.liveNpcs.Load()), int(w.liveProjectiles.Load()),
			int(w.liveStatusEffects.Load()), w.navSearches.Load(), w.navFailures.Load(),
			w.navStalls.Load(), w.navSearchNanos.Load())
	}
}

// debugPlayerInput prints the input/combat state Combat.Step is about to
// consume for one player (M6-1A §4.2 trace): the client input tick and its
// buttons (primary=0x0008, substituted bit visible in the mask), the
// grounded/dead gates and the action machine's prev/link state — enough to
// tell "no edge arrived" from "arrived but the machine refused it". Only
// ticks with buttons or an active action print, so the volume stays at
// swing scale.
func (w *World) debugPlayerInput(tick uint32, id uint16, e *Entity, inputs map[uint16]Input) {
	in, has := inputs[id]
	if !has {
		return
	}
	if in.Buttons == 0 && e.Combat.Action == ActionNone {
		return
	}
	fmt.Printf("[IN] srv=%d ent=%d inTick=%d btn=0x%04x move=(%d,%d) has=%v dead=%v grnd=%v prev=0x%04x act=%d atkT=%d link=%v\n",
		tick, id, in.Tick, in.Buttons, in.MoveX, in.MoveY, has,
		e.Dead, e.Char.Grounded, e.Char.PrevButtons,
		int(e.Combat.Action), e.Combat.ActionTick, e.Combat.PendingLink)
}

// resolveHits ports the active-window hit test of CombatResolver (M6-3C
// §C): LIGHT and HEAVY attacks share the rewind budget, the sector shape and
// the melee line of sight; the defense (parry/block) and the damage formula
// are applied in applyHitAt. Structures (gates) are tested after the bodies.
func (w *World) resolveHits(tick uint32) {
	for _, id := range w.order {
		attacker := w.entities[id]
		if attacker.Dead {
			continue
		}
		atk := attacker.Combat.ActiveAttackAt(tick)
		if atk == nil {
			atk = attacker.Combat.ActiveAbilityHitAt(tick)
		}
		if atk == nil {
			continue
		}
		// Bow attacks (and any projectile-only source) settle through the
		// projectile flight, not through the melee sector.
		if atk.ProjectileID != 0 && atk.Shape.RangeM <= 0 {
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
			w.hitsRejected.Add(1)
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
			tPos, tYaw := w.stateAt(tid, viewTick)
			if !SectorHitsCapsule(attPos, attYaw, atk.Shape, tPos) {
				continue
			}
			// hit_shapes.has_line_of_sight: static geometry and the closed
			// gate cut melee hits (wall occlusion; cross-floor already fails
			// the shape's height window).
			if !w.meleeLineOfSight(attPos, tPos) {
				continue
			}
			// Dodge invulnerability (Outcome.INVULNERABLE): the hit does
			// nothing and the attack stays alive (not marked as hit) so a
			// later active tick after the i-frames can still land.
			if target.Combat.InvulnerableAt(tick) {
				continue
			}
			attacker.Combat.HitTargets[tid] = true
			w.applyHitAt(attacker, target, atk, tick, attPos, tPos, tYaw)
		}
		// The gate is a static target (no rewind, no crits, no defense);
		// the swing already spent its window on the bodies above.
		w.tryHitGate(attacker, atk, tick, attPos, attYaw)
	}
}

// meleeLineOfSight is HitShapes.has_line_of_sight: the ray goes from the
// attacker's feet + 1.4 m to the victim's feet + 0.9 m and only static
// geometry and the closed gate stop it.
func (w *World) meleeLineOfSight(fromFeet, toFeet Vec3) bool {
	if w.Arena.Geometry == nil {
		return true
	}
	return !w.Arena.Geometry.SegmentBlocked(
		fromFeet.Add(Vec3{0, MeleeSightFromHeight, 0}),
		toFeet.Add(Vec3{0, MeleeSightToHeight, 0}), w.gateBlocker())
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

// applyHit is the direct hit entry (unit tests and scripted damage): the
// current positions and yaw are the hit samples.
func (w *World) applyHit(attacker, target *Entity, atk *AttackDef, tick uint32) {
	w.applyHitAt(attacker, target, atk, tick, attacker.Char.Pos, target.Char.Pos, target.Char.Yaw)
}

// applyHitAt resolves one hit with the original defense precedence
// (combat_resolver._defense / combat_director._apply_impact, M6-3C §C):
// immune return → unblockable → parry (block window, frontal cone) → block
// (frontal cone, physical only) → damage formula (charge, backstab crit,
// mitigation, block stamina, guard break) → controls (stagger + knockback,
// stun on guard break) → death.
// hitOptions carries the projectile-specific overrides of applyHitCore
// (M6-4 §F): the charge and damage scale copied at launch, no parry for
// arrows and no backstab critical (the original arrow hit is never critical).
type hitOptions struct {
	projectile    bool
	charge        int
	damageScale   float64
	noParry       bool
	forceCritical bool
	critical      bool
	// wallBlock is the shield_wall box stopping an arrow: mitigation 1.0
	// and the rules' ability block stamina cost (0.6 per damage).
	wallBlock bool
}

func (w *World) applyHitAt(attacker, target *Entity, atk *AttackDef, tick uint32,
	attackerPos, targetPos Vec3, targetYaw float64) {
	w.applyHitCore(attacker, target, atk, tick, attackerPos, targetPos, targetYaw, hitOptions{})
}

func (w *World) applyHitCore(attacker, target *Entity, atk *AttackDef, tick uint32,
	attackerPos, targetPos Vec3, targetYaw float64, opts hitOptions) {
	// Dodge invulnerability: no effect (direct callers; resolveHits skips
	// before marking the target).
	if target.Combat.InvulnerableAt(tick) {
		return
	}
	// slice: an NPC on its way home after the leash is immune (upstream
	// protected_until = tick + 3600 set when RETURN begins).
	if target.Npc != nil && target.Npc.State == NpcReturn {
		return
	}
	// faction_rules.gd: no friendly fire, the Hollow versus everyone, two
	// realms only because this zone is RvR.
	if !CanDamage(attacker.Side, target.Side) {
		return
	}
	charge := 0
	if opts.projectile {
		charge = opts.charge
	} else if attacker.Combat.Action == ActionHeavy && attacker.Combat.Attack == atk {
		charge = attacker.Combat.ChargeTicks
	}
	weapon := target.Combat.weapon()
	blocked := opts.wallBlock
	wideBlock := false
	if !opts.wallBlock && weapon != nil && !atk.Unblockable {
		blockingChannel := target.Combat.IsBlockingChannel(tick)
		cone := weapon.BlockAngleDeg
		if blockingChannel {
			cone = CombatAbilityBlockAngleDeg
		}
		inFront := InFront(targetPos, targetYaw, attackerPos, cone)
		// Parry: only the real block edge inside the window, from the front
		// (never for arrows: original projectile defense has no parry).
		if !opts.noParry && target.Combat.Action == ActionBlock &&
			target.Combat.ParryWindowAt(tick) && inFront {
			if !attacker.Dead {
				attacker.Combat.ImposeStagger(tick, tick+uint32(CombatParryStaggerTicks), Vec3{})
			}
			w.emit(EventBody{
				Tick: tick, Kind: protocol.EventHit,
				Attacker: attacker.NetID, Target: target.NetID,
				Amount: 0, DamageType: atk.DamageType, HitFlags: HitFlagParried,
				AttackID: uint32(atk.ID),
			})
			return
		}
		// Block: the shield only stops physical damage, within its cone; the
		// shield_wall channel uses the wide 180-degree ability cone.
		if (target.Combat.Action == ActionBlock || blockingChannel) && inFront &&
			IsPhysicalDamage(atk.DamageType) {
			blocked = true
			wideBlock = blockingChannel
		}
	}
	// Backstab critical (DamageFormula.is_backstab): an impact or blocked hit
	// from behind the victim's facing (more than backstab_angle_deg from its
	// body yaw) multiplies by crit_multiplier (M6-4 §D). Projectile hits
	// force their own critical value (false: arrows do not backstab).
	critical := opts.critical
	if !opts.forceCritical {
		critical = IsBackstab(attackerPos, targetPos, targetYaw, CombatBackstabAngleDeg)
	}
	mitigation, staminaPerDamage := 0.0, 0.0
	if blocked {
		if opts.wallBlock {
			mitigation = 1.0
			staminaPerDamage = CombatAbilityBlockStaminaPerDamage
		} else if weapon != nil {
			mitigation = weapon.BlockMitigation
			staminaPerDamage = weapon.BlockStaminaPerDamage
			if wideBlock {
				staminaPerDamage = CombatAbilityBlockStaminaPerDamage
			}
		}
	}
	armor := ArmorClassOf(atk.DamageType, target.Stats.PhysicalArmor, target.Stats.ElementalArmor)
	armorRef := CombatArmorReference
	if IsElementalDamage(atk.DamageType) {
		armorRef = CombatArmorReferenceElemental
	}
	resistance := 0
	if int(atk.DamageType) < len(target.Stats.Resistances) {
		resistance = target.Stats.Resistances[atk.DamageType]
	}
	damageScale := opts.damageScale
	if opts.projectile {
		// Projectiles copied the shooter's status damage scale at launch;
		// the victim's damage-taken statuses still apply at impact.
		if damageScale <= 0 {
			damageScale = 1.0
		}
		damageScale *= w.statusDamageTakenScale(target)
	} else {
		if damageScale <= 0 {
			damageScale = attacker.Stats.DamageScale
		}
		if damageScale <= 0 {
			damageScale = 1.0
		}
		damageScale *= w.statusDamageScale(attacker) * w.statusDamageTakenScale(target)
	}
	result := ComputeDamageFull(DamageInput{
		BaseDamage: atk.BaseDamage, ChargeTicks: charge, ChargeMinTicks: atk.ChargeMinTicks,
		ChargeMaxTicks: atk.ChargeMaxTicks, ChargeDamageScale: atk.ChargeDamageScale,
		Critical: critical, Blocked: blocked, BlockMitigation: mitigation,
		BlockStaminaPerDamage: staminaPerDamage, DefenderStamina: target.Combat.Stamina,
		Armor: armor, ArmorRef: armorRef, Resistance: resistance, DamageScale: damageScale,
		MitigationPenalty: w.statusMitigationPenalty(target),
	})
	w.hitsResolved.Add(1)
	target.LastDamagedTick = tick

	// Combatant.take_damage: the immortal dummy keeps 1 HP; everybody else
	// takes the hit (the slice keeps the M5 raw subtraction, so overkill can
	// leave Health negative). The applied amount (event, ledger, contribution)
	// is capped by the health the target had.
	floor := 0
	if target.Type == EntityDummy {
		floor = 1
	}
	healthBefore := target.Health
	applied := healthBefore - floor
	if applied < 0 {
		applied = 0
	}
	if applied > result.Damage {
		applied = result.Damage
	}
	target.Health -= result.Damage
	if target.Type == EntityDummy && target.Health < floor {
		target.Health = floor
	}
	lethal := target.Type != EntityDummy && target.Health <= 0 && !target.Dead

	flags := uint8(0)
	if critical {
		flags |= HitFlagCritical
	}
	controlsApplied := false
	if blocked {
		flags |= HitFlagBlocked
		if result.StaminaCost > 0 {
			target.Combat.drainStamina(result.StaminaCost, tick)
			controlsApplied = true
		}
		if result.GuardBreak {
			flags |= HitFlagGuardBreak
			if !lethal {
				target.Combat.ImposeStun(tick, tick+uint32(CombatGuardBreakStunTicks))
				controlsApplied = true
			}
		}
	} else if !lethal {
		// _apply_hit_controls: stagger, stun and radial push away from the
		// attacker; UNSTOPPABLE ignores staggers/knockbacks.
		unstoppable := w.statusUnstoppable(target)
		if atk.StaggerTicks > 0 && !target.Combat.HyperArmorAt(tick) && !unstoppable {
			knock := Vec3{}
			dx, dz := targetPos.X-attackerPos.X, targetPos.Z-attackerPos.Z
			if d := math.Hypot(dx, dz); d > 0.0001 && atk.KnockbackSpeed > 0 {
				knock = Vec3{X: dx / d * atk.KnockbackSpeed, Z: dz / d * atk.KnockbackSpeed}
			}
			target.Combat.ImposeStagger(tick, tick+uint32(atk.StaggerTicks), knock)
			controlsApplied = true
		}
		if atk.StunTicks > 0 && !unstoppable {
			target.Combat.ImposeStun(tick, tick+uint32(atk.StunTicks))
			controlsApplied = true
		}
	}
	if lethal {
		flags |= HitFlagLethal
	} else if !blocked && !controlsApplied && applied > 0 && target.Combat.ImposeInterrupt(tick) {
		// An impact with damage cuts drinking / an interruptible cast
		// (CombatDirector._interrupt), before its commit.
		flags |= HitFlagInterrupted
	}
	// The dummy announces the full formula damage (the DPS meter counts it in
	// full); everybody else the applied damage.
	amount := applied
	if target.Type == EntityDummy {
		amount = result.Damage
	}

	if target.DamageFrom == nil {
		target.DamageFrom = make(map[uint16]uint32)
	}
	target.DamageFrom[attacker.NetID] += uint32(applied)
	if target.Npc != nil {
		target.Npc.NoteDamage(attacker.NetID, uint32(applied),
			horizontalDist(target.Char.Pos, attacker.Char.Pos))
		// Contribution ledger (M6-2C.1b, npcs.md §4.4): every point of
		// damage against this NPC life, attributed by CharRef (players
		// without a CharRef — tests, fakes — are unattributable and are
		// skipped by the ledger).
		w.recordContributionDamage(tick, target.NetID, attacker.CharRef, uint32(applied))
	}
	w.emit(EventBody{
		Tick: tick, Kind: protocol.EventHit,
		Attacker: attacker.NetID, Target: target.NetID,
		Amount: uint16(amount), DamageType: atk.DamageType, HitFlags: flags,
		AttackID: uint32(atk.ID),
	})
	// A hit on a registered defender marks the fort under attack
	// (fortress_controller._on_defender_hit).
	w.noteDefenderHit(target, attacker, tick)

	// Status on hit (impact only, not on a block, and only for a surviving
	// target) and lifesteal from the damage actually applied.
	if !lethal && !blocked && atk.OnHitStatusID != 0 {
		apps := atk.OnHitStatusApplications
		if apps < 1 {
			apps = 1
		}
		w.ApplyStatus(target, atk.OnHitStatusID, attacker.NetID, tick, 0, apps, 0)
	}
	if !lethal {
		w.stealLife(attacker, applied, tick)
	}

	if lethal {
		target.Dead = true
		target.DeathTick = tick
		respawnDelay := RespawnDelayTicks
		if target.Npc != nil {
			// Spawner respawn: respawn_base_s * 60 from the definition.
			respawnDelay = target.Npc.Def.RespawnTicks
		}
		target.RespawnTick = tick + uint32(respawnDelay)
		target.Combat.ImposeDeath(tick)
		w.ClearStatuses(target)
		if target.Npc != nil {
			// M6-3C §C: a dead NPC drops its navigation path, its attack plan
			// and its tokens; OnRespawn creates a fresh life.
			target.Npc.onDeath(tick, w)
		}
		w.deaths.Add(1)
		if target.Type == EntityNpc {
			w.npcDeaths.Add(1)
		} else if target.Type == EntityPlayer {
			w.playerDeaths.Add(1)
		}
		w.emit(EventBody{Tick: tick, Kind: protocol.EventDeath, Target: target.NetID, Killer: attacker.NetID})
		w.emit(EventBody{Tick: tick, Kind: protocol.EventKill, Target: target.NetID, Killer: attacker.NetID})
		// The registered captain's death opens the circle
		// (fortress_controller._on_death).
		w.noteDefenderDeath(target, attacker, tick)
		// Combat reward (M5-3): a player killing an NPC settles through
		// the Nakama hook; never on the tick's critical path (the sink
		// only enqueues).
		if w.onNPCKill != nil && target.Npc != nil && attacker.Type == EntityPlayer {
			w.onNPCKill(attacker, target, tick)
		}
	}
}

// SetFortressPersistence attaches the fortress persistence coordinator
// (called after stepFortresses every tick; nil disables saving).
func (w *World) SetFortressPersistence(p *FortressPersistence) { w.fortressPersistence = p }

// SetNPCKillSink installs the combat reward callback (main package wires
// the Nakama settler; nil disables settlement).
func (w *World) SetNPCKillSink(fn func(killer, victim *Entity, tick uint32)) {
	w.onNPCKill = fn
}

// SetFortCaptureSink installs the capture callback with the in-circle
// capturers of the new owner (main package maps it to quest progress).
func (w *World) SetFortCaptureSink(fn func(fortID string, capturerIDs []uint16, tick uint32)) {
	w.onFortCapture = fn
}

// --- contribution ledger (M6-2C.1b, npcs.md §4.4) -----------------------------

// npcContribution is one NPC net id's CURRENT life: the generation bumps
// on respawn and the ledger is dropped with it, so the same net id after
// a respawn starts empty.
type npcContribution struct {
	gen uint64
	led *ContributionLedger
}

// contributionLedger returns (creating on first use) the ledger of the
// NPC's current life in this zone instance.
func (w *World) contributionLedger(netID uint16) *ContributionLedger {
	if w.contributions == nil {
		w.contributions = make(map[uint16]*npcContribution)
	}
	nc := w.contributions[netID]
	if nc == nil {
		nc = &npcContribution{}
		w.contributions[netID] = nc
	}
	if nc.led == nil {
		nc.led = NewContributionLedger(NpcLifeID{
			Zone: w.InstanceID, NetID: netID, Generation: nc.gen,
		})
	}
	return nc.led
}

// recordContributionDamage files one damage record against the NPC life.
// An empty CharRef is unattributable and is skipped (the ledger's rule).
func (w *World) recordContributionDamage(tick uint32, npc uint16, by string, amount uint32) {
	if by == "" || amount == 0 {
		return
	}
	w.contributionLedger(npc).RecordDamage(uint64(tick), by, uint64(amount))
}

// clearContribution erases the current life's contribution — the leash
// rule (npcs.md §4.4: an NPC that returns by the leash leaves no farmable
// half-fight behind).
func (w *World) clearContribution(npc uint16) {
	if nc := w.contributions[npc]; nc != nil && nc.led != nil {
		nc.led.Reset()
	}
}

// respawnContribution opens a NEW life for the same net id: the old
// ledger (and its window, last-action map and life generation) is gone.
func (w *World) respawnContribution(npc uint16) {
	if nc := w.contributions[npc]; nc != nil {
		nc.gen++
		nc.led = nil
	}
}

// CreditRequest bundles the caller-supplied inputs of NPCKillCredit: the
// reward amounts (looked up by the caller in reward.ForVictim — the game
// package does not import the reward table), the read-only party
// snapshots at kill time, the identities that never pay a persistent
// reward (progression.md §6.2) and the player levels the zone slice does
// not track yet.
type CreditRequest struct {
	BaseXP   int
	BaseGold int
	// Parties are the party rosters at kill time (arrival order does not
	// matter); a roster only extends credit when it contains a direct
	// contributor.
	Parties [][]string
	// Excluded marks GM/fake/test identities that never pay.
	Excluded map[string]bool
	// Levels maps CharRef → player level; missing = unknown = neutral.
	Levels map[string]int
}

// NPCKillCredit evaluates the reward eligibility of a dead NPC at the
// kill tick: the frozen CreditResult of npcs.md §4.4 (contribution
// threshold per rank, party extension within100 m /60 s / same instance).
// It is a pure computation over state this World already owns plus the
// caller's snapshots — it grants nothing, and the existing single-killer
// onNPCKill settlement stays the only paymaster (M6-2C.2 replaces it
// with per-recipient intents keyed by this result).
func (w *World) NPCKillCredit(victim *Entity, tick uint32, req CreditRequest) (CreditResult, bool) {
	if victim == nil || victim.Npc == nil || !victim.Dead {
		return CreditResult{}, false
	}
	nc := w.contributions[victim.NetID]
	life := NpcLifeID{Zone: w.InstanceID, NetID: victim.NetID}
	if nc != nil {
		life.Generation = nc.gen
	}
	kill := KillFacts{
		Life:      life,
		Pos:       victim.Char.Pos,
		NpcLevel:  victim.Npc.Def.Level,
		Rank:      victim.Npc.Def.Rank,
		MaxHealth: victim.MaxHealth,
		Tick:      uint64(tick),
		BaseXP:    req.BaseXP,
		BaseGold:  req.BaseGold,
	}
	participants := make([]ParticipantState, 0, len(w.order))
	for _, id := range w.order {
		e := w.entities[id]
		if e.Type != EntityPlayer {
			continue
		}
		participants = append(participants, ParticipantState{
			CharRef:  e.CharRef,
			Zone:     w.InstanceID,
			Alive:    !e.Dead,
			InWorld:  true, // present in this world by construction
			Pos:      e.Char.Pos,
			Level:    req.Levels[e.CharRef],
			Excluded: req.Excluded[e.CharRef],
		})
	}
	var led *ContributionLedger
	if nc != nil && nc.led != nil {
		led = nc.led
	} else {
		// Nobody ever touched this life: an empty ledger still yields a
		// valid (empty) frozen result rather than a special case.
		led = NewContributionLedger(life)
	}
	return led.Evaluate(kill, participants, req.Parties), true
}

func (w *World) stepLifecycle(tick uint32) {
	var expired []uint16
	for _, id := range w.order {
		e := w.entities[id]
		switch e.Type {
		case EntityDummy:
			if e.Health < e.MaxHealth && tick-e.LastDamagedTick >= DummyHealTicks {
				e.Health = e.MaxHealth
			}
		case EntityPlayer, EntityNpc:
			if !e.Dead {
				continue
			}
			if tick >= e.RespawnTick {
				// Same-body respawn (the short spawner clocks of the slice:
				// respawn_base <= CORPSE_TICKS, and the players' 5 s).
				w.respawnBody(e, id, tick)
				continue
			}
			// Corpse clock (M6-3C §E): an NPC body that did not respawn
			// within CORPSE_TICKS is removed now, independent of its later
			// spawner respawn clock.
			if e.Type == EntityNpc && e.DeathTick != 0 && tick-e.DeathTick >= NpcCorpseTicks {
				expired = append(expired, id)
			}
		}
	}
	for _, id := range expired {
		e := w.entities[id]
		if e == nil {
			continue
		}
		if e.Npc != nil && e.Npc.Def.RespawnTicks < math.MaxInt32 {
			// A finite spawner clock beyond the corpse window: the
			// replacement is a fresh body when the clock is due.
			w.pendingSpawns = append(w.pendingSpawns, pendingSpawn{
				at: e.RespawnTick, name: e.Name, def: e.Npc.Def,
				pos: e.SpawnPos, yaw: e.SpawnYaw, side: e.Side,
			})
		}
		w.RemoveEntity(id, protocol.DespawnLeave)
	}
	// Spawner respawns whose clock came due after the corpse was removed.
	if len(w.pendingSpawns) > 0 {
		kept := w.pendingSpawns[:0]
		for _, p := range w.pendingSpawns {
			if tick >= p.at {
				w.spawnNpcInternal(p.name, p.def, p.pos, p.yaw, tick, p.side, 0)
				continue
			}
			kept = append(kept, p)
		}
		w.pendingSpawns = kept
	}
}

// respawnBody revives a dead body at its spawn point: full health, rest
// combat state, fresh NPC brain life (OnRespawn) and a new contribution
// generation.
func (w *World) respawnBody(e *Entity, id uint16, tick uint32) {
	e.Dead = false
	e.Health = e.MaxHealth
	e.Char.Pos = e.SpawnPos
	e.Char.Vel = Vec3{}
	e.Char.Yaw = e.SpawnYaw
	e.Char.Grounded = true
	e.Char.PrevButtons = 0
	e.Char.CoyoteTicks = 0
	e.Char.JumpBufferTicks = 0
	w.ClearStatuses(e)
	e.Combat.Reset()
	e.LastDamagedTick = 0
	e.DeathTick = 0
	e.DamageFrom = nil
	// Respawn points (fortress.md section 5): with the fortress slice active
	// a player respawns at a valid fort marker of their realm or at their
	// camp; otherwise at the join spawn.
	if e.Type == EntityPlayer && len(w.fortOrder) > 0 {
		if p, ok := RespawnPointFor(e.Side, w.respawnTable, w.fortStates(), int64(tick)); ok {
			e.Char.Pos = p.Pos
			e.Char.Yaw = p.Yaw
			e.SpawnPos = p.Pos
			e.SpawnYaw = p.Yaw
		}
	}
	if e.Npc != nil {
		e.Npc.OnRespawn(tick, e.SpawnYaw)
		// Same net id after a respawn is a NEW life (M6-2C.1b): the old
		// contribution ledger must never bleed into the next fight.
		w.respawnContribution(id)
	}
	w.respawns.Add(1)
	if e.Type == EntityNpc {
		w.npcRespawns.Add(1)
	} else if e.Type == EntityPlayer {
		w.playerRespawns.Add(1)
	}
	w.emit(EventBody{Tick: tick, Kind: protocol.EventRespawn, Target: id})
}

// npcToken is one live attack claim (attack_tokens.gd).
type npcToken struct {
	npc  uint16
	tick uint32
}

// stepNpcInputs runs the AI of every living NPC and writes its synthetic input
// for this tick (upstream: brains think on a staggered cadence and their plan
// is pushed as one PlayerInput per tick).
func (w *World) stepNpcInputs(tick uint32, inputs map[uint16]Input) {
	for _, id := range w.order {
		e := w.entities[id]
		if e.Type != EntityNpc || e.Npc == nil || e.Dead {
			continue
		}
		e.Npc.Update(tick, e, w)
		inputs[id] = e.Npc.InputForTick(tick, e)
	}
}

// playersAlive returns the living players (the only NPC targets).
func (w *World) playersAlive() []*Entity {
	out := make([]*Entity, 0, 8)
	for _, id := range w.order {
		e := w.entities[id]
		if e.Type == EntityPlayer && !e.Dead {
			out = append(out, e)
		}
	}
	return out
}

// alertNpcGroup wakes nearby resting/patrolling NPCs of the same group (the
// slice's group key is the definition family: the fort's Hollow or the
// garrison's realm defenders, M6-3C §D) when one engages. With a valid enemy
// target it is the original receive_alert (ALERT with the target known, lose
// radius at least SHOUT_RADIUS); without one (scripted tests) it keeps the
// slice's target-less wake-up.
func (w *World) alertNpcGroup(from uint16, targetID uint16, pos Vec3, radius float64, tick uint32) {
	fromEntity := w.entities[from]
	family := ""
	if fromEntity != nil && fromEntity.Npc != nil {
		family = fromEntity.Npc.Def.Family
	}
	for _, id := range w.order {
		if id == from {
			continue
		}
		e := w.entities[id]
		// hfsm receive_alert: only a RESTING or PATROLLING companion wakes;
		// a woken NPC stops moving until its first alert thought.
		if e.Type != EntityNpc || e.Npc == nil || e.Dead ||
			(e.Npc.State != NpcRest && e.Npc.State != NpcPatrol) {
			continue
		}
		if family != "" && e.Npc.Def.Family != family {
			continue
		}
		if horizontalDist(pos, e.Char.Pos) > radius {
			continue
		}
		if targetID != 0 && e.Npc.receiveAlert(targetID, tick, e, w) {
			continue
		}
		e.Npc.State = NpcAlert
		e.Npc.planMoveX, e.Npc.planMoveY = 0, 0
		e.Npc.pressButtons = 0
		e.Npc.pressUntil = 0
		e.Npc.wantsMove = false
		e.Npc.reactionUntil = tick + uint32(e.Npc.randRange(
			e.Npc.Def.ReactionMinTicks, e.Npc.Def.ReactionMaxTicks))
	}
}

// tryClaimNpcToken claims one of the NpcMaxTokensPerTarget slots for npc on
// target; expired claims (TTL NpcTokenTTLTicks) never count.
func (w *World) tryClaimNpcToken(target, npc uint16, tick uint32) bool {
	alive := make([]npcToken, 0, len(w.npcTokens[target])+1)
	held := false
	for _, h := range w.npcTokens[target] {
		if tick-h.tick < NpcTokenTTLTicks {
			if h.npc == npc {
				// attack_tokens.try_claim: already held -> renewed, true.
				held = true
				alive = append(alive, npcToken{npc: npc, tick: tick})
				continue
			}
			alive = append(alive, h)
		}
	}
	if held {
		w.npcTokens[target] = alive
		return true
	}
	if len(alive) >= NpcMaxTokensPerTarget {
		w.npcTokens[target] = alive
		return false
	}
	alive = append(alive, npcToken{npc: npc, tick: tick})
	w.npcTokens[target] = alive
	return true
}

// renewNpcToken refreshes the claim while the NPC keeps attacking.
func (w *World) renewNpcToken(target, npc uint16, tick uint32) {
	for i, h := range w.npcTokens[target] {
		if h.npc == npc {
			w.npcTokens[target][i].tick = tick
			return
		}
	}
}

// releaseNpcTokens drops every claim held by npc (death, leash, unbind).
func (w *World) releaseNpcTokens(npc uint16) {
	for target, holders := range w.npcTokens {
		kept := make([]npcToken, 0, len(holders))
		for _, h := range holders {
			if h.npc != npc {
				kept = append(kept, h)
			}
		}
		if len(kept) == 0 {
			delete(w.npcTokens, target)
		} else {
			w.npcTokens[target] = kept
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

// EntFlagGrounded is Eldmark's bit2 on the shared record flags byte.
// TickFire defines only bit0 dead / bit1 player; the remaining bits of the
// game-declared schema are ours (ARCHITECTURE: the adapter declares its
// schema). The client maps bit2 to its FLAG_GROUNDED so remote bodies play
// real jump/land/fall instead of a hardcoded standing state (M6-1C §2).
const EntFlagGrounded uint8 = 1 << 2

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
		if e.Char.Grounded {
			flags |= EntFlagGrounded
		}
		health := e.Health
		if health < 0 {
			health = 0
		}
		// The remote action byte is the original ActionMachine.action_byte
		// (action | phase<<4 | combo step<<6): the Godot remote animation
		// layer consumes it directly (M6-3C §C).
		action := e.Combat.ActionByteAt(w.Tick)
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
	// The fortress rides the snapshot as a STRUCTURE record (the original
	// replicates it through OBJECT_STATE; the frozen Go protocol folds it
	// into the snapshot — architecture/FORTRESS_MIGRATION.md section 2).
	for _, site := range w.fortOrder {
		out = append(out, site.record(int64(w.Tick)))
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

// gateBlocker projects the first fort's gate state onto the shared
// collision query. vado_gris has a single fort; mapping per-gate boxes to
// their fort is future work for multi-fort maps.
func (w *World) gateBlocker() *GateBlocker {
	if len(w.fortOrder) == 0 {
		return nil
	}
	st := w.fortOrder[0].State
	if st == nil {
		return nil
	}
	return &GateBlocker{Owner: st.Owner, Broken: st.GateHealth <= 0}
}

// lineOfSight reports whether two characters see each other across the
// static geometry (eye height applied here). No geometry (test arenas) =>
// always true. This is the NPC perception half of the shared collision
// query (M6-1B): the bandit no longer chases targets through the keep.
func (w *World) lineOfSight(from, to Vec3) bool {
	if w.Arena.Geometry == nil {
		return true
	}
	return !w.Arena.Geometry.SegmentBlocked(
		from.Add(Vec3{0, 1.5, 0}), to.Add(Vec3{0, 1.5, 0}), w.Arena.GateState)
}

package game

import (
	"sort"
	"sync"
	"sync/atomic"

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
	// presenceHook fires on every READY (join) and LEAVE with the
	// character's global ref — the background reporter uses it to push an
	// immediate presence update (never in the tick's critical path: the
	// hook must be non-blocking, M6-2B §5.1).
	presenceHook func(charRef string, joined bool)
	// chatSnapshot is rebuilt at the end of every Step (single writer)
	// and read lock-free by the /chat_peers handler and the presence
	// reporter — the ONLY way the chat side touches world state
	// (CHAT_MIGRATION §5.3: no concurrent map access, no IO in Step).
	chatSnapshot atomic.Pointer[ChatSnapshot]
	// sampleSeq is the per-process SAMPLE sequence stamped into every
	// /party_status response (M6-2C-03 §2.3): two samples inside the
	// same second are ordered by it; a restarted process gets a new
	// instance generation and starts a fresh sequence space.
	sampleSeq atomic.Uint64
	// npcDebug publishes the NPC brain states every tick for the
	// acceptance harness (/debug/npcs, opt-in; M6-3B).
	npcDebug     atomic.Bool
	npcDebugSnap atomic.Pointer[NpcDebugSnapshot]
	// tickTiming measures Step() with the high-resolution monotonic clock
	// (M6-3B.1): tickfire's time.Now tick metric reports most sub-
	// millisecond ticks as zero samples on Windows hosts whose time.Now
	// has ~0.5 ms granularity.
	tickTiming tickTiming
	// M7-03 bounded tick diagnostics (nil = disabled, production path unchanged).
	diag *TickDiagnostics
	// Combat snapshot integration (M6-4 §E): Join notifies the background
	// fetcher (non-blocking), the fetched snapshots queue here and Step
	// applies them to the matching player before advancing the world.
	// No HTTP or waiting ever happens on the tick goroutine.
	snapshotHook  func(CombatSnapshotTarget)
	snapshotMu    sync.Mutex
	snapshotQueue []pendingCombatSnapshot
	// targets is the lock-free online player list the periodic refresh
	// reads from its own goroutine (rebuilt in publishChatSnapshot, the
	// adapter's only writer of world-derived views).
	rosterTargets atomic.Pointer[[]CombatSnapshotTarget]
	// Consumable confirmations queued by the consume worker and applied in
	// Step (same thread-safety pattern as the combat snapshots).
	consumeMu    sync.Mutex
	consumeQueue []consumeConfirmation
}

type consumeConfirmation struct {
	eventID   string
	accepted  bool
	duplicate bool
	revision  int64
}

// CombatSnapshotTarget is one online player the fetcher may refresh.
type CombatSnapshotTarget struct {
	NetID       uint16
	UserID      string
	CharacterID string
	CharRef     string
}

type pendingCombatSnapshot struct {
	netID uint16
	snap  CombatSnapshot
}

// maxPendingSnapshots bounds the queue; a slow tick consumer drops the
// oldest pending snapshot (the next refresh re-sends it).
const maxPendingSnapshots = 128

// SetCombatSnapshotHook registers the non-blocking join notification (nil
// disables fetching).
func (a *Adapter) SetCombatSnapshotHook(h func(CombatSnapshotTarget)) {
	a.snapshotHook = h
}

// QueueCombatSnapshot enqueues a fetched snapshot from the fetcher worker;
// safe to call from any goroutine, never blocks.
func (a *Adapter) QueueCombatSnapshot(netID uint16, snap CombatSnapshot) {
	a.snapshotMu.Lock()
	if len(a.snapshotQueue) >= maxPendingSnapshots {
		a.snapshotQueue = append(a.snapshotQueue[1:], pendingCombatSnapshot{netID: netID, snap: snap})
	} else {
		a.snapshotQueue = append(a.snapshotQueue, pendingCombatSnapshot{netID: netID, snap: snap})
	}
	a.snapshotMu.Unlock()
}

func (a *Adapter) applyPendingCombatSnapshots() {
	a.snapshotMu.Lock()
	if len(a.snapshotQueue) == 0 {
		a.snapshotMu.Unlock()
		return
	}
	pending := a.snapshotQueue
	a.snapshotQueue = nil
	a.snapshotMu.Unlock()
	for _, p := range pending {
		a.world.ApplyCombatSnapshot(p.netID, p.snap)
	}
}

// QueueConsumeResult enqueues a Nakama consumption answer for the next Step;
// safe to call from the consumer worker, never blocks.
func (a *Adapter) QueueConsumeResult(eventID string, accepted, duplicate bool) {
	a.QueueConsumeResultRevision(eventID, accepted, duplicate, 0)
}

// QueueConsumeResultRevision also carries Nakama's committed Revision so an
// older in-flight snapshot cannot roll back the consumed counts.
func (a *Adapter) QueueConsumeResultRevision(eventID string, accepted, duplicate bool, revision int64) {
	a.consumeMu.Lock()
	if len(a.consumeQueue) < maxPendingSnapshots {
		a.consumeQueue = append(a.consumeQueue, consumeConfirmation{eventID, accepted, duplicate, revision})
	}
	a.consumeMu.Unlock()
}

func (a *Adapter) applyPendingConsumeResults(tick uint32) {
	a.consumeMu.Lock()
	if len(a.consumeQueue) == 0 {
		a.consumeMu.Unlock()
		return
	}
	q := a.consumeQueue
	a.consumeQueue = nil
	a.consumeMu.Unlock()
	for _, c := range q {
		a.world.ConfirmConsumeWithRevision(c.eventID, c.accepted, c.duplicate, c.revision, tick)
	}
}

// CombatSnapshotTargets returns the immutable online target list for the
// background refresh (never nil after the first publish).
func (a *Adapter) CombatSnapshotTargets() []CombatSnapshotTarget {
	if p := a.rosterTargets.Load(); p != nil {
		return *p
	}
	return nil
}

// ChatPlayer is one in-world player in the published snapshot.
type ChatPlayer struct {
	CharRef string
	Side    int
	Pos     Vec3
	// HealthQ/Dead feed the party status samples (M6-2C-NIGHT-02 M);
	// both are computed when the snapshot is published.
	HealthQ int
	Dead    bool
}

// ChatSnapshot is the immutable per-tick view the chat side queries.
type ChatSnapshot struct {
	Tick    uint32
	Players []ChatPlayer
}

// SetPresenceHook registers the READY/LEAVE notifier (nil disables).
func (a *Adapter) SetPresenceHook(h func(charRef string, joined bool)) {
	a.presenceHook = h
}

// ChatSnapshot returns the latest published snapshot (never nil after
// the first Step; empty before it).
func (a *Adapter) ChatSnapshot() *ChatSnapshot {
	return a.chatSnapshot.Load()
}

// CharRefs lists the in-world players of the latest snapshot (sorted,
// for the presence roster).
func (a *Adapter) CharRefs() []string {
	snap := a.chatSnapshot.Load()
	if snap == nil {
		return nil
	}
	out := make([]string, 0, len(snap.Players))
	for _, p := range snap.Players {
		out = append(out, p.CharRef)
	}
	return out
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
	// The GLOBAL ref (M6-2B): the verifier's session key. Presence and
	// chat routing publish this one; settlement keeps CharacterID.
	e.CharRef = who.CharacterID
	// Publish BEFORE the presence hook: the READY notification's roster
	// must already contain this character, or a fast chat_bind races
	// ahead of the first periodic beat and sees nobody in the world.
	a.publishChatSnapshot(tick)
	if a.presenceHook != nil {
		a.presenceHook(e.CharRef, true)
	}
	if a.snapshotHook != nil {
		a.snapshotHook(CombatSnapshotTarget{
			NetID: e.NetID, UserID: e.UserID, CharacterID: e.CharacterID, CharRef: e.CharRef,
		})
	}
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

// Leave despawns an entity and reports the departure (the presence
// record for THIS zone is dropped by the reporter's next roster; a late
// report from an old zone can only ever remove its own zone's records —
// CHAT_MIGRATION §5.1).
func (a *Adapter) Leave(entity zone.EntityID, reason uint8) {
	charRef := ""
	if e := a.world.Entity(uint16(entity)); e != nil {
		charRef = e.CharRef
	}
	a.world.RemoveEntity(uint16(entity), reason)
	// Same ordering as Join: the snapshot no longer holds the leaver
	// before the LEAVE notification goes out.
	a.publishChatSnapshot(0)
	if charRef != "" && a.presenceHook != nil {
		a.presenceHook(charRef, false)
	}
}

// Step converts wire inputs into simulation inputs, refreshes the rewind
// parameters the combat resolver reads and advances the world one tick.
func (a *Adapter) Step(tick uint32, inputs map[zone.EntityID]protocol.Input, rewind map[zone.EntityID]zone.RewindParams) {
	start := monotonicNanos()
	if a.diag != nil {
		a.diag.BeginAdapterStep(tick, start)
	}
	a.applyPendingCombatSnapshots()
	a.applyPendingConsumeResults(tick)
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
	a.publishChatSnapshot(tick)
	if a.npcDebug.Load() {
		a.npcDebugSnap.Store(a.world.NpcDebugSnapshot(tick))
	}
	end := monotonicNanos()
	a.tickTiming.observe(end - start)
	if a.diag != nil {
		a.diag.EndAdapterStep(tick, start, end)
	}
}

// TickTiming returns the adapter Step wall-time statistics (high-resolution
// clock): valid sample count, zero-clock samples, mean, p50/p95/p99, max.
func (a *Adapter) TickTiming() TickTiming { return a.tickTiming.snapshot() }

// ResetTickTiming clears the high-resolution tick ring/counters and sizes it
// for a measurement window (acceptance-only window reset).
func (a *Adapter) ResetTickTiming(n int) { a.tickTiming.resetWindow(n) }

// SetTickDiagnostics enables bounded per-tick diagnostics (nil disables).
func (a *Adapter) SetTickDiagnostics(d *TickDiagnostics) { a.diag = d }

// SetNpcDebug enables publishing the NPC debug snapshot every tick.
func (a *Adapter) SetNpcDebug(on bool) { a.npcDebug.Store(on) }

// NpcDebug returns the latest published NPC debug snapshot (nil before the
// first tick or while disabled).
func (a *Adapter) NpcDebug() *NpcDebugSnapshot { return a.npcDebugSnap.Load() }

// ChatRecipients is the pure routing filter over a published snapshot:
// same realm always, channel0 (say) additionally within reach meters in
// 3D (inclusive boundary — exactly30.0 counts), channel1 (zone) the
// whole instance; the sender is excluded (chat_send echoes it). Extracted
// from the HTTP handler so the boundary has fixed-coordinate unit tests
// (M6-2B §3:29.9 in,30.0 in,30.1 out, plus height differences).
func ChatRecipients(snap *ChatSnapshot, senderRef string, channel int, reach float64) []string {
	if snap == nil {
		return nil
	}
	var sender *ChatPlayer
	for i := range snap.Players {
		if snap.Players[i].CharRef == senderRef {
			sender = &snap.Players[i]
			break
		}
	}
	if sender == nil {
		return nil
	}
	out := make([]string, 0, len(snap.Players))
	for _, p := range snap.Players {
		if p.CharRef == senderRef || p.Side != sender.Side {
			continue
		}
		if channel == 0 {
			dx := p.Pos.X - sender.Pos.X
			dy := p.Pos.Y - sender.Pos.Y
			dz := p.Pos.Z - sender.Pos.Z
			if dx*dx+dy*dy+dz*dz > reach*reach {
				continue
			}
		}
		out = append(out, p.CharRef)
	}
	return out
}

// publishChatSnapshot rebuilds the immutable chat view at the end of the
// tick (players only — CharRef is set for players alone). The slice is
// fresh every time; readers never observe a half-updated snapshot.
func (a *Adapter) publishChatSnapshot(tick uint32) {
	players := make([]ChatPlayer, 0, len(a.world.entities))
	for _, e := range a.world.entities {
		if e.CharRef == "" {
			continue
		}
		players = append(players, ChatPlayer{
			CharRef: e.CharRef, Side: e.Side, Pos: e.Char.Pos,
			HealthQ: QuantizeHealth(e.Health, e.MaxHealth), Dead: e.Dead,
		})
	}
	// deterministic order: the published snapshot is a golden-vector
	// source (M6-2C-NIGHT-02 M)
	sort.Slice(players, func(i, j int) bool { return players[i].CharRef < players[j].CharRef })
	a.chatSnapshot.Store(&ChatSnapshot{Tick: tick, Players: players})
	targets := make([]CombatSnapshotTarget, 0, len(a.world.entities))
	for _, e := range a.world.entities {
		if e.Type != EntityPlayer || e.UserID == "" || e.CharacterID == "" {
			continue
		}
		targets = append(targets, CombatSnapshotTarget{
			NetID: e.NetID, UserID: e.UserID, CharacterID: e.CharacterID, CharRef: e.CharRef,
		})
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].NetID < targets[j].NetID })
	a.rosterTargets.Store(&targets)
}

// DrainEvents returns world events in wire form (Seq left for the actor).
func (a *Adapter) DrainEvents() []protocol.Event {
	start := monotonicNanos()
	bodies := a.world.DrainEvents()
	var out []protocol.Event
	if len(bodies) > 0 {
		out = make([]protocol.Event, 0, len(bodies))
		for _, b := range bodies {
			out = append(out, eventFromBody(b))
		}
	}
	if a.diag != nil {
		a.diag.ObserveDrain(start, monotonicNanos(), len(out))
		a.diag.ObserveDrainedEvents(out)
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
		MaxHealth: b.MaxHealth, Reason: b.Reason, Realm: b.Realm,
	}
}

// OwnState is the recipient's authoritative snapshot state.
func (a *Adapter) OwnState(entity zone.EntityID, tick uint32) (protocol.OwnState, bool) {
	start := monotonicNanos()
	e := a.world.Entity(uint16(entity))
	var out protocol.OwnState
	ok := false
	if e != nil {
		out = a.world.BuildOwnState(e, tick)
		ok = true
	}
	if a.diag != nil {
		a.diag.ObserveOwnState(tick, start, monotonicNanos())
	}
	return out, ok
}

// EntityRecords lists the other entities the recipient can see.
func (a *Adapter) EntityRecords(entity zone.EntityID) []protocol.EntityRecord {
	start := monotonicNanos()
	out := a.world.EntityRecords(uint16(entity))
	if a.diag != nil {
		a.diag.ObserveEntityRecords(start, monotonicNanos(), len(out))
	}
	return out
}

// World exposes the underlying simulation (tests and metrics use it).
func (a *Adapter) World() *World { return a.world }

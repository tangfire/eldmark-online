package game

// M7-03 §C: bounded per-tick diagnostics for latency spikes. Disabled by
// default (World.diag == nil keeps the production path unchanged). Enabled
// only by the explicit -tick-diag acceptance flag; cmd/go-zone wraps the
// zone.Game calls and transport sends to attribute the same tick's work:
// Adapter.Step (with World.Step phases), DrainEvents, snapshot OwnState/
// EntityRecords, transport sends, unexplained gaps (GC/scheduler/encoding)
// and the live entity/NPC/projectile/client counts. Slow records are kept in
// a bounded ring (no per-tick logging) and exposed on /debug/tick-diag.

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/tangfire/tickfire/protocol"
)

// MonoNanos exposes the high-resolution monotonic clock (QPC on Windows) to
// the cmd/go-zone diagnostics wrappers.
func MonoNanos() int64 { return monotonicNanos() }

const (
	DiagPhaseNpcInputs = iota
	DiagPhaseMovement
	DiagPhaseHistory
	DiagPhaseAbilityFire
	DiagPhaseResolveHits
	DiagPhaseProjectiles
	DiagPhaseStatuses
	DiagPhaseLifecycle
	DiagPhaseFortresses
	DiagPhasePersist
	DiagPhaseFinalize
	DiagPhaseCount
)

var tickDiagPhaseOrder = []string{
	"npc_inputs", "movement", "history", "ability_fire", "resolve_hits",
	"projectiles", "statuses", "lifecycle", "fortresses", "persist", "finalize",
}

// TickDiagPhases is the World.Step phase breakdown of one tick (ns).
type TickDiagPhases struct {
	NpcInputsNs   int64 `json:"npc_inputs_ns"`
	MovementNs    int64 `json:"movement_ns"`
	HistoryNs     int64 `json:"history_ns"`
	AbilityFireNs int64 `json:"ability_fire_ns"`
	ResolveHitsNs int64 `json:"resolve_hits_ns"`
	ProjectilesNs int64 `json:"projectiles_ns"`
	StatusesNs    int64 `json:"statuses_ns"`
	LifecycleNs   int64 `json:"lifecycle_ns"`
	FortressesNs  int64 `json:"fortresses_ns"`
	PersistNs     int64 `json:"persist_ns"`
	FinalizeNs    int64 `json:"finalize_ns"`
}

func (p *TickDiagPhases) add(phase int, ns int64) {
	if ns < 0 {
		ns = 0
	}
	switch phase {
	case DiagPhaseNpcInputs:
		p.NpcInputsNs += ns
	case DiagPhaseMovement:
		p.MovementNs += ns
	case DiagPhaseHistory:
		p.HistoryNs += ns
	case DiagPhaseAbilityFire:
		p.AbilityFireNs += ns
	case DiagPhaseResolveHits:
		p.ResolveHitsNs += ns
	case DiagPhaseProjectiles:
		p.ProjectilesNs += ns
	case DiagPhaseStatuses:
		p.StatusesNs += ns
	case DiagPhaseLifecycle:
		p.LifecycleNs += ns
	case DiagPhaseFortresses:
		p.FortressesNs += ns
	case DiagPhasePersist:
		p.PersistNs += ns
	case DiagPhaseFinalize:
		p.FinalizeNs += ns
	}
}

func (p TickDiagPhases) sum() int64 {
	return p.NpcInputsNs + p.MovementNs + p.HistoryNs + p.AbilityFireNs +
		p.ResolveHitsNs + p.ProjectilesNs + p.StatusesNs + p.LifecycleNs +
		p.FortressesNs + p.PersistNs + p.FinalizeNs
}

// TickDiagRecord is one tick's correlated timeline (all durations ns).
type TickDiagRecord struct {
	Tick                uint32         `json:"tick"`
	AdapterStartMonoNs  int64          `json:"adapter_start_mono_ns"`
	AdapterEndMonoNs    int64          `json:"adapter_end_mono_ns"`
	FirstObservedMonoNs int64          `json:"first_observed_mono_ns"`
	LastObservedEndNs   int64          `json:"last_observed_end_mono_ns"`
	ActivitySpanNs      int64          `json:"activity_span_ns"`
	AdapterStepNs       int64          `json:"adapter_step_ns"`
	WorldNs             int64          `json:"world_ns"`
	WorldPhases         TickDiagPhases `json:"world_phases_ns"`
	UnattributedWorldNs int64          `json:"unattributed_world_ns"`
	DrainEventsNs       int64          `json:"drain_events_ns"`
	DrainCalls          int            `json:"drain_calls"`
	Events              int            `json:"events_drained"`
	OwnStateNs          int64          `json:"own_state_ns"`
	OwnStateMaxNs       int64          `json:"own_state_max_ns"`
	OwnStateCalls       int            `json:"own_state_calls"`
	EntityRecordsNs     int64          `json:"entity_records_ns"`
	EntityRecordsMaxNs  int64          `json:"entity_records_max_ns"`
	EntityRecordsCalls  int            `json:"entity_records_calls"`
	EntityRecordsRows   int            `json:"entity_records_rows"`
	SnapshotPrepNs      int64          `json:"snapshot_prep_ns"`
	SendNs              int64          `json:"send_ns"`
	SendMaxNs           int64          `json:"send_max_ns"`
	SendCalls           int            `json:"send_calls"`
	SendBytes           int            `json:"send_bytes"`
	MaxGapNs            int64          `json:"max_unobserved_gap_ns"`
	Inputs              int            `json:"inputs"`
	Entities            int            `json:"entities"`
	Npcs                int            `json:"npcs"`
	Projectiles         int            `json:"projectiles"`
	StatusEffects       int            `json:"status_effects"`
	Clients             int            `json:"clients"`
	NavSearchesDelta    int64          `json:"nav_searches_delta"`
	NavFailuresDelta    int64          `json:"nav_failures_delta"`
	NavStallsDelta      int64          `json:"nav_stalls_delta"`
	NavSearchNsDelta    int64          `json:"nav_search_ns_delta"`
	GCs                 uint32         `json:"gc_cycles"`
	GCPauseTotalNs      uint64         `json:"gc_pause_total_ns"`
	Goroutines          int            `json:"goroutines"`
	HeapAlloc           uint64         `json:"heap_alloc_bytes"`
	Slow                bool           `json:"slow"`

	// M7-04 wire-level breakdown for the same tick.
	SendCallsByType       map[string]int `json:"send_calls_by_type,omitempty"`
	SendBytesByType       map[string]int `json:"send_bytes_by_type,omitempty"`
	DrainedEventKinds     map[string]int `json:"drained_event_kinds,omitempty"`
	EventFirstByKind      map[string]int `json:"event_first_by_kind,omitempty"`
	EventRetransmitByKind map[string]int `json:"event_retransmit_by_kind,omitempty"`
	EventFirstSends       int            `json:"event_first_sends"`
	EventRetransmitSends  int            `json:"event_retransmit_sends"`
	EventFirstBytes       int            `json:"event_first_bytes"`
	EventRetransmitBytes  int            `json:"event_retransmit_bytes"`
	EventRecipients       int            `json:"event_recipients"`
	IncomingByType        map[string]int `json:"incoming_by_type,omitempty"`
	AckArrivals           int            `json:"ack_arrivals"`
	EventBatchSends       int            `json:"event_batch_sends"`
	EventBatchEvents      int            `json:"event_batch_events"`
	AckBatchArrivals      int            `json:"ack_batch_arrivals"`
	AckItems              int            `json:"ack_items"`
}

// TickDiagWireSummary is the cumulative wire/event accounting over the whole
// diagnostics run (or a start/end snapshot delta for a measured window).
type TickDiagWireSummary struct {
	SendCallsByType           map[string]uint64 `json:"send_calls_by_type"`
	SendBytesByType           map[string]uint64 `json:"send_bytes_by_type"`
	DrainedByKind             map[string]uint64 `json:"drained_by_kind"`
	EventFirstSends           uint64            `json:"event_first_sends"`
	EventRetransmitSends      uint64            `json:"event_retransmit_sends"`
	EventFirstBytes           uint64            `json:"event_first_bytes"`
	EventRetransmitBytes      uint64            `json:"event_retransmit_bytes"`
	EventFirstByKind          map[string]uint64 `json:"event_first_by_kind"`
	EventRetransmitByKind     map[string]uint64 `json:"event_retransmit_by_kind"`
	IncomingByType            map[string]uint64 `json:"incoming_by_type"`
	AckArrivals               uint64            `json:"ack_arrivals"`
	EventBatchDatagrams       uint64            `json:"event_batch_datagrams"`
	EventBatchEvents          uint64            `json:"event_batch_events"`
	AckBatchArrivals          uint64            `json:"ack_batch_arrivals"`
	AckItems                  uint64            `json:"ack_items"`
	MaxSendCallsPerTick       int               `json:"max_send_calls_per_tick"`
	MaxSendBytesPerTick       int               `json:"max_send_bytes_per_tick"`
	MaxEventRecipients        int               `json:"max_event_recipients"`
	MaxEventFirstPerTick      int               `json:"max_event_first_per_tick"`
	MaxEventRetransmitPerTick int               `json:"max_event_retransmit_per_tick"`
	MaxEventsDrainedPerTick   int               `json:"max_events_drained_per_tick"`
}

type diagEventKey struct {
	session uint64
	seq     uint32
}

func diagMsgTypeName(t uint8) string {
	switch t {
	case protocol.MsgAuth:
		return "auth"
	case protocol.MsgWelcome:
		return "welcome"
	case protocol.MsgReject:
		return "reject"
	case protocol.MsgInputBatch:
		return "input_batch"
	case protocol.MsgSnapshot:
		return "snapshot"
	case protocol.MsgEvent:
		return "event"
	case protocol.MsgEventAck:
		return "event_ack"
	case protocol.MsgEventBatch:
		return "event_batch"
	case protocol.MsgEventAckBatch:
		return "event_ack_batch"
	case protocol.MsgSnapshotPart:
		return "snapshot_part"
	case protocol.MsgReady:
		return "ready"
	case protocol.MsgLeave:
		return "leave"
	case protocol.MsgPing:
		return "ping"
	case protocol.MsgPong:
		return "pong"
	}
	return fmt.Sprintf("type_%d", t)
}

func diagEventKindName(k uint8) string {
	switch k {
	case protocol.EventHit:
		return "hit"
	case protocol.EventDeath:
		return "death"
	case protocol.EventKill:
		return "kill"
	case protocol.EventRespawn:
		return "respawn"
	case protocol.EventSpawn:
		return "spawn"
	case protocol.EventDespawn:
		return "despawn"
	}
	return fmt.Sprintf("kind_%d", k)
}

// TickDiagSummary is the cumulative summary of the diagnostic run.
type TickDiagSummary struct {
	SlowThresholdNs   int64   `json:"slow_threshold_ns"`
	SlowThresholdMs   float64 `json:"slow_threshold_ms"`
	TotalTicks        uint64  `json:"total_ticks"`
	SlowCount         uint64  `json:"slow_count"`
	MaxActivitySpanNs int64   `json:"max_activity_span_ns"`
	MaxAdapterStepNs  int64   `json:"max_adapter_step_ns"`
	MaxWorldNs        int64   `json:"max_world_ns"`
	MaxSendNs         int64   `json:"max_send_ns"`
	MaxSnapshotNs     int64   `json:"max_snapshot_prep_ns"`
	MaxGapNs          int64   `json:"max_unobserved_gap_ns"`
	MaxWorldPhaseNs   int64   `json:"max_world_phase_ns"`
}

// TickDiagSnapshot is the JSON returned by /debug/tick-diag.
type TickDiagSnapshot struct {
	GeneratedAtMonoNs int64               `json:"generated_at_mono_ns"`
	Summary           TickDiagSummary     `json:"summary"`
	PhaseOrder        []string            `json:"phase_order"`
	Slow              []TickDiagRecord    `json:"slow"`
	Wire              TickDiagWireSummary `json:"wire"`
}

type tickDiagState struct {
	rec             TickDiagRecord
	prevEnd         int64
	worldStart      int64
	worldMark       int64
	navSearches0    uint64
	navFailures0    uint64
	navStalls0      uint64
	navSearchNs0    uint64
	eventRecipients map[uint64]struct{}
}

type TickDiagnostics struct {
	mu         sync.Mutex
	threshold  int64
	maxSlow    int
	active     bool
	state      tickDiagState
	slow       []TickDiagRecord
	summary    TickDiagSummary
	total      uint64
	clients    atomic.Int64
	wire       TickDiagWireSummary
	seenEvents map[diagEventKey]uint32
}

func NewTickDiagnostics(maxSlow int, thresholdNs int64) *TickDiagnostics {
	if maxSlow < 1 {
		maxSlow = 128
	}
	if thresholdNs < 1 {
		thresholdNs = 8_000_000 // 8 ms
	}
	wire := TickDiagWireSummary{
		SendCallsByType:       map[string]uint64{},
		SendBytesByType:       map[string]uint64{},
		DrainedByKind:         map[string]uint64{},
		EventFirstByKind:      map[string]uint64{},
		EventRetransmitByKind: map[string]uint64{},
		IncomingByType:        map[string]uint64{},
	}
	return &TickDiagnostics{
		threshold: thresholdNs, maxSlow: maxSlow,
		slow: make([]TickDiagRecord, 0, maxSlow),
		summary: TickDiagSummary{
			SlowThresholdNs: thresholdNs,
			SlowThresholdMs: float64(thresholdNs) / 1e6,
		},
		wire:       wire,
		seenEvents: make(map[diagEventKey]uint32),
	}
}

func (d *TickDiagnostics) SetActiveClients(n int) {
	if n < 0 {
		n = 0
	}
	d.clients.Store(int64(n))
}

func (d *TickDiagnostics) BeginAdapterStep(tick uint32, start int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active {
		d.finalizeLocked()
	}
	d.active = true
	d.state = tickDiagState{rec: TickDiagRecord{Tick: tick}, eventRecipients: map[uint64]struct{}{}}
	d.state.rec.AdapterStartMonoNs = start
	d.state.rec.FirstObservedMonoNs = start
	d.state.rec.LastObservedEndNs = start
	d.state.prevEnd = start
}

func (d *TickDiagnostics) EndAdapterStep(tick uint32, start, end int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.active || d.state.rec.Tick != tick {
		return
	}
	if dur := end - start; dur > 0 {
		d.state.rec.AdapterStepNs = dur
	}
	d.state.rec.AdapterEndMonoNs = end
	d.touchLocked(start, end)
}

func (d *TickDiagnostics) BeginWorld(tick uint32, inputs, navSearches, navFailures, navStalls, navSearchNanos uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.active || d.state.rec.Tick != tick {
		return
	}
	d.state.rec.Inputs = int(inputs)
	d.state.navSearches0 = navSearches
	d.state.navFailures0 = navFailures
	d.state.navStalls0 = navStalls
	d.state.navSearchNs0 = navSearchNanos
	d.state.worldStart = monotonicNanos()
	d.state.worldMark = d.state.worldStart
}

func (d *TickDiagnostics) WorldPhase(phase int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.active || d.state.worldStart == 0 {
		return
	}
	now := monotonicNanos()
	d.state.rec.WorldPhases.add(phase, now-d.state.worldMark)
	d.state.worldMark = now
}

func (d *TickDiagnostics) EndWorld(tick uint32, entities, npcs, projectiles, statusEffects int,
	navSearches, navFailures, navStalls, navSearchNanos uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.active || d.state.rec.Tick != tick || d.state.worldStart == 0 {
		return
	}
	now := monotonicNanos()
	d.state.rec.WorldPhases.add(DiagPhaseFinalize, now-d.state.worldMark)
	d.state.rec.WorldNs = now - d.state.worldStart
	d.state.rec.UnattributedWorldNs = d.state.rec.WorldNs - d.state.rec.WorldPhases.sum()
	if d.state.rec.UnattributedWorldNs < 0 {
		d.state.rec.UnattributedWorldNs = 0
	}
	d.state.rec.Entities = entities
	d.state.rec.Npcs = npcs
	d.state.rec.Projectiles = projectiles
	d.state.rec.StatusEffects = statusEffects
	d.state.rec.NavSearchesDelta = int64(navSearches - d.state.navSearches0)
	d.state.rec.NavFailuresDelta = int64(navFailures - d.state.navFailures0)
	d.state.rec.NavStallsDelta = int64(navStalls - d.state.navStalls0)
	d.state.rec.NavSearchNsDelta = int64(navSearchNanos - d.state.navSearchNs0)
}

func (d *TickDiagnostics) ObserveDrain(start, end int64, events int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.active {
		return
	}
	if dur := end - start; dur > 0 {
		d.state.rec.DrainEventsNs += dur
	}
	d.state.rec.DrainCalls++
	d.state.rec.Events += events
	d.touchLocked(start, end)
}

func (d *TickDiagnostics) ObserveOwnState(tick uint32, start, end int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.active || d.state.rec.Tick != tick {
		return
	}
	dur := end - start
	if dur < 0 {
		dur = 0
	}
	d.state.rec.OwnStateNs += dur
	d.state.rec.OwnStateCalls++
	if dur > d.state.rec.OwnStateMaxNs {
		d.state.rec.OwnStateMaxNs = dur
	}
	d.touchLocked(start, end)
}

func (d *TickDiagnostics) ObserveEntityRecords(start, end int64, rows int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.active {
		return
	}
	dur := end - start
	if dur < 0 {
		dur = 0
	}
	d.state.rec.EntityRecordsNs += dur
	d.state.rec.EntityRecordsCalls++
	d.state.rec.EntityRecordsRows += rows
	if dur > d.state.rec.EntityRecordsMaxNs {
		d.state.rec.EntityRecordsMaxNs = dur
	}
	d.touchLocked(start, end)
}

// ObserveDrainedEvents records the per-kind counts of events drained from
// the World for this tick (and cumulatively). Payload bodies are sent once per
// in-world session by TickFire; comparing drained kinds with first-send kinds
// detects unexpected duplicate fanout.
func (d *TickDiagnostics) ObserveDrainedEvents(events []protocol.Event) {
	if len(events) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, ev := range events {
		name := diagEventKindName(ev.Kind)
		if d.active {
			if d.state.rec.DrainedEventKinds == nil {
				d.state.rec.DrainedEventKinds = map[string]int{}
			}
			d.state.rec.DrainedEventKinds[name]++
		}
		d.wire.DrainedByKind[name]++
	}
}

// ObserveWireSend records one transport.Send with its wire classification.
// Event first-send vs retransmit is decided by whether (session, event seq)
// was ever sent before: TickFire assigns a fresh sequence to every generated
// event and retransmits reuse it (the UDP header sequence increments on every
// send, so it cannot classify retransmits).
func (d *TickDiagnostics) ObserveWireSend(start, end int64, msgType uint8, session uint64,
	eventKind uint8, eventSeq uint32, bytes int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dur := end - start
	if dur < 0 {
		dur = 0
	}
	typeName := diagMsgTypeName(msgType)
	isEvent := msgType == protocol.MsgEvent && eventKind != 0
	first := false
	kindName := ""
	key := diagEventKey{session: session, seq: eventSeq}
	if isEvent {
		kindName = diagEventKindName(eventKind)
		if _, seen := d.seenEvents[key]; seen {
			first = false
		} else {
			first = true
			tick := uint32(0)
			if d.active {
				tick = d.state.rec.Tick
			}
			d.seenEvents[key] = tick
		}
	}
	if d.active {
		rec := &d.state.rec
		rec.SendNs += dur
		rec.SendCalls++
		rec.SendBytes += bytes
		if dur > rec.SendMaxNs {
			rec.SendMaxNs = dur
		}
		if rec.SendCallsByType == nil {
			rec.SendCallsByType = map[string]int{}
			rec.SendBytesByType = map[string]int{}
		}
		rec.SendCallsByType[typeName]++
		rec.SendBytesByType[typeName] += bytes
		if isEvent {
			if first {
				rec.EventFirstSends++
				rec.EventFirstBytes += bytes
				if rec.EventFirstByKind == nil {
					rec.EventFirstByKind = map[string]int{}
				}
				rec.EventFirstByKind[kindName]++
			} else {
				rec.EventRetransmitSends++
				rec.EventRetransmitBytes += bytes
				if rec.EventRetransmitByKind == nil {
					rec.EventRetransmitByKind = map[string]int{}
				}
				rec.EventRetransmitByKind[kindName]++
			}
			if d.state.eventRecipients != nil {
				d.state.eventRecipients[session] = struct{}{}
			}
		}
		d.touchLocked(start, end)
	}
	// Cumulative wire totals (also cover sends outside an active tick).
	d.wire.SendCallsByType[typeName]++
	d.wire.SendBytesByType[typeName] += uint64(bytes)
	if isEvent {
		if first {
			d.wire.EventFirstSends++
			d.wire.EventFirstBytes += uint64(bytes)
			d.wire.EventFirstByKind[kindName]++
		} else {
			d.wire.EventRetransmitSends++
			d.wire.EventRetransmitBytes += uint64(bytes)
			d.wire.EventRetransmitByKind[kindName]++
		}
	}
}

// ObserveWireBatchSend records one MsgEventBatch datagram and classifies each
// contained event with the same (session,event seq) ever-seen rule as single
// events. Datagram calls/bytes are counted once; event first/retransmit counts
// are per event (semantic equivalence with MsgEvent accounting).
func (d *TickDiagnostics) ObserveWireBatchSend(start, end int64, session uint64,
	events []protocol.Event, bytes int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dur := end - start
	if dur < 0 {
		dur = 0
	}
	typeName := diagMsgTypeName(protocol.MsgEventBatch)
	firstCount, retxCount := 0, 0
	kinds := make([]string, len(events))
	firsts := make([]bool, len(events))
	for i, ev := range events {
		kind := diagEventKindName(ev.Kind)
		kinds[i] = kind
		key := diagEventKey{session: session, seq: ev.Seq}
		if _, seen := d.seenEvents[key]; seen {
			firsts[i] = false
			retxCount++
		} else {
			firsts[i] = true
			firstCount++
			tick := uint32(0)
			if d.active {
				tick = d.state.rec.Tick
			}
			d.seenEvents[key] = tick
		}
	}
	if d.active {
		rec := &d.state.rec
		rec.SendNs += dur
		rec.SendCalls++
		rec.SendBytes += bytes
		if dur > rec.SendMaxNs {
			rec.SendMaxNs = dur
		}
		if rec.SendCallsByType == nil {
			rec.SendCallsByType = map[string]int{}
			rec.SendBytesByType = map[string]int{}
		}
		rec.SendCallsByType[typeName]++
		rec.SendBytesByType[typeName] += bytes
		rec.EventBatchSends++
		rec.EventBatchEvents += len(events)
		firstBytes := 0
		if firstCount+retxCount > 0 {
			firstBytes = bytes * firstCount / (firstCount + retxCount)
		}
		rec.EventFirstBytes += firstBytes
		rec.EventRetransmitBytes += bytes - firstBytes
		for i, ev := range events {
			if firsts[i] {
				rec.EventFirstSends++
				if rec.EventFirstByKind == nil {
					rec.EventFirstByKind = map[string]int{}
				}
				rec.EventFirstByKind[kinds[i]]++
			} else {
				rec.EventRetransmitSends++
				if rec.EventRetransmitByKind == nil {
					rec.EventRetransmitByKind = map[string]int{}
				}
				rec.EventRetransmitByKind[kinds[i]]++
			}
			_ = ev
			if d.state.eventRecipients != nil {
				d.state.eventRecipients[session] = struct{}{}
			}
		}
		d.touchLocked(start, end)
	}
	d.wire.SendCallsByType[typeName]++
	d.wire.SendBytesByType[typeName] += uint64(bytes)
	d.wire.EventBatchDatagrams++
	d.wire.EventBatchEvents += uint64(len(events))
	firstBytes := 0
	if firstCount+retxCount > 0 {
		firstBytes = bytes * firstCount / (firstCount + retxCount)
	}
	d.wire.EventFirstBytes += uint64(firstBytes)
	d.wire.EventRetransmitBytes += uint64(bytes - firstBytes)
	for i := range events {
		if firsts[i] {
			d.wire.EventFirstSends++
			d.wire.EventFirstByKind[kinds[i]]++
		} else {
			d.wire.EventRetransmitSends++
			d.wire.EventRetransmitByKind[kinds[i]]++
		}
	}
}

// ObserveAckItems records the number of explicit seqs carried by one ACK
// datagram (single ACK = 1 item; ACKBatch = len(seqs)).
func (d *TickDiagnostics) ObserveAckItems(n int) {
	if n <= 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.wire.AckItems += uint64(n)
	if d.active {
		d.state.rec.AckItems += n
	}
}

// ObserveIncoming records one client->zone datagram read from the transport
// (ACK arrivals and incoming message types). Attribution to a tick is the
// currently active tick; ACK processing/queueing/dropping inside TickFire is
// not observable from the transport (reported as a classification gap).
func (d *TickDiagnostics) ObserveIncoming(msgType uint8) {
	d.mu.Lock()
	defer d.mu.Unlock()
	name := diagMsgTypeName(msgType)
	d.wire.IncomingByType[name]++
	if msgType == protocol.MsgEventAck {
		d.wire.AckArrivals++
	}
	if msgType == protocol.MsgEventAckBatch {
		d.wire.AckBatchArrivals++
	}
	if d.active {
		rec := &d.state.rec
		if rec.IncomingByType == nil {
			rec.IncomingByType = map[string]int{}
		}
		rec.IncomingByType[name]++
		if msgType == protocol.MsgEventAck {
			rec.AckArrivals++
		}
		if msgType == protocol.MsgEventAckBatch {
			rec.AckBatchArrivals++
		}
	}
}

func (d *TickDiagnostics) ObserveSend(start, end int64, bytes int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.active {
		return
	}
	dur := end - start
	if dur < 0 {
		dur = 0
	}
	d.state.rec.SendNs += dur
	d.state.rec.SendCalls++
	d.state.rec.SendBytes += bytes
	if dur > d.state.rec.SendMaxNs {
		d.state.rec.SendMaxNs = dur
	}
	d.touchLocked(start, end)
}

func (d *TickDiagnostics) touchLocked(start, end int64) {
	if !d.active {
		return
	}
	rec := &d.state.rec
	if start > 0 && (rec.FirstObservedMonoNs == 0 || start < rec.FirstObservedMonoNs) {
		rec.FirstObservedMonoNs = start
	}
	if end > rec.LastObservedEndNs {
		rec.LastObservedEndNs = end
	}
	if d.state.prevEnd > 0 && start > d.state.prevEnd {
		if gap := start - d.state.prevEnd; gap > rec.MaxGapNs {
			rec.MaxGapNs = gap
		}
	}
	if end > d.state.prevEnd {
		d.state.prevEnd = end
	}
}

func (d *TickDiagnostics) finalizeLocked() {
	if !d.active {
		return
	}
	rec := d.state.rec
	if rec.FirstObservedMonoNs > 0 && rec.LastObservedEndNs >= rec.FirstObservedMonoNs {
		rec.ActivitySpanNs = rec.LastObservedEndNs - rec.FirstObservedMonoNs
	}
	rec.SnapshotPrepNs = rec.OwnStateNs + rec.EntityRecordsNs
	rec.Clients = int(d.clients.Load())
	if d.state.eventRecipients != nil {
		rec.EventRecipients = len(d.state.eventRecipients)
	}
	rec.Slow = rec.ActivitySpanNs >= d.threshold || rec.AdapterStepNs >= d.threshold ||
		rec.WorldNs >= d.threshold || rec.SendMaxNs >= d.threshold
	d.total++
	// Cumulative maxima for all ticks (not only slow records).
	if rec.SendCalls > d.wire.MaxSendCallsPerTick {
		d.wire.MaxSendCallsPerTick = rec.SendCalls
	}
	if rec.SendBytes > d.wire.MaxSendBytesPerTick {
		d.wire.MaxSendBytesPerTick = rec.SendBytes
	}
	if rec.EventRecipients > d.wire.MaxEventRecipients {
		d.wire.MaxEventRecipients = rec.EventRecipients
	}
	if rec.EventFirstSends > d.wire.MaxEventFirstPerTick {
		d.wire.MaxEventFirstPerTick = rec.EventFirstSends
	}
	if rec.EventRetransmitSends > d.wire.MaxEventRetransmitPerTick {
		d.wire.MaxEventRetransmitPerTick = rec.EventRetransmitSends
	}
	if rec.Events > d.wire.MaxEventsDrainedPerTick {
		d.wire.MaxEventsDrainedPerTick = rec.Events
	}
	d.summary.TotalTicks = d.total
	if rec.ActivitySpanNs > d.summary.MaxActivitySpanNs {
		d.summary.MaxActivitySpanNs = rec.ActivitySpanNs
	}
	if rec.AdapterStepNs > d.summary.MaxAdapterStepNs {
		d.summary.MaxAdapterStepNs = rec.AdapterStepNs
	}
	if rec.WorldNs > d.summary.MaxWorldNs {
		d.summary.MaxWorldNs = rec.WorldNs
	}
	if rec.SendMaxNs > d.summary.MaxSendNs {
		d.summary.MaxSendNs = rec.SendMaxNs
	}
	if rec.SnapshotPrepNs > d.summary.MaxSnapshotNs {
		d.summary.MaxSnapshotNs = rec.SnapshotPrepNs
	}
	if rec.MaxGapNs > d.summary.MaxGapNs {
		d.summary.MaxGapNs = rec.MaxGapNs
	}
	for _, ph := range []int64{rec.WorldPhases.NpcInputsNs, rec.WorldPhases.MovementNs,
		rec.WorldPhases.HistoryNs, rec.WorldPhases.AbilityFireNs, rec.WorldPhases.ResolveHitsNs,
		rec.WorldPhases.ProjectilesNs, rec.WorldPhases.StatusesNs, rec.WorldPhases.LifecycleNs,
		rec.WorldPhases.FortressesNs, rec.WorldPhases.PersistNs, rec.WorldPhases.FinalizeNs} {
		if ph > d.summary.MaxWorldPhaseNs {
			d.summary.MaxWorldPhaseNs = ph
		}
	}
	if rec.Slow {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		rec.GCs = ms.NumGC
		rec.GCPauseTotalNs = ms.PauseTotalNs
		rec.Goroutines = runtime.NumGoroutine()
		rec.HeapAlloc = ms.HeapAlloc
		d.summary.SlowCount++
		if len(d.slow) >= d.maxSlow {
			copy(d.slow, d.slow[1:])
			d.slow[len(d.slow)-1] = rec
		} else {
			d.slow = append(d.slow, rec)
		}
	}
	d.active = false
	d.state = tickDiagState{}
}

// Snapshot copies the summary and the newest limit slow records (limit <= 0
// returns all retained slow records). It never blocks the tick goroutine for
// more than a slice copy.
func (d *TickDiagnostics) Snapshot(limit int) TickDiagSnapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	slow := d.slow
	if limit > 0 && limit < len(slow) {
		slow = slow[len(slow)-limit:]
	}
	out := TickDiagSnapshot{
		GeneratedAtMonoNs: monotonicNanos(),
		Summary:           d.summary,
		PhaseOrder:        append([]string(nil), tickDiagPhaseOrder...),
		Slow:              append([]TickDiagRecord(nil), slow...),
		Wire:              d.copyWireLocked(),
	}
	return out
}

func copyStringUint64Map(in map[string]uint64) map[string]uint64 {
	out := make(map[string]uint64, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (d *TickDiagnostics) copyWireLocked() TickDiagWireSummary {
	w := d.wire
	w.SendCallsByType = copyStringUint64Map(d.wire.SendCallsByType)
	w.SendBytesByType = copyStringUint64Map(d.wire.SendBytesByType)
	w.DrainedByKind = copyStringUint64Map(d.wire.DrainedByKind)
	w.EventFirstByKind = copyStringUint64Map(d.wire.EventFirstByKind)
	w.EventRetransmitByKind = copyStringUint64Map(d.wire.EventRetransmitByKind)
	w.IncomingByType = copyStringUint64Map(d.wire.IncomingByType)
	return w
}

// SlowThresholdNs is the configured slow-tick threshold.
func (d *TickDiagnostics) SlowThresholdNs() int64 { return d.threshold }

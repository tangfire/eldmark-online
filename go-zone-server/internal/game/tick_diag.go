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
	"runtime"
	"sync"
	"sync/atomic"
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
	GeneratedAtMonoNs int64            `json:"generated_at_mono_ns"`
	Summary           TickDiagSummary  `json:"summary"`
	PhaseOrder        []string         `json:"phase_order"`
	Slow              []TickDiagRecord `json:"slow"`
}

type tickDiagState struct {
	rec          TickDiagRecord
	prevEnd      int64
	worldStart   int64
	worldMark    int64
	navSearches0 uint64
	navFailures0 uint64
	navStalls0   uint64
	navSearchNs0 uint64
}

type TickDiagnostics struct {
	mu        sync.Mutex
	threshold int64
	maxSlow   int
	active    bool
	state     tickDiagState
	slow      []TickDiagRecord
	summary   TickDiagSummary
	total     uint64
	clients   atomic.Int64
}

func NewTickDiagnostics(maxSlow int, thresholdNs int64) *TickDiagnostics {
	if maxSlow < 1 {
		maxSlow = 128
	}
	if thresholdNs < 1 {
		thresholdNs = 8_000_000 // 8 ms
	}
	return &TickDiagnostics{
		threshold: thresholdNs, maxSlow: maxSlow,
		slow: make([]TickDiagRecord, 0, maxSlow),
		summary: TickDiagSummary{
			SlowThresholdNs: thresholdNs,
			SlowThresholdMs: float64(thresholdNs) / 1e6,
		},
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
	d.state = tickDiagState{rec: TickDiagRecord{Tick: tick}}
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
	rec.Slow = rec.ActivitySpanNs >= d.threshold || rec.AdapterStepNs >= d.threshold ||
		rec.WorldNs >= d.threshold || rec.SendMaxNs >= d.threshold
	d.total++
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
	}
	return out
}

// SlowThresholdNs is the configured slow-tick threshold.
func (d *TickDiagnostics) SlowThresholdNs() int64 { return d.threshold }

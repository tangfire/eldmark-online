package game

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// M6-4 §L: fortress persistence (original
// scripts/server/war/fortress_persistence.gd, docs/platform.md §8).
//
// The record (schema 1) stores owner, phase, phase deadline, captain respawn
// deadline, gate health, capture realm/progress and the last reset instant.
// Ticks are converted to/from absolute Unix seconds with the server clock:
//   unix_of(t)    = now + ceil((t - tick) / 60)
//   tick_until(at)= tick + max(0, at - now) * 60
//   tick_since(at)= tick - max(0, now - at) * 60
// so a restart neither restarts a consolidation/reset period nor gifts a
// whole new cycle. Guards are never saved: the garrison is rebuilt by the
// rules with fresh net ids/tokens. The store is versioned (expected_version)
// so a stale writer cannot overwrite a newer save.

const (
	FortressRecordSchema = 1
	FortressSaveInterval = 3600 // 60 s at 60 Hz
	FortressMaxUnix      = 253402300799
	FortressTickRate     = 60
)

var fortressPhaseNames = []string{"garrisoned", "vulnerable", "capturing", "consolidating"}

// FortressRecord is the schema-1 persisted record.
type FortressRecord struct {
	Schema               int    `json:"schema"`
	Owner                int    `json:"owner"`
	Phase                string `json:"phase"`
	PhaseEndsAtUnix      *int64 `json:"phase_ends_at_unix"`
	CaptainAlive         bool   `json:"captain_alive"`
	CaptainRespawnAtUnix *int64 `json:"captain_respawn_at_unix"`
	GateHealth           int    `json:"gate_health"`
	CaptureRealm         int    `json:"capture_realm"`
	CaptureProgress      int    `json:"capture_progress"`
	LastResetAtUnix      int64  `json:"last_reset_at_unix"`
}

func ceilDiv60(delta int64) int64 {
	if delta >= 0 {
		return (delta + 59) / 60
	}
	return delta / 60 // truncation toward zero is ceil for negative values
}

func clampUnix(v int64) int64 {
	if v < 0 {
		return 0
	}
	if v > FortressMaxUnix {
		return FortressMaxUnix
	}
	return v
}

// FortressUnixOf is unix_of(t, tick, now).
func FortressUnixOf(t, tick, now int64) int64 {
	return clampUnix(now + ceilDiv60(t-tick))
}

// FortressTickUntil is tick_until(at, tick, now).
func FortressTickUntil(at, tick, now int64) int64 {
	if at <= now {
		return tick
	}
	return tick + (at-now)*FortressTickRate
}

// FortressTickSince is tick_since(at, tick, now).
func FortressTickSince(at, tick, now int64) int64 {
	if now <= at {
		return tick
	}
	return tick - (now-at)*FortressTickRate
}

// RecordFortress converts a state to its schema-1 record. consolidationEnds
// is the controller-carried end tick of a consolidation (NoTick = derive from
// phase start + definition).
func RecordFortress(state *FortressState, def FortressDefinition, tick, now int64, consolidationEnds int64) FortressRecord {
	rec := FortressRecord{
		Schema:          FortressRecordSchema,
		Owner:           state.Owner,
		Phase:           fortressPhaseNames[int(state.Phase)],
		CaptainAlive:    state.CaptainAlive,
		GateHealth:      state.GateHealth,
		LastResetAtUnix: FortressUnixOf(state.LastResetTick, tick, now),
	}
	switch state.Phase {
	case PhaseConsolidating:
		ends := consolidationEnds
		if ends == NoTick {
			ends = state.PhaseTick + def.consolidationTicks()
		}
		u := FortressUnixOf(ends, tick, now)
		rec.PhaseEndsAtUnix = &u
	case PhaseVulnerable:
		if state.CaptainRespawnTick != NoTick {
			u := FortressUnixOf(state.CaptainRespawnTick, tick, now)
			rec.PhaseEndsAtUnix = &u
			rec.CaptainRespawnAtUnix = &u
		}
	case PhaseCapturing:
		rec.CaptureRealm = state.CaptureRealm
		rec.CaptureProgress = state.ProgressAt(tick)
	}
	return rec
}

// LoadedFortress is the result of parsing a record.
type LoadedFortress struct {
	State             *FortressState
	ConsolidationEnds int64
	Error             string
}

func optionalUnix(m map[string]any, key string) (present bool, val int64, ok bool) {
	v, exists := m[key]
	if !exists {
		return true, 0, false
	}
	if v == nil {
		return true, 0, true
	}
	num, isNum := v.(json.Number)
	if !isNum {
		return true, 0, false
	}
	i, err := strconv.ParseInt(num.String(), 10, 64)
	if err != nil || i < 0 || i > FortressMaxUnix {
		return true, 0, false
	}
	return true, i, true
}

func requiredInt(m map[string]any, key string, min, max int64) (int64, bool) {
	v, ok := m[key]
	if !ok {
		return 0, false
	}
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(num.String(), 10, 64)
	if err != nil || i < min || i > max {
		return 0, false
	}
	return i, true
}

// FortressFromRecord parses and validates a record (the same checks as the
// original from_record). On any error it returns the initial neutral state
// and a non-empty Error.
func FortressFromRecord(raw []byte, def FortressDefinition, tick, now int64) LoadedFortress {
	initial := InitialFortressState(def, tick)
	loaded := LoadedFortress{State: initial, ConsolidationEnds: NoTick}
	dec := json.NewDecoder(newBytesReader(raw))
	dec.UseNumber()
	var anyVal any
	if err := dec.Decode(&anyVal); err != nil {
		loaded.Error = "not a JSON object"
		return loaded
	}
	m, ok := anyVal.(map[string]any)
	if !ok {
		loaded.Error = "not a JSON object"
		return loaded
	}
	schema, ok := requiredInt(m, "schema", math.MinInt64, math.MaxInt64)
	if !ok || schema != FortressRecordSchema {
		loaded.Error = "schema"
		return loaded
	}
	owner, okOwner := requiredInt(m, "owner", 0, 3)
	phaseStr, okPhaseStr := m["phase"].(string)
	phaseIdx := -1
	for i, name := range fortressPhaseNames {
		if name == phaseStr {
			phaseIdx = i
			break
		}
	}
	gateHealth, okGate := requiredInt(m, "gate_health", 0, math.MaxInt64)
	captureRealm, okRealm := requiredInt(m, "capture_realm", 0, 3)
	captureProgress, okProg := requiredInt(m, "capture_progress", 0, math.MaxInt64)
	_, okCap := m["captain_alive"].(bool)
	var errs []string
	if !okOwner {
		errs = append(errs, "owner")
	}
	if !okPhaseStr || phaseIdx < 0 {
		errs = append(errs, "phase")
	}
	if !okGate {
		errs = append(errs, "gate_health")
	}
	if !okRealm {
		errs = append(errs, "capture_realm")
	}
	if !okProg {
		errs = append(errs, "capture_progress")
	}
	if !okCap {
		errs = append(errs, "captain_alive")
	}
	phaseEndsPresent, phaseEnds, phaseEndsOK := optionalUnix(m, "phase_ends_at_unix")
	captainPresent, captainBack, captainOK := optionalUnix(m, "captain_respawn_at_unix")
	lastResetPresent, lastReset, lastResetOK := optionalUnix(m, "last_reset_at_unix")
	if !phaseEndsPresent || !phaseEndsOK {
		errs = append(errs, "phase_ends_at_unix")
	}
	if !captainPresent || !captainOK {
		errs = append(errs, "captain_respawn_at_unix")
	}
	if !lastResetPresent || !lastResetOK {
		errs = append(errs, "last_reset_at_unix")
	}
	if len(errs) == 0 {
		if FortressPhase(phaseIdx) == PhaseConsolidating && owner == SideNeutral {
			errs = append(errs, "consolidating without owner")
		}
		if FortressPhase(phaseIdx) == PhaseCapturing && (captureRealm == SideNeutral || int(captureRealm) == int(owner)) {
			errs = append(errs, "capturing without capturer")
		}
	}
	if len(errs) > 0 {
		loaded.Error = fmt.Sprintf("invalid: %v", errs)
		return loaded
	}
	phase := FortressPhase(phaseIdx)
	st := loaded.State
	st.Owner = int(owner)
	if int(gateHealth) > st.GateMax {
		gateHealth = int64(st.GateMax)
	}
	st.GateHealth = int(gateHealth)
	if st.GateHealth < st.GateMax {
		// The time of the last hit is not saved: repair counts from startup.
		st.GateLastDamageTick = tick
	}
	if lastResetPresent && lastResetOK {
		if v, exists := m["last_reset_at_unix"]; exists && v != nil {
			st.LastResetTick = FortressTickSince(lastReset, tick, now)
		}
	}
	switch phase {
	case PhaseVulnerable:
		st.Phase = PhaseVulnerable
		st.CaptainAlive = false
		if v, exists := m["captain_respawn_at_unix"]; exists && v != nil {
			st.CaptainRespawnTick = FortressTickUntil(captainBack, tick, now)
		} else if v2, exists2 := m["phase_ends_at_unix"]; exists2 && v2 != nil {
			st.CaptainRespawnTick = FortressTickUntil(phaseEnds, tick, now)
		} else {
			st.CaptainRespawnTick = tick + def.captainRespawnTicks()
		}
	case PhaseCapturing:
		st.Phase = PhaseCapturing
		st.CaptainAlive = false
		st.CaptureRealm = int(captureRealm)
		st.CaptureStartTick = tick
		st.CaptureRate = 0
		p := int(captureProgress)
		if p > st.ProgressMax {
			p = st.ProgressMax
		}
		st.CaptureProgressAtStart = p
		st.EmptySinceTick = tick
	case PhaseConsolidating:
		st.Phase = PhaseConsolidating
		st.CaptainAlive = false
		ends := tick + def.consolidationTicks()
		if v, exists := m["phase_ends_at_unix"]; exists && v != nil {
			ends = FortressTickUntil(phaseEnds, tick, now)
		}
		loaded.ConsolidationEnds = ends
		// The Go state machine advances from PhaseTick, so it is placed at
		// (end - consolidation_ticks): the transition lands exactly on the
		// persisted absolute deadline even when the remaining time is shorter
		// than a full period (PhaseTick may be before the load tick).
		st.PhaseTick = ends - def.consolidationTicks()
	default:
		// GARRISONED keeps the initial captain and gate; owner/gate/last reset applied.
	}
	return loaded
}

// newBytesReader avoids importing bytes only for a one-liner in tests.
func newBytesReader(b []byte) *jsonByteReader { return &jsonByteReader{b: b} }

type jsonByteReader struct {
	b []byte
	i int
}

func (r *jsonByteReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, errEOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

var errEOF = errors.New("EOF")

// --- Storage and coordinator -------------------------------------------------

// FortressRecordEntry is one versioned record in a store.
type FortressRecordEntry struct {
	FortressID string
	Record     json.RawMessage
	Version    int64
}

// FortressStore is the persistence backend (in-memory or a temp JSON file).
type FortressStore interface {
	LoadFortresses() ([]FortressRecordEntry, error)
	GetFortress(id string) (FortressRecordEntry, bool, error)
	// PutFortress stores record when expectedVersion matches; ok=false on a
	// version conflict (a stale writer never overwrites a newer save).
	PutFortress(id string, record FortressRecord, expectedVersion int64) (FortressRecordEntry, bool, error)
}

// MemoryFortressStore is the deterministic in-memory store used by tests.
type MemoryFortressStore struct {
	mu      sync.Mutex
	entries map[string]FortressRecordEntry
	// Fault injection.
	FailLoad error
	FailPut  error
	PutCount int
}

func NewMemoryFortressStore() *MemoryFortressStore {
	return &MemoryFortressStore{entries: map[string]FortressRecordEntry{}}
}

func (s *MemoryFortressStore) LoadFortresses() ([]FortressRecordEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.FailLoad != nil {
		return nil, s.FailLoad
	}
	out := make([]FortressRecordEntry, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FortressID < out[j].FortressID })
	return out, nil
}

func (s *MemoryFortressStore) GetFortress(id string) (FortressRecordEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.FailLoad != nil {
		return FortressRecordEntry{}, false, s.FailLoad
	}
	e, ok := s.entries[id]
	return e, ok, nil
}

func (s *MemoryFortressStore) PutFortress(id string, record FortressRecord, expectedVersion int64) (FortressRecordEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.FailPut != nil {
		return FortressRecordEntry{}, false, s.FailPut
	}
	s.PutCount++
	cur, exists := s.entries[id]
	if exists && cur.Version != expectedVersion {
		return cur, false, nil
	}
	if !exists && expectedVersion != 0 {
		return FortressRecordEntry{}, false, nil
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return FortressRecordEntry{}, false, err
	}
	next := FortressRecordEntry{FortressID: id, Record: raw, Version: expectedVersion + 1}
	s.entries[id] = next
	return next, true, nil
}

// FileFortressStore is a small versioned JSON file backend for an isolated
// temp process restart test (atomic rename; corrupt file = load error).
type FileFortressStore struct {
	Path string
	mu   sync.Mutex
}

type fileFortressDoc struct {
	Entries map[string]FortressRecordEntry `json:"entries"`
}

func NewFileFortressStore(path string) *FileFortressStore { return &FileFortressStore{Path: path} }

func (s *FileFortressStore) readLocked() (map[string]FortressRecordEntry, error) {
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]FortressRecordEntry{}, nil
		}
		return nil, err
	}
	var doc fileFortressDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("fortress store corrupt: %w", err)
	}
	if doc.Entries == nil {
		doc.Entries = map[string]FortressRecordEntry{}
	}
	return doc.Entries, nil
}

func (s *FileFortressStore) writeLocked(entries map[string]FortressRecordEntry) error {
	raw, err := json.Marshal(fileFortressDoc{Entries: entries})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}

func (s *FileFortressStore) LoadFortresses() ([]FortressRecordEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	out := make([]FortressRecordEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FortressID < out[j].FortressID })
	return out, nil
}

func (s *FileFortressStore) GetFortress(id string) (FortressRecordEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.readLocked()
	if err != nil {
		return FortressRecordEntry{}, false, err
	}
	e, ok := entries[id]
	return e, ok, nil
}

func (s *FileFortressStore) PutFortress(id string, record FortressRecord, expectedVersion int64) (FortressRecordEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.readLocked()
	if err != nil {
		return FortressRecordEntry{}, false, err
	}
	cur, exists := entries[id]
	if exists && cur.Version != expectedVersion {
		return cur, false, nil
	}
	if !exists && expectedVersion != 0 {
		return FortressRecordEntry{}, false, nil
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return FortressRecordEntry{}, false, err
	}
	next := FortressRecordEntry{FortressID: id, Record: raw, Version: expectedVersion + 1}
	entries[id] = next
	if err := s.writeLocked(entries); err != nil {
		return FortressRecordEntry{}, false, err
	}
	return next, true, nil
}

// FortressAsyncOptions bounds the background persistence workers. The game
// goroutine never blocks on storage: it only snapshots state, coalesces one
// pending snapshot per fortress and handles completions.
type FortressAsyncOptions struct {
	Workers        int
	MaxPending     int
	RetryBaseTicks int64
	RetryMaxTicks  int64
	FlushTimeout   time.Duration
}

// DefaultFortressAsyncOptions returns the production defaults.
func DefaultFortressAsyncOptions() FortressAsyncOptions {
	return FortressAsyncOptions{
		Workers:        1,
		MaxPending:     64,
		RetryBaseTicks: 30,   // 0.5 s at 60 Hz
		RetryMaxTicks:  3600, // 60 s cap
		FlushTimeout:   2 * time.Second,
	}
}

func (o FortressAsyncOptions) normalized() (FortressAsyncOptions, error) {
	d := DefaultFortressAsyncOptions()
	if o.Workers == 0 {
		o.Workers = d.Workers
	}
	if o.MaxPending == 0 {
		o.MaxPending = d.MaxPending
	}
	if o.RetryBaseTicks == 0 {
		o.RetryBaseTicks = d.RetryBaseTicks
	}
	if o.RetryMaxTicks == 0 {
		o.RetryMaxTicks = d.RetryMaxTicks
	}
	if o.FlushTimeout == 0 {
		o.FlushTimeout = d.FlushTimeout
	}
	if o.Workers < 1 || o.Workers > 16 {
		return o, fmt.Errorf("fortress persistence: workers %d out of range 1..16", o.Workers)
	}
	if o.MaxPending < 1 {
		return o, fmt.Errorf("fortress persistence: max pending %d must be >= 1", o.MaxPending)
	}
	if o.RetryBaseTicks < 1 || o.RetryMaxTicks < o.RetryBaseTicks {
		return o, fmt.Errorf("fortress persistence: invalid retry backoff %d..%d", o.RetryBaseTicks, o.RetryMaxTicks)
	}
	if o.FlushTimeout < 0 {
		return o, fmt.Errorf("fortress persistence: flush timeout %s must be >= 0", o.FlushTimeout)
	}
	return o, nil
}

// FortressPersistenceStats are cumulative counters plus current gauges.
type FortressPersistenceStats struct {
	Loaded, Initial, Discarded int
	Puts, PutOK, PutConflicts  int
	PutFailed                  int
	Snapshots                  int
	Coalesced                  int
	Retries                    int
	Backoffs                   int
	QueueFull                  int
	StaleAcks                  int
	LoadFailures               int
	FlushTimeouts              int
	CloseTimeouts              int
	Pending                    int
	InFlight                   int
	PeakPending                int
	PeakInFlight               int
}

type fortressTracked struct {
	version     int64
	major       string
	minor       string
	lastPutTick int64
	pending     bool

	queuedSeq   uint64
	queuedMajor string
	queuedMinor string

	inflight    bool
	inflightSeq uint64

	failCount   int
	retryAtTick int64
	conflict    bool
}

type fortressSnapshot struct {
	Generation uint64
	Seq        uint64
	ID         string
	Record     FortressRecord
	Major      string
	Minor      string
	Tick       uint32
}

type fortressWriteJob struct {
	Generation      uint64
	Seq             uint64
	FortressID      string
	Record          FortressRecord
	ExpectedVersion int64
	Major           string
	Minor           string
	Tick            uint32
}

type fortressWriteResult struct {
	Generation uint64
	Seq        uint64
	FortressID string
	Record     FortressRecord
	Entry      FortressRecordEntry
	OK         bool
	Conflict   bool
	Err        error
	Major      string
	Minor      string
	Tick       uint32
}

func cloneFortressRecord(r FortressRecord) FortressRecord {
	c := r
	if r.PhaseEndsAtUnix != nil {
		v := *r.PhaseEndsAtUnix
		c.PhaseEndsAtUnix = &v
	}
	if r.CaptainRespawnAtUnix != nil {
		v := *r.CaptainRespawnAtUnix
		c.CaptainRespawnAtUnix = &v
	}
	return c
}

func fortPtrEqual(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// fortressRecordsEqual detects an ambiguous commit: a timed-out write that
// actually landed and now conflicts with our retry. It never treats a
// different record as ours.
func fortressRecordsEqual(entry FortressRecordEntry, rec FortressRecord) bool {
	var got FortressRecord
	if err := json.Unmarshal(entry.Record, &got); err != nil {
		return false
	}
	return got.Schema == rec.Schema && got.Owner == rec.Owner && got.Phase == rec.Phase &&
		fortPtrEqual(got.PhaseEndsAtUnix, rec.PhaseEndsAtUnix) &&
		got.CaptainAlive == rec.CaptainAlive &&
		fortPtrEqual(got.CaptainRespawnAtUnix, rec.CaptainRespawnAtUnix) &&
		got.GateHealth == rec.GateHealth && got.CaptureRealm == rec.CaptureRealm &&
		got.CaptureProgress == rec.CaptureProgress && got.LastResetAtUnix == rec.LastResetAtUnix
}

// FortressPersistence coordinates load/save for a World's forts. The world
// goroutine owns tracked/pending; fixed workers own storage I/O; completions
// travel back over a bounded channel and are applied only by the world owner.
type FortressPersistence struct {
	world *World
	store FortressStore
	now   func() int64
	opts  FortressAsyncOptions

	tracked    map[string]*fortressTracked
	pending    map[string]*fortressSnapshot
	loadFailed bool
	loadErr    error
	closed     bool
	started    bool
	generation uint64
	lastTick   uint32
	nextSeq    uint64

	jobs     chan fortressWriteJob
	acks     chan fortressWriteResult
	stopCh   chan struct{}
	wg       sync.WaitGroup
	stopOnce sync.Once

	statsMu       sync.Mutex
	stats         FortressPersistenceStats
	pendingCount  int
	inflightCount int
}

// NewFortressPersistence binds a world and a store (now defaults to time.Now).
func NewFortressPersistence(w *World, store FortressStore, now func() int64) *FortressPersistence {
	if now == nil {
		now = func() int64 { return time.Now().Unix() }
	}
	opts, _ := DefaultFortressAsyncOptions().normalized()
	return &FortressPersistence{world: w, store: store, now: now, opts: opts,
		tracked: map[string]*fortressTracked{}, pending: map[string]*fortressSnapshot{}}
}

// SetAsyncOptions configures workers/backpressure before Load/Step.
func (p *FortressPersistence) SetAsyncOptions(opts FortressAsyncOptions) error {
	if p.started || p.closed {
		return errors.New("fortress persistence: options must be set before Load")
	}
	norm, err := opts.normalized()
	if err != nil {
		return err
	}
	p.opts = norm
	return nil
}

func (p *FortressPersistence) updateStats(fn func(*FortressPersistenceStats)) {
	p.statsMu.Lock()
	fn(&p.stats)
	p.statsMu.Unlock()
}

func (p *FortressPersistence) pendingDelta(d int) {
	p.statsMu.Lock()
	p.pendingCount += d
	if p.pendingCount > p.stats.PeakPending {
		p.stats.PeakPending = p.pendingCount
	}
	p.statsMu.Unlock()
}

func (p *FortressPersistence) inflightDelta(d int) {
	p.statsMu.Lock()
	p.inflightCount += d
	if p.inflightCount > p.stats.PeakInFlight {
		p.stats.PeakInFlight = p.inflightCount
	}
	p.statsMu.Unlock()
}

func (p *FortressPersistence) inflightSnapshot() int {
	p.statsMu.Lock()
	defer p.statsMu.Unlock()
	return p.inflightCount
}

func (p *FortressPersistence) pendingSnapshot() int {
	p.statsMu.Lock()
	defer p.statsMu.Unlock()
	return p.pendingCount
}

// Stats returns the cumulative persistence counters plus current gauges.
func (p *FortressPersistence) Stats() FortressPersistenceStats {
	p.statsMu.Lock()
	defer p.statsMu.Unlock()
	s := p.stats
	s.Pending = p.pendingCount
	s.InFlight = p.inflightCount
	return s
}

func (p *FortressPersistence) startWorkers() {
	if p.started || p.closed {
		return
	}
	p.jobs = make(chan fortressWriteJob, p.opts.Workers)
	p.acks = make(chan fortressWriteResult, p.opts.Workers)
	p.stopCh = make(chan struct{})
	p.started = true
	for i := 0; i < p.opts.Workers; i++ {
		p.wg.Add(1)
		go p.workerLoop()
	}
}

func (p *FortressPersistence) workerLoop() {
	defer p.wg.Done()
	for {
		select {
		case <-p.stopCh:
			return
		default:
		}
		select {
		case <-p.stopCh:
			return
		case job := <-p.jobs:
			select {
			case <-p.stopCh:
				return
			default:
			}
			entry, ok, err := p.store.PutFortress(job.FortressID, cloneFortressRecord(job.Record), job.ExpectedVersion)
			res := fortressWriteResult{
				Generation: job.Generation, Seq: job.Seq, FortressID: job.FortressID,
				Record: cloneFortressRecord(job.Record), Entry: entry, OK: ok,
				Conflict: !ok && err == nil, Err: err,
				Major: job.Major, Minor: job.Minor, Tick: job.Tick,
			}
			select {
			case p.acks <- res:
			case <-p.stopCh:
				select {
				case p.acks <- res:
				default:
				}
				return
			}
		}
	}
}

// Load applies the stored records at tick before the port opens. Missing
// records keep the initial state and are written asynchronously; invalid
// records are discarded (initial state + warning counter). A storage read
// failure blocks all writes until a later Load succeeds, so default state can
// never overwrite a real record hidden behind a transient read failure.
func (p *FortressPersistence) Load(tick uint32) error {
	if p.world == nil || p.store == nil {
		return errors.New("fortress persistence: no world/store")
	}
	if p.closed {
		return errors.New("fortress persistence: closed")
	}
	if p.pendingSnapshot() > 0 || p.inflightSnapshot() > 0 {
		return errors.New("fortress persistence: cannot reload with writes in flight")
	}
	p.world.SetFortressPersistence(p)
	p.lastTick = tick
	entries, err := p.store.LoadFortresses()
	if err != nil {
		p.loadFailed = true
		p.loadErr = err
		p.tracked = map[string]*fortressTracked{}
		p.pending = map[string]*fortressSnapshot{}
		p.updateStats(func(s *FortressPersistenceStats) {
			s.Initial += len(p.world.fortOrder)
			s.LoadFailures++
		})
		for _, site := range p.world.fortOrder {
			p.tracked[site.ID] = &fortressTracked{pending: true,
				major: p.majorOf(site), minor: p.minorOf(site, int64(tick)), lastPutTick: int64(tick)}
		}
		return err
	}
	p.loadFailed = false
	p.loadErr = nil
	p.generation++
	p.tracked = map[string]*fortressTracked{}
	p.pending = map[string]*fortressSnapshot{}
	p.statsMu.Lock()
	p.pendingCount = 0
	p.statsMu.Unlock()
	p.startWorkers()
	byID := map[string]FortressRecordEntry{}
	for _, e := range entries {
		byID[e.FortressID] = e
	}
	now := p.now()
	t := int64(tick)
	for _, site := range p.world.fortOrder {
		tr := &fortressTracked{lastPutTick: t}
		p.tracked[site.ID] = tr
		entry, found := byID[site.ID]
		if !found {
			tr.pending = true
			p.updateStats(func(s *FortressPersistenceStats) { s.Initial++ })
		} else {
			tr.version = entry.Version
			loaded := FortressFromRecord(entry.Record, site.Def, t, now)
			if loaded.Error != "" {
				p.updateStats(func(s *FortressPersistenceStats) { s.Discarded++ })
				tr.pending = true
			} else {
				p.world.restoreFortressState(site, loaded.State, loaded.ConsolidationEnds, tick)
				p.updateStats(func(s *FortressPersistenceStats) { s.Loaded++ })
			}
		}
		tr.major = p.majorOf(site)
		tr.minor = p.minorOf(site, t)
	}
	return nil
}

// restoreFortressState installs a loaded state and rebuilds the garrison by
// rules: all defenders are retired (old net ids, tokens, contributions and
// reinforcements leave), guards are spawned for the owner, and the captain
// is spawned only while GARRISONED (otherwise its respawn deadline is kept).
func (w *World) restoreFortressState(site *FortressSite, state *FortressState, consolidationEnds int64, tick uint32) {
	w.retireDefenders(site, tick)
	site.State = state
	site.repairPending = false
	// Rebuild guards for the owner; no captain while vulnerable/capturing/consolidating.
	w.spawnMissingGuards(site, tick)
	state.SetGuardsAlive(len(site.guards))
	if state.Phase == PhaseGarrisoned {
		w.spawnFortCaptain(site, tick)
		state.CaptainAlive = true
	} else {
		state.CaptainAlive = false
		site.captainNetID = 0
	}
	if consolidationEnds != NoTick {
		// The controller carries the consolidation end; the state machine
		// advances from PhaseTick = end - consolidationTicks, already set by
		// FortressFromRecord, so the end lands exactly on consolidationEnds.
		site.repairPending = false
	}
}

func (p *FortressPersistence) majorOf(site *FortressSite) string {
	st := site.State
	return fmt.Sprintf("%d|%d", st.Owner, st.Phase)
}

func (p *FortressPersistence) minorOf(site *FortressSite, tick int64) string {
	st := site.State
	return fmt.Sprintf("%d|%d|%d|%d", st.GateHealth, st.ProgressAt(tick), st.CaptainRespawnTick, st.LastResetTick)
}

func (p *FortressPersistence) recordOf(site *FortressSite, tick uint32) FortressRecord {
	consEnds := NoTick
	if site.State.Phase == PhaseConsolidating {
		consEnds = site.State.PhaseTick + site.Def.consolidationTicks()
	}
	return RecordFortress(site.State, site.Def, int64(tick), p.now(), consEnds)
}

func (p *FortressPersistence) backoffTicks(failCount int) int64 {
	if failCount < 1 {
		failCount = 1
	}
	shift := failCount - 1
	if shift > 30 {
		shift = 30
	}
	d := p.opts.RetryBaseTicks << uint(shift)
	if d <= 0 || d > p.opts.RetryMaxTicks {
		d = p.opts.RetryMaxTicks
	}
	return d
}

// Step is called from World.Step after the fortress step. It performs no
// storage I/O: it drains completed writes, decides whether a new immutable
// snapshot is needed (immediate on startup/owner/phase, every 60 s on minor
// changes) and hands at most one pending snapshot per fortress to the bounded
// worker queue. Failures are retried with exponential tick backoff.
func (p *FortressPersistence) Step(tick uint32) {
	if p.closed || p.world == nil || p.loadFailed || !p.started {
		return
	}
	p.lastTick = tick
	p.processAcks(tick)
	p.collect(tick, false)
}

func (p *FortressPersistence) processAcks(tick uint32) {
	for {
		select {
		case res := <-p.acks:
			p.handleAck(res, tick)
		default:
			return
		}
	}
}

func (p *FortressPersistence) handleAck(res fortressWriteResult, tick uint32) {
	if res.Generation != p.generation {
		p.updateStats(func(s *FortressPersistenceStats) { s.StaleAcks++ })
		return
	}
	tr := p.tracked[res.FortressID]
	if tr == nil || !tr.inflight || tr.inflightSeq != res.Seq {
		p.updateStats(func(s *FortressPersistenceStats) { s.StaleAcks++ })
		return
	}
	tr.inflight = false
	tr.inflightSeq = 0
	p.inflightDelta(-1)
	if res.Err != nil {
		p.updateStats(func(s *FortressPersistenceStats) {
			s.PutFailed++
			s.Backoffs++
		})
		tr.failCount++
		tr.retryAtTick = int64(tick) + p.backoffTicks(tr.failCount)
		tr.pending = true
		tr.queuedSeq = 0
		tr.queuedMajor = ""
		tr.queuedMinor = ""
		p.dropPending(res.FortressID)
		return
	}
	if res.Conflict || !res.OK {
		if res.Conflict && fortressRecordsEqual(res.Entry, res.Record) {
			// Ambiguous commit: our exact record is already stored; adopt its version.
		} else {
			p.updateStats(func(s *FortressPersistenceStats) { s.PutConflicts++ })
			tr.conflict = true
			tr.pending = true
			tr.queuedSeq = 0
			tr.queuedMajor = ""
			tr.queuedMinor = ""
			p.dropPending(res.FortressID)
			return
		}
	}
	p.updateStats(func(s *FortressPersistenceStats) { s.PutOK++ })
	tr.version = res.Entry.Version
	tr.major = res.Major
	tr.minor = res.Minor
	tr.lastPutTick = int64(res.Tick)
	tr.pending = false
	tr.failCount = 0
	tr.retryAtTick = 0
	if tr.queuedSeq == res.Seq {
		tr.queuedSeq = 0
		tr.queuedMajor = ""
		tr.queuedMinor = ""
	}
}

func (p *FortressPersistence) dropPending(id string) {
	if _, ok := p.pending[id]; ok {
		delete(p.pending, id)
		p.pendingDelta(-1)
	}
}

func (p *FortressPersistence) collect(tick uint32, force bool) {
	t := int64(tick)
	for _, site := range p.world.fortOrder {
		tr := p.tracked[site.ID]
		if tr == nil || tr.conflict {
			continue
		}
		if !force && t < tr.retryAtTick {
			continue
		}
		curMajor := p.majorOf(site)
		curMinor := p.minorOf(site, t)
		want := false
		if tr.pending {
			want = true
		}
		if curMajor != tr.major {
			want = true
		}
		if force {
			if curMinor != tr.minor {
				want = true
			}
		} else if t-tr.lastPutTick >= FortressSaveInterval && curMinor != tr.minor {
			want = true
		}
		if !want {
			continue
		}
		// A snapshot with the current state is already queued or in flight.
		if tr.queuedSeq != 0 && tr.queuedMajor == curMajor && tr.queuedMinor == curMinor {
			continue
		}
		if ps := p.pending[site.ID]; ps != nil && ps.Major == curMajor && ps.Minor == curMinor {
			continue
		}
		p.nextSeq++
		snap := &fortressSnapshot{
			Generation: p.generation, Seq: p.nextSeq, ID: site.ID,
			Record: cloneFortressRecord(p.recordOf(site, tick)),
			Major:  curMajor, Minor: curMinor, Tick: tick,
		}
		coalesced := false
		if _, exists := p.pending[site.ID]; exists {
			p.pending[site.ID] = snap
			coalesced = true
		} else {
			if p.pendingSnapshot() >= p.opts.MaxPending {
				p.updateStats(func(s *FortressPersistenceStats) { s.QueueFull++ })
				continue
			}
			p.pending[site.ID] = snap
			p.pendingDelta(1)
		}
		if tr.inflight {
			coalesced = true
		}
		if coalesced {
			p.updateStats(func(s *FortressPersistenceStats) { s.Coalesced++ })
		}
		tr.queuedSeq = snap.Seq
		tr.queuedMajor = curMajor
		tr.queuedMinor = curMinor
		p.updateStats(func(s *FortressPersistenceStats) { s.Snapshots++ })
	}
	p.dispatch()
}

func (p *FortressPersistence) dispatch() {
	for _, site := range p.world.fortOrder {
		if p.inflightSnapshot() >= p.opts.Workers {
			return
		}
		id := site.ID
		snap := p.pending[id]
		if snap == nil {
			continue
		}
		tr := p.tracked[id]
		if tr == nil || tr.inflight || tr.conflict {
			continue
		}
		delete(p.pending, id)
		p.pendingDelta(-1)
		tr.inflight = true
		tr.inflightSeq = snap.Seq
		p.inflightDelta(1)
		if tr.failCount > 0 {
			p.updateStats(func(s *FortressPersistenceStats) { s.Retries++ })
		}
		job := fortressWriteJob{
			Generation: snap.Generation, Seq: snap.Seq, FortressID: id,
			Record: cloneFortressRecord(snap.Record), ExpectedVersion: tr.version,
			Major: snap.Major, Minor: snap.Minor, Tick: snap.Tick,
		}
		p.updateStats(func(s *FortressPersistenceStats) { s.Puts++ })
		select {
		case p.jobs <- job:
		default:
			// Channel full: restore state and let the next tick retry.
			tr.inflight = false
			tr.inflightSeq = 0
			p.inflightDelta(-1)
			if _, exists := p.pending[id]; !exists {
				p.pending[id] = snap
				p.pendingDelta(1)
			}
			p.updateStats(func(s *FortressPersistenceStats) { s.QueueFull++ })
			return
		}
	}
}

func (p *FortressPersistence) idle() bool {
	return p.pendingSnapshot() == 0 && p.inflightSnapshot() == 0
}

// Flush writes every changed/unwritten fortress within FlushTimeout and waits
// for the bounded workers to finish. A timeout or failed final write is
// returned (never a silent success); the last state is still recoverable by a
// later process only if the store accepted it.
func (p *FortressPersistence) Flush(tick uint32) error {
	if p.world == nil {
		return errors.New("fortress persistence: no world")
	}
	if p.closed {
		return nil
	}
	if p.loadFailed {
		return fmt.Errorf("fortress persistence: writes blocked after load failure: %w", p.loadErr)
	}
	if !p.started {
		return nil
	}
	p.lastTick = tick
	before := p.Stats()
	p.processAcks(tick)
	p.collect(tick, true)
	deadline := time.Now().Add(p.opts.FlushTimeout)
	for {
		p.processAcks(tick)
		p.collect(tick, false)
		if p.idle() {
			break
		}
		if !time.Now().Before(deadline) {
			p.updateStats(func(s *FortressPersistenceStats) { s.FlushTimeouts++ })
			return fmt.Errorf("fortress persistence: flush timed out after %s (pending=%d in_flight=%d)",
				p.opts.FlushTimeout, p.pendingSnapshot(), p.inflightSnapshot())
		}
		time.Sleep(time.Millisecond)
	}
	after := p.Stats()
	if after.PutFailed > before.PutFailed || after.PutConflicts > before.PutConflicts || after.QueueFull > before.QueueFull {
		return fmt.Errorf("fortress persistence: flush incomplete (failed=%d conflicts=%d queue_full=%d)",
			after.PutFailed-before.PutFailed, after.PutConflicts-before.PutConflicts, after.QueueFull-before.QueueFull)
	}
	return nil
}

// Close performs a bounded Flush of pending state and stops the workers.
func (p *FortressPersistence) Close() error {
	if p.closed {
		return nil
	}
	var err error
	if p.started && !p.loadFailed {
		err = p.Flush(p.lastTick)
	}
	p.closed = true
	p.stopOnce.Do(func() {
		if p.stopCh != nil {
			close(p.stopCh)
		}
	})
	if p.started {
		done := make(chan struct{})
		go func() {
			p.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(p.opts.FlushTimeout):
			p.updateStats(func(s *FortressPersistenceStats) { s.CloseTimeouts++ })
			if err == nil {
				err = fmt.Errorf("fortress persistence: close timed out waiting for workers")
			}
		}
	}
	return err
}

// settleForTest drains completions and dispatches already-created snapshots
// without creating new ones; tests use it to observe async outcomes.
func (p *FortressPersistence) settleForTest(tick uint32, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		p.processAcks(tick)
		p.dispatch()
		if p.idle() {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("settle timed out (pending=%d in_flight=%d)", p.pendingSnapshot(), p.inflightSnapshot())
		}
		time.Sleep(time.Millisecond)
	}
}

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

// FortressPersistenceStats are cumulative counters.
type FortressPersistenceStats struct {
	Loaded, Initial, Discarded int
	Puts, PutOK, PutConflicts  int
	PutFailed                  int
}

type fortressTracked struct {
	version     int64
	major       string
	minor       string
	lastPutTick int64
	pending     bool
}

// FortressPersistence coordinates load/save for a World's forts.
type FortressPersistence struct {
	world   *World
	store   FortressStore
	now     func() int64
	tracked map[string]*fortressTracked
	closed  bool
	stats   FortressPersistenceStats
}

// NewFortressPersistence binds a world and a store (now defaults to time.Now).
func NewFortressPersistence(w *World, store FortressStore, now func() int64) *FortressPersistence {
	if now == nil {
		now = func() int64 { return time.Now().Unix() }
	}
	return &FortressPersistence{world: w, store: store, now: now,
		tracked: map[string]*fortressTracked{}}
}

// Stats returns the cumulative persistence counters.
func (p *FortressPersistence) Stats() FortressPersistenceStats { return p.stats }

// Load applies the stored records at tick before the port opens. Missing
// records keep the initial state and are written on the first Step; invalid
// records are discarded (initial state + warning counter).
func (p *FortressPersistence) Load(tick uint32) error {
	if p.world == nil || p.store == nil {
		return errors.New("fortress persistence: no world/store")
	}
	p.world.SetFortressPersistence(p)
	// Track every fort first so an unavailable store leaves the initial
	// state pending and a later Step retries the save when storage recovers.
	entries, err := p.store.LoadFortresses()
	if err != nil {
		for _, site := range p.world.fortOrder {
			p.tracked[site.ID] = &fortressTracked{pending: true,
				major: p.majorOf(site), minor: p.minorOf(site, int64(tick))}
		}
		p.stats.Initial += len(p.world.fortOrder)
		return err
	}
	byID := map[string]FortressRecordEntry{}
	for _, e := range entries {
		byID[e.FortressID] = e
	}
	now := p.now()
	t := int64(tick)
	for _, site := range p.world.fortOrder {
		tr := &fortressTracked{}
		p.tracked[site.ID] = tr
		entry, found := byID[site.ID]
		if !found {
			tr.pending = true
			p.stats.Initial++
		} else {
			tr.version = entry.Version
			loaded := FortressFromRecord(entry.Record, site.Def, t, now)
			if loaded.Error != "" {
				p.stats.Discarded++
				tr.pending = true
			} else {
				p.world.restoreFortressState(site, loaded.State, loaded.ConsolidationEnds, tick)
				p.stats.Loaded++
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

func (p *FortressPersistence) save(site *FortressSite, tr *fortressTracked, tick uint32) {
	rec := p.recordOf(site, tick)
	p.stats.Puts++
	_, ok, err := p.store.PutFortress(site.ID, rec, tr.version)
	if err != nil {
		p.stats.PutFailed++
		return
	}
	if !ok {
		p.stats.PutConflicts++
		return
	}
	p.stats.PutOK++
	tr.version++
	tr.pending = false
	tr.major = p.majorOf(site)
	tr.minor = p.minorOf(site, int64(tick))
	tr.lastPutTick = int64(tick)
}

// Step saves after the fortress step: immediately on first startup/major
// change (owner/phase/cycle) and every 60 s when minor fields changed.
func (p *FortressPersistence) Step(tick uint32) {
	if p.closed || p.world == nil {
		return
	}
	t := int64(tick)
	for _, site := range p.world.fortOrder {
		tr := p.tracked[site.ID]
		if tr == nil {
			continue
		}
		if tr.pending || p.majorOf(site) != tr.major {
			p.save(site, tr, tick)
		} else if t-tr.lastPutTick >= FortressSaveInterval && p.minorOf(site, t) != tr.minor {
			p.save(site, tr, tick)
		}
	}
}

// Flush writes every unwritten fortress immediately (orderly shutdown).
func (p *FortressPersistence) Flush(tick uint32) {
	if p.closed || p.world == nil {
		return
	}
	t := int64(tick)
	for _, site := range p.world.fortOrder {
		tr := p.tracked[site.ID]
		if tr == nil {
			continue
		}
		if tr.pending || p.majorOf(site) != tr.major || p.minorOf(site, t) != tr.minor {
			p.save(site, tr, tick)
		}
	}
}

// Close marks the persistence closed (no more saves).
func (p *FortressPersistence) Close() { p.closed = true }

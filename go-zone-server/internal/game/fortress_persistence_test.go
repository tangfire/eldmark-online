package game

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

func TestFortressUnixTickConversions(t *testing.T) {
	const now = int64(1_700_000_000)
	const tick = int64(10_000)
	cases := []struct {
		t    int64
		want int64
	}{
		{tick, now},
		{tick + 1, now + 1},
		{tick + 59, now + 1},
		{tick + 60, now + 1},
		{tick + 61, now + 2},
		{tick - 1, now},
		{tick - 60, now - 1},
		{tick - 61, now - 1},
		{tick - 121, now - 2},
	}
	for _, c := range cases {
		if got := FortressUnixOf(c.t, tick, now); got != c.want {
			t.Fatalf("unix_of(%d) = %d, want %d", c.t-tick, got, c.want)
		}
	}
	if got := FortressTickUntil(now+10, tick, now); got != tick+600 {
		t.Fatalf("tick_until +10s = %d, want %d", got, tick+600)
	}
	if got := FortressTickUntil(now-10, tick, now); got != tick {
		t.Fatalf("tick_until past = %d, want tick", got)
	}
	if got := FortressTickSince(now-10, tick, now); got != tick-600 {
		t.Fatalf("tick_since -10s = %d, want %d", got, tick-600)
	}
	if got := FortressTickSince(now+10, tick, now); got != tick {
		t.Fatalf("tick_since future = %d, want tick", got)
	}
	if got := FortressUnixOf(tick+600, tick, math.MaxInt64/2); got > FortressMaxUnix {
		t.Fatalf("clamp max unix: %d", got)
	}
}

func TestFortressRecordRoundTripAllPhasesAndInvalid(t *testing.T) {
	def := VadoFortDefinition()
	const tick = int64(1000)
	const now = int64(1_700_000_000)

	// GARRISONED neutral initial state.
	st := InitialFortressState(def, tick)
	rec := RecordFortress(st, def, tick, now, NoTick)
	if rec.Schema != 1 || rec.Owner != 0 || rec.Phase != "garrisoned" ||
		rec.PhaseEndsAtUnix != nil || rec.CaptainRespawnAtUnix != nil ||
		!rec.CaptainAlive || rec.GateHealth != def.GateHealth ||
		rec.LastResetAtUnix != now {
		t.Fatalf("initial record = %+v", rec)
	}
	raw, _ := json.Marshal(rec)
	loaded := FortressFromRecord(raw, def, tick, now)
	if loaded.Error != "" || loaded.State.Owner != 0 || loaded.State.Phase != PhaseGarrisoned ||
		!loaded.State.CaptainAlive || loaded.State.GateHealth != def.GateHealth ||
		loaded.ConsolidationEnds != NoTick {
		t.Fatalf("garrisoned roundtrip = %+v err=%q", loaded.State, loaded.Error)
	}

	// CONSOLIDATING with owner, damaged gate and a future deadline. Restart
	// 10 seconds later: the end lands on the ORIGINAL absolute tick.
	consEnd := tick + def.consolidationTicks()
	cons := InitialFortressState(def, tick)
	cons.Owner = 2
	cons.Phase = PhaseConsolidating
	cons.PhaseTick = tick
	cons.CaptainAlive = false
	cons.GateHealth = 2600
	rec = RecordFortress(cons, def, tick, now, consEnd)
	if rec.Phase != "consolidating" || rec.PhaseEndsAtUnix == nil ||
		*rec.PhaseEndsAtUnix != now+ceilDiv60(consEnd-tick) || rec.CaptainRespawnAtUnix != nil ||
		rec.CaptainAlive {
		t.Fatalf("consolidating record = %+v", rec)
	}
	raw, _ = json.Marshal(rec)
	loadTick := tick + 600
	loaded = FortressFromRecord(raw, def, loadTick, now+10)
	if loaded.Error != "" || loaded.State.Owner != 2 || loaded.State.Phase != PhaseConsolidating ||
		loaded.ConsolidationEnds != consEnd || loaded.State.PhaseTick != consEnd-def.consolidationTicks() ||
		loaded.State.GateHealth != 2600 || loaded.State.GateLastDamageTick != loadTick ||
		loaded.State.CaptainAlive {
		t.Fatalf("consolidating load = %+v ends=%d err=%q", loaded.State, loaded.ConsolidationEnds, loaded.Error)
	}
	// A full gate has no repair clock.
	cons.GateHealth = def.GateHealth
	rec = RecordFortress(cons, def, tick, now, consEnd)
	raw, _ = json.Marshal(rec)
	loaded = FortressFromRecord(raw, def, loadTick, now+10)
	if loaded.State.GateLastDamageTick != NoTick {
		t.Fatalf("full gate last damage = %d, want NoTick", loaded.State.GateLastDamageTick)
	}

	// VULNERABLE with a captain respawn deadline.
	vuln := InitialFortressState(def, tick)
	vuln.Owner = 1
	vuln.Phase = PhaseVulnerable
	vuln.PhaseTick = tick
	vuln.CaptainAlive = false
	vuln.CaptainRespawnTick = tick + 1200
	rec = RecordFortress(vuln, def, tick, now, NoTick)
	if rec.Phase != "vulnerable" || rec.PhaseEndsAtUnix == nil || rec.CaptainRespawnAtUnix == nil ||
		*rec.PhaseEndsAtUnix != *rec.CaptainRespawnAtUnix || *rec.PhaseEndsAtUnix != now+20 {
		t.Fatalf("vulnerable record = %+v", rec)
	}
	raw, _ = json.Marshal(rec)
	loaded = FortressFromRecord(raw, def, loadTick, now+10)
	if loaded.Error != "" || loaded.State.Phase != PhaseVulnerable || loaded.State.CaptainAlive ||
		loaded.State.CaptainRespawnTick != tick+1200 || loaded.State.Owner != 1 {
		t.Fatalf("vulnerable load = %+v err=%q", loaded.State, loaded.Error)
	}

	// CAPTURING with capturer and progress; comes back empty and decays.
	cap := InitialFortressState(def, tick)
	cap.Owner = 1
	cap.Phase = PhaseCapturing
	cap.PhaseTick = tick
	cap.CaptainAlive = false
	cap.CaptureRealm = 2
	cap.CaptureStartTick = tick - 100
	cap.CaptureRate = 12
	cap.CaptureProgressAtStart = 0
	progressAtSave := cap.ProgressAt(tick)
	rec = RecordFortress(cap, def, tick, now, NoTick)
	if rec.CaptureRealm != 2 || rec.CaptureProgress != progressAtSave || rec.CaptainAlive {
		t.Fatalf("capturing record = %+v (progress %d)", rec, progressAtSave)
	}
	raw, _ = json.Marshal(rec)
	loaded = FortressFromRecord(raw, def, loadTick, now+10)
	if loaded.Error != "" || loaded.State.Phase != PhaseCapturing ||
		loaded.State.CaptureRealm != 2 || loaded.State.CaptureRate != 0 ||
		loaded.State.CaptureStartTick != loadTick || loaded.State.EmptySinceTick != loadTick ||
		loaded.State.CaptureProgressAtStart != minInt(progressAtSave, loaded.State.ProgressMax) ||
		loaded.State.ProgressAt(loadTick) != minInt(progressAtSave, loaded.State.ProgressMax) {
		t.Fatalf("capturing load = %+v err=%q", loaded.State, loaded.Error)
	}

	// Invalid records fall back to the initial state with an error.
	invalid := []string{
		`null`, `[]`, `"x"`, `{`,
		`{"schema":2,"owner":0,"phase":"garrisoned","gate_health":9000,"capture_realm":0,"capture_progress":0,"captain_alive":true,"phase_ends_at_unix":null,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000}`,
		`{"schema":1,"owner":9,"phase":"garrisoned","gate_health":9000,"capture_realm":0,"capture_progress":0,"captain_alive":true,"phase_ends_at_unix":null,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000}`,
		`{"schema":1,"owner":0,"phase":"bogus","gate_health":9000,"capture_realm":0,"capture_progress":0,"captain_alive":true,"phase_ends_at_unix":null,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000}`,
		`{"schema":1,"owner":0,"phase":"garrisoned","gate_health":-1,"capture_realm":0,"capture_progress":0,"captain_alive":true,"phase_ends_at_unix":null,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000}`,
		`{"schema":1,"owner":0,"phase":"garrisoned","gate_health":9000,"capture_realm":0,"capture_progress":0,"captain_alive":"yes","phase_ends_at_unix":null,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000}`,
		`{"schema":1,"owner":0,"phase":"garrisoned","gate_health":9000,"capture_realm":0,"capture_progress":0,"captain_alive":true,"phase_ends_at_unix":1.5,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000}`,
		`{"schema":1,"owner":0,"phase":"garrisoned","gate_health":9000,"capture_realm":0,"capture_progress":0,"captain_alive":true,"phase_ends_at_unix":null,"captain_respawn_at_unix":null,"last_reset_at_unix":"x"}`,
		`{"schema":1,"owner":0,"phase":"garrisoned","gate_health":9000,"capture_realm":0,"capture_progress":0,"captain_alive":true,"phase_ends_at_unix":null,"captain_respawn_at_unix":null}`,
		`{"schema":1,"owner":0,"phase":"consolidating","gate_health":9000,"capture_realm":0,"capture_progress":0,"captain_alive":false,"phase_ends_at_unix":1700000010,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000}`,
		`{"schema":1,"owner":1,"phase":"capturing","gate_health":9000,"capture_realm":1,"capture_progress":10,"captain_alive":false,"phase_ends_at_unix":null,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000}`,
		`{"schema":1,"owner":1,"phase":"capturing","gate_health":9000,"capture_realm":0,"capture_progress":10,"captain_alive":false,"phase_ends_at_unix":null,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000}`,
	}
	for _, rawRec := range invalid {
		l := FortressFromRecord([]byte(rawRec), def, loadTick, now+10)
		if l.Error == "" {
			t.Fatalf("invalid record accepted: %s", rawRec)
		}
		if l.State == nil || l.State.Owner != 0 || l.State.Phase != PhaseGarrisoned ||
			l.State.GateHealth != def.GateHealth {
			t.Fatalf("invalid record state = %+v", l.State)
		}
	}
	// Unknown extra fields are ignored, gate above max is clamped.
	withExtra := `{"schema":1,"owner":0,"phase":"garrisoned","gate_health":999999,"capture_realm":0,"capture_progress":0,"captain_alive":true,"phase_ends_at_unix":null,"captain_respawn_at_unix":null,"last_reset_at_unix":1700000000,"extra":"ignored"}`
	l := FortressFromRecord([]byte(withExtra), def, loadTick, now+10)
	if l.Error != "" || l.State.GateHealth != def.GateHealth {
		t.Fatalf("extra/clamp load = %+v err=%q", l.State, l.Error)
	}
	// Gate repair counts from startup: damaged gate repaired after
	// gate_repair_after_s from the load tick.
	repairTicks := def.gateRepairAfterTicks()
	rec = RecordFortress(func() *FortressState {
		s := InitialFortressState(def, tick)
		s.GateHealth = 100
		return s
	}(), def, tick, now, NoTick)
	raw, _ = json.Marshal(rec)
	l = FortressFromRecord(raw, def, loadTick, now)
	if l.Error != "" || l.State.GateRepairDue(loadTick+repairTicks-1) ||
		!l.State.GateRepairDue(loadTick+repairTicks) {
		t.Fatalf("gate repair clock err=%q due-1=%v due=%v",
			l.Error, l.State.GateRepairDue(loadTick+repairTicks-1), l.State.GateRepairDue(loadTick+repairTicks))
	}
}

func TestFortressRestoreRebuildsGuardsNoOldIdsAndCaptainDeadlines(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	world := NewWorld(DefaultArena())
	site := world.AddFortress(def, layout, 0)
	oldGuards := map[uint16]bool{}
	for id := range site.guards {
		oldGuards[id] = true
	}
	oldCaptain := site.captainNetID
	oldDefenders := map[uint16]bool{}
	for id := range site.defenders {
		oldDefenders[id] = true
	}
	if len(oldGuards) != 4 || oldCaptain == 0 || len(oldDefenders) != 5 {
		t.Fatalf("initial garrison guards=%d captain=%d defenders=%d", len(oldGuards), oldCaptain, len(oldDefenders))
	}

	// VULNERABLE owner 2: guards rebuilt for the owner, no captain; the
	// respawn deadline is preserved and the captain returns on that tick.
	vuln := InitialFortressState(def, 0)
	vuln.Owner = 2
	vuln.Phase = PhaseVulnerable
	vuln.PhaseTick = 0
	vuln.CaptainAlive = false
	vuln.CaptainRespawnTick = 1200
	vuln.GateHealth = 500
	world.restoreFortressState(site, vuln, NoTick, 0)
	if len(site.guards) != 4 || len(site.defenders) != 4 || site.captainNetID != 0 {
		t.Fatalf("vulnerable restore guards=%d defenders=%d captain=%d", len(site.guards), len(site.defenders), site.captainNetID)
	}
	for id := range oldDefenders {
		if world.Entity(id) != nil {
			t.Fatalf("old defender net id %d survived restore", id)
		}
	}
	for id := range site.defenders {
		if oldDefenders[id] {
			t.Fatalf("reused old net id %d", id)
		}
		e := world.Entity(id)
		if e == nil || e.Dead || e.Type != EntityNpc || e.Side != 2 || e.Name != "Garrison Guard" {
			t.Fatalf("rebuilt guard = %+v", e)
		}
	}
	if site.State.GuardsAlive != 4 {
		t.Fatalf("GuardsAlive = %d, want 4", site.State.GuardsAlive)
	}
	// No captain alive while vulnerable.
	for tick := uint32(1); tick <= 1199; tick++ {
		world.Step(tick, map[uint16]Input{})
	}
	if site.State.Phase != PhaseVulnerable || site.captainNetID != 0 {
		t.Fatalf("captain returned early: phase=%v captain=%d", site.State.Phase, site.captainNetID)
	}
	world.Step(1200, map[uint16]Input{})
	cap := world.Entity(site.captainNetID)
	if site.State.Phase != PhaseGarrisoned || !site.State.CaptainAlive || cap == nil ||
		cap.Name != "Garrison Captain" || cap.Side != 2 || len(site.defenders) != 5 {
		t.Fatalf("captain respawn failed: phase=%v cap=%+v defenders=%d", site.State.Phase, cap, len(site.defenders))
	}

	// CONSOLIDATING owner 1: guards rebuilt, no captain until the consolidation
	// end (not restarted).
	world2 := NewWorld(DefaultArena())
	site2 := world2.AddFortress(def, layout, 0)
	cons := InitialFortressState(def, 0)
	cons.Owner = 1
	cons.Phase = PhaseConsolidating
	cons.PhaseTick = 0
	cons.CaptainAlive = false
	consEnd := def.consolidationTicks()
	world2.restoreFortressState(site2, cons, consEnd, 0)
	if site2.State.Phase != PhaseConsolidating || site2.captainNetID != 0 || len(site2.guards) != 4 {
		t.Fatalf("consolidating restore: phase=%v captain=%d guards=%d", site2.State.Phase, site2.captainNetID, len(site2.guards))
	}
	for _, tick := range []uint32{1, uint32(consEnd - 1)} {
		world2.Step(tick, map[uint16]Input{})
	}
	if site2.State.Phase != PhaseConsolidating || site2.captainNetID != 0 {
		t.Fatalf("consolidation ended early at %d: phase=%v", consEnd-1, site2.State.Phase)
	}
	world2.Step(uint32(consEnd), map[uint16]Input{})
	if site2.State.Phase != PhaseGarrisoned || site2.captainNetID == 0 ||
		world2.Entity(site2.captainNetID) == nil || len(site2.defenders) != 5 {
		t.Fatalf("consolidation end at %d failed: phase=%v captain=%d defenders=%d",
			consEnd, site2.State.Phase, site2.captainNetID, len(site2.defenders))
	}

	// CAPTURING: comes back empty and decaying; with nobody back it falls
	// back to VULNERABLE (capture not gifted/instant).
	world3 := NewWorld(DefaultArena())
	site3 := world3.AddFortress(def, layout, 0)
	capState := InitialFortressState(def, 0)
	capState.Owner = 1
	capState.Phase = PhaseCapturing
	capState.PhaseTick = 0
	capState.CaptainAlive = false
	capState.CaptureRealm = 2
	capState.CaptureStartTick = 0
	capState.CaptureRate = 0
	capState.CaptureProgressAtStart = 8
	world3.restoreFortressState(site3, capState, NoTick, 0)
	if len(site3.guards) != 4 || site3.captainNetID != 0 || site3.State.ProgressAt(0) != 8 {
		t.Fatalf("capturing restore: guards=%d captain=%d progress=%d",
			len(site3.guards), site3.captainNetID, site3.State.ProgressAt(0))
	}
	decayTicks := def.decayAfterEmptyTicks()
	for tick := uint32(1); tick <= uint32(decayTicks+20); tick++ {
		world3.Step(tick, map[uint16]Input{})
	}
	if site3.State.Phase != PhaseVulnerable || site3.State.CaptureRealm != 0 ||
		site3.State.CaptainRespawnTick == NoTick {
		t.Fatalf("capturing did not decay to vulnerable: phase=%v realm=%d respawn=%d",
			site3.State.Phase, site3.State.CaptureRealm, site3.State.CaptainRespawnTick)
	}

	// GARRISONED neutral restore rebuilds the neutral garrison (Hollow guards
	// + Ford Captain) with fresh net ids.
	world4 := NewWorld(DefaultArena())
	site4 := world4.AddFortress(def, layout, 0)
	old4 := site4.captainNetID
	gar := InitialFortressState(def, 0)
	world4.restoreFortressState(site4, gar, NoTick, 0)
	if site4.State.Phase != PhaseGarrisoned || site4.captainNetID == 0 || site4.captainNetID == old4 ||
		len(site4.guards) != 4 || len(site4.defenders) != 5 {
		t.Fatalf("garrisoned restore: phase=%v captain=%d guards=%d defenders=%d",
			site4.State.Phase, site4.captainNetID, len(site4.guards), len(site4.defenders))
	}
	cap4 := world4.Entity(site4.captainNetID)
	if cap4 == nil || cap4.Name != "Ford Captain" || cap4.Side != SideNeutral {
		t.Fatalf("neutral captain after restore = %+v", cap4)
	}
	for id := range site4.guards {
		e := world4.Entity(id)
		if e == nil || e.Name != "Hollow Guard" || e.Side != SideNeutral {
			t.Fatalf("neutral guard after restore = %+v", e)
		}
	}
}

func newPersistWorld(t *testing.T, def FortressDefinition, layout FortressLayout, tick uint32) (*World, *FortressSite) {
	t.Helper()
	w := NewWorld(DefaultArena())
	site := w.AddFortress(def, layout, tick)
	w.DrainEvents()
	return w, site
}

func TestFortressPersistenceFirstBootCadenceFlushAndFaults(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1_700_000_000)
	nowFn := func() int64 { return now }
	store := NewMemoryFortressStore()
	w, site := newPersistWorld(t, def, layout, 0)
	p := NewFortressPersistence(w, store, nowFn)
	if err := p.Load(0); err != nil {
		t.Fatal(err)
	}
	if st := p.Stats(); st.Initial != 1 || st.Loaded != 0 || store.PutCount != 0 {
		t.Fatalf("first boot stats = %+v puts=%d", st, store.PutCount)
	}
	// First Step writes the initial record immediately.
	w.Step(1, map[uint16]Input{})
	if st := p.Stats(); st.Puts != 1 || st.PutOK != 1 || store.PutCount != 1 {
		t.Fatalf("first save stats = %+v puts=%d", st, store.PutCount)
	}
	entry, ok, _ := store.GetFortress(site.ID)
	if !ok || entry.Version != 1 {
		t.Fatalf("stored entry = %+v ok=%v", entry, ok)
	}
	loaded := FortressFromRecord(entry.Record, def, 1, now)
	if loaded.Error != "" || loaded.State.Owner != 0 || loaded.State.Phase != PhaseGarrisoned {
		t.Fatalf("first record invalid: %+v", loaded)
	}
	// No change: no further write.
	w.Step(2, map[uint16]Input{})
	if store.PutCount != 1 {
		t.Fatalf("unchanged world wrote again: puts=%d", store.PutCount)
	}

	// Major change (owner/phase): written immediately.
	site.State.Owner = 2
	site.State.Phase = PhaseConsolidating
	site.State.PhaseTick = 2
	w.Step(3, map[uint16]Input{})
	if store.PutCount != 2 {
		t.Fatalf("major change not saved immediately: puts=%d", store.PutCount)
	}
	entry, _, _ = store.GetFortress(site.ID)
	loaded = FortressFromRecord(entry.Record, def, 3, now)
	if entry.Version != 2 || loaded.State.Owner != 2 || loaded.State.Phase != PhaseConsolidating {
		t.Fatalf("major record = v%d %+v", entry.Version, loaded.State)
	}
	// Minor change (gate health/progress): throttled to the 60 s interval.
	site.State.GateHealth -= 50
	w.Step(3+FortressSaveInterval-1, map[uint16]Input{})
	if store.PutCount != 2 {
		t.Fatalf("minor change saved before interval: puts=%d", store.PutCount)
	}
	w.Step(3+FortressSaveInterval, map[uint16]Input{})
	if store.PutCount != 3 {
		t.Fatalf("minor change not saved at interval: puts=%d", store.PutCount)
	}
	entry, _, _ = store.GetFortress(site.ID)
	if entry.Version != 3 {
		t.Fatalf("minor record version = %d, want3", entry.Version)
	}
	// Unchanged minor after the interval: no write.
	w.Step(3+FortressSaveInterval+100, map[uint16]Input{})
	if store.PutCount != 3 {
		t.Fatalf("unchanged minor wrote again: puts=%d", store.PutCount)
	}
	// Flush writes a final minor change immediately.
	site.State.GateHealth -= 10
	p.Flush(3 + FortressSaveInterval + 105)
	if store.PutCount != 4 {
		t.Fatalf("flush did not save: puts=%d", store.PutCount)
	}
	p.Close()
	p.Flush(99999)
	if store.PutCount != 4 {
		t.Fatalf("closed persistence saved: puts=%d", store.PutCount)
	}

	// Unavailable storage on Put: failure counted, pending kept, retried
	// when the store recovers.
	store2 := NewMemoryFortressStore()
	store2.FailPut = errors.New("storage unavailable")
	w2, site2 := newPersistWorld(t, def, layout, 0)
	p2 := NewFortressPersistence(w2, store2, nowFn)
	p2.Load(0)
	w2.Step(1, map[uint16]Input{})
	if st := p2.Stats(); st.PutFailed != 1 || st.PutOK != 0 {
		t.Fatalf("failed put stats = %+v", st)
	}
	if _, ok, _ := store2.GetFortress(site2.ID); ok {
		t.Fatal("record stored despite failure")
	}
	store2.FailPut = nil
	w2.Step(2, map[uint16]Input{})
	if st := p2.Stats(); st.PutOK != 1 || st.Puts != 2 {
		t.Fatalf("retry after recovery stats = %+v", st)
	}
	if entry, ok, _ := store2.GetFortress(site2.ID); !ok || entry.Version != 1 {
		t.Fatalf("record after recovery = %+v ok=%v", entry, ok)
	}

	// Unavailable storage on Load: error returned, initial state pending and
	// saved once the store recovers.
	store3 := NewMemoryFortressStore()
	store3.FailLoad = errors.New("load unavailable")
	w3, site3 := newPersistWorld(t, def, layout, 0)
	p3 := NewFortressPersistence(w3, store3, nowFn)
	if err := p3.Load(0); err == nil {
		t.Fatal("load error swallowed")
	}
	if st := p3.Stats(); st.Initial != 1 || st.Loaded != 0 {
		t.Fatalf("load failure stats = %+v", st)
	}
	store3.FailLoad = nil
	w3.Step(1, map[uint16]Input{})
	if entry, ok, _ := store3.GetFortress(site3.ID); !ok || entry.Version != 1 {
		t.Fatalf("pending initial not saved after recovery: %+v ok=%v", entry, ok)
	}

	// Invalid stored record: discarded, initial state kept and rewritten
	// with expected_version of the invalid record.
	store4 := NewMemoryFortressStore()
	store4.entries["vado_gris_fort"] = FortressRecordEntry{
		FortressID: "vado_gris_fort", Record: json.RawMessage(`{"schema":9,"broken":true}`), Version: 3,
	}
	w4, site4 := newPersistWorld(t, def, layout, 0)
	p4 := NewFortressPersistence(w4, store4, nowFn)
	if err := p4.Load(0); err != nil {
		t.Fatal(err)
	}
	if st := p4.Stats(); st.Discarded != 1 || st.Loaded != 0 || st.Initial != 0 {
		t.Fatalf("invalid record stats = %+v", st)
	}
	if site4.State.Owner != 0 || site4.State.Phase != PhaseGarrisoned {
		t.Fatalf("invalid record state not initial: %+v", site4.State)
	}
	w4.Step(1, map[uint16]Input{})
	entry, ok, _ = store4.GetFortress(site4.ID)
	if !ok || entry.Version != 4 {
		t.Fatalf("rewritten invalid record = %+v ok=%v", entry, ok)
	}
	if l := FortressFromRecord(entry.Record, def, 1, now); l.Error != "" {
		t.Fatalf("rewritten record invalid: %q", l.Error)
	}
}

func TestFortressPersistenceRestartDoesNotRegiftCycle(t *testing.T) {
	def := VadoFortDefinition()
	def.CaptainRespawnSec = 20 // 1200 ticks
	layout := VadoFortressLayout()
	const oldTick = int64(1000)
	const baseNow = int64(1_700_000_000)

	// --- CONSOLIDATING deadline survives a restart 10 seconds later.
	store := NewMemoryFortressStore()
	now := baseNow
	world1 := NewWorld(DefaultArena())
	site1 := world1.AddFortress(def, layout, uint32(oldTick))
	site1.State.Owner = 2
	site1.State.Phase = PhaseConsolidating
	site1.State.PhaseTick = oldTick
	site1.State.CaptainAlive = false
	world1.DrainEvents()
	p1 := NewFortressPersistence(world1, store, func() int64 { return now })
	p1.Load(uint32(oldTick))
	world1.Step(uint32(oldTick), map[uint16]Input{})
	origEnd := oldTick + def.consolidationTicks()
	entry, _, _ := store.GetFortress(site1.ID)
	rec := FortressFromRecord(entry.Record, def, oldTick, baseNow)
	if rec.ConsolidationEnds != origEnd {
		t.Fatalf("saved consolidation end = %d, want %d", rec.ConsolidationEnds, origEnd)
	}

	// Restart 10 s later: new world at tick oldTick+600, clock baseNow+10.
	newTick := oldTick + 600
	now = baseNow + 10
	world2 := NewWorld(DefaultArena())
	site2 := world2.AddFortress(def, layout, uint32(newTick))
	world2.DrainEvents()
	p2 := NewFortressPersistence(world2, store, func() int64 { return now })
	if err := p2.Load(uint32(newTick)); err != nil {
		t.Fatal(err)
	}
	if p2.Stats().Loaded != 1 || site2.State.Owner != 2 || site2.State.Phase != PhaseConsolidating {
		t.Fatalf("restart load stats=%+v state=%+v", p2.Stats(), site2.State)
	}
	// The remaining consolidation is 110 s (6600 ticks), ending at the
	// ORIGINAL absolute tick, not a fresh full period from newTick.
	if want := origEnd; site2.State.PhaseTick+def.consolidationTicks() != want {
		t.Fatalf("restart consolidation end = %d, want original %d (not restarted)",
			site2.State.PhaseTick+def.consolidationTicks(), want)
	}
	// Advance to one tick before the original end: still consolidating.
	for tick := uint32(newTick + 1); tick < uint32(origEnd); tick++ {
		world2.Step(tick, map[uint16]Input{})
	}
	if site2.State.Phase != PhaseConsolidating {
		t.Fatalf("consolidation ended before original end %d", origEnd)
	}
	world2.Step(uint32(origEnd), map[uint16]Input{})
	if site2.State.Phase != PhaseGarrisoned {
		t.Fatalf("consolidation did not end at original end %d: phase=%v", origEnd, site2.State.Phase)
	}

	// --- CAPTAIN RESPWAN deadline survives a restart (same rule).
	storeC := NewMemoryFortressStore()
	now = baseNow
	worldC1 := NewWorld(DefaultArena())
	siteC1 := worldC1.AddFortress(def, layout, uint32(oldTick))
	siteC1.State.Owner = 1
	siteC1.State.Phase = PhaseVulnerable
	siteC1.State.PhaseTick = oldTick
	siteC1.State.CaptainAlive = false
	siteC1.State.CaptainRespawnTick = oldTick + def.captainRespawnTicks() // 2200
	worldC1.DrainEvents()
	pC1 := NewFortressPersistence(worldC1, storeC, func() int64 { return now })
	pC1.Load(uint32(oldTick))
	worldC1.Step(uint32(oldTick), map[uint16]Input{})
	origRespawn := oldTick + def.captainRespawnTicks()
	now = baseNow + 10
	worldC2 := NewWorld(DefaultArena())
	siteC2 := worldC2.AddFortress(def, layout, uint32(newTick))
	worldC2.DrainEvents()
	pC2 := NewFortressPersistence(worldC2, storeC, func() int64 { return now })
	if err := pC2.Load(uint32(newTick)); err != nil {
		t.Fatal(err)
	}
	if siteC2.State.Phase != PhaseVulnerable || siteC2.State.CaptainRespawnTick != origRespawn {
		t.Fatalf("captain respawn after restart = %d, want original %d", siteC2.State.CaptainRespawnTick, origRespawn)
	}
	for tick := uint32(newTick + 1); tick < uint32(origRespawn); tick++ {
		worldC2.Step(tick, map[uint16]Input{})
	}
	if siteC2.State.Phase != PhaseVulnerable || siteC2.captainNetID != 0 {
		t.Fatal("captain returned before original respawn tick")
	}
	worldC2.Step(uint32(origRespawn), map[uint16]Input{})
	if siteC2.State.Phase != PhaseGarrisoned || siteC2.captainNetID == 0 {
		t.Fatalf("captain did not return at original tick %d: phase=%v", origRespawn, siteC2.State.Phase)
	}

	// --- PERIODIC RESET cycle is not restarted by a restart either.
	defReset := VadoFortDefinition()
	defReset.ResetToNeutralSec = 60 // 3600 ticks
	storeR := NewMemoryFortressStore()
	now = baseNow
	worldR1 := NewWorld(DefaultArena())
	siteR1 := worldR1.AddFortress(defReset, layout, uint32(oldTick))
	siteR1.State.Owner = 2
	siteR1.State.Phase = PhaseGarrisoned
	siteR1.State.PhaseTick = oldTick
	worldR1.DrainEvents()
	pR1 := NewFortressPersistence(worldR1, storeR, func() int64 { return now })
	pR1.Load(uint32(oldTick))
	worldR1.Step(uint32(oldTick), map[uint16]Input{})
	origResetAt := oldTick + defReset.resetToNeutralTicks() // 4600
	// Restart 20 s later: newTick = oldTick+1200, now = baseNow+20.
	restartTick := oldTick + 1200
	now = baseNow + 20
	worldR2 := NewWorld(DefaultArena())
	siteR2 := worldR2.AddFortress(defReset, layout, uint32(restartTick))
	worldR2.DrainEvents()
	pR2 := NewFortressPersistence(worldR2, storeR, func() int64 { return now })
	if err := pR2.Load(uint32(restartTick)); err != nil {
		t.Fatal(err)
	}
	// Step to one tick before the original reset tick: no reset yet.
	for tick := uint32(restartTick + 1); tick < uint32(origResetAt); tick++ {
		worldR2.Step(tick, map[uint16]Input{})
	}
	if siteR2.State.Owner != 2 || siteR2.State.LastResetTick != oldTick {
		t.Fatalf("reset fired early: owner=%d lastReset=%d (orig %d)", siteR2.State.Owner, siteR2.State.LastResetTick, origResetAt)
	}
	worldR2.Step(uint32(origResetAt), map[uint16]Input{})
	if siteR2.State.Owner != SideNeutral || siteR2.State.LastResetTick != origResetAt {
		t.Fatalf("reset did not fire at original tick %d: owner=%d lastReset=%d",
			origResetAt, siteR2.State.Owner, siteR2.State.LastResetTick)
	}
}

func TestFortressConcurrentAndStaleWriterAndFileStore(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1_700_000_000)
	nowFn := func() int64 { return now }
	store := NewMemoryFortressStore()
	// Seed version 1.
	initRec := RecordFortress(InitialFortressState(def, 0), def, 0, now, NoTick)
	raw, _ := json.Marshal(initRec)
	store.entries["vado_gris_fort"] = FortressRecordEntry{FortressID: "vado_gris_fort", Record: raw, Version: 1}

	worldA, siteA := newPersistWorld(t, def, layout, 0)
	pA := NewFortressPersistence(worldA, store, nowFn)
	if err := pA.Load(0); err != nil {
		t.Fatal(err)
	}
	worldB, siteB := newPersistWorld(t, def, layout, 0)
	pB := NewFortressPersistence(worldB, store, nowFn)
	if err := pB.Load(0); err != nil {
		t.Fatal(err)
	}
	// Both loaded version 1. A wins version 2 with owner 2; B's stale save
	// must conflict and never overwrite A.
	siteA.State.Owner = 2
	siteA.State.Phase = PhaseConsolidating
	siteA.State.PhaseTick = 0
	worldA.Step(1, map[uint16]Input{})
	if st := pA.Stats(); st.PutOK != 1 || st.PutConflicts != 0 {
		t.Fatalf("A save stats = %+v", st)
	}
	siteB.State.Owner = 3
	siteB.State.Phase = PhaseCapturing
	siteB.State.CaptureRealm = 1
	worldB.Step(1, map[uint16]Input{})
	if st := pB.Stats(); st.PutConflicts != 1 || st.PutOK != 0 {
		t.Fatalf("B stale save stats = %+v", st)
	}
	entry, _, _ := store.GetFortress("vado_gris_fort")
	if entry.Version != 2 {
		t.Fatalf("store version = %d, want2", entry.Version)
	}
	l := FortressFromRecord(entry.Record, def, 1, now)
	if l.Error != "" || l.State.Owner != 2 || l.State.Phase != PhaseConsolidating {
		t.Fatalf("stale writer overwrote newer record: %+v", l.State)
	}

	// File store: versioned, atomic, survives a new store/world (restart),
	// rejects stale writers and reports a corrupt file as a load error.
	dir := t.TempDir()
	path := filepath.Join(dir, "fortress_state.json")
	fs := NewFileFortressStore(path)
	lw, ls := newPersistWorld(t, def, layout, 0)
	lp := NewFortressPersistence(lw, fs, nowFn)
	if err := lp.Load(0); err != nil {
		t.Fatal(err)
	}
	lw.Step(1, map[uint16]Input{})
	entry, ok, err := fs.GetFortress(ls.ID)
	if err != nil || !ok || entry.Version != 1 {
		t.Fatalf("file store after first save = %+v ok=%v err=%v", entry, ok, err)
	}
	// New world/store instance reads the same file (temp-dir restart).
	fs2 := NewFileFortressStore(path)
	rw := NewWorld(DefaultArena())
	rs := rw.AddFortress(def, layout, 0)
	rw.DrainEvents()
	rp := NewFortressPersistence(rw, fs2, nowFn)
	if err := rp.Load(0); err != nil {
		t.Fatal(err)
	}
	if rp.Stats().Loaded != 1 || rs.State.Owner != 0 || rs.State.Phase != PhaseGarrisoned ||
		len(rs.defenders) != 5 {
		t.Fatalf("file restart load stats=%+v state=%+v defenders=%d",
			rp.Stats(), rs.State, len(rs.defenders))
	}
	// Stale version rejected by the file store.
	if _, ok, err := fs2.PutFortress(ls.ID, initRec, 0); err != nil || ok {
		t.Fatalf("file stale put = ok=%v err=%v, want conflict", ok, err)
	}
	// Corrupt file: load reports an error; manager treats storage unavailable
	// and keeps the world usable with pending initial state.
	if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	fs3 := NewFileFortressStore(path)
	bw, _ := newPersistWorld(t, def, layout, 0)
	bp := NewFortressPersistence(bw, fs3, nowFn)
	if err := bp.Load(0); err == nil {
		t.Fatal("corrupt fortress store loaded without error")
	}
	// Repair the file and verify the next save recovers.
	_ = os.Remove(path)
	if err := bp.Load(0); err == nil {
		// store missing now loads empty successfully; pending initial state
	}
	bw.Step(1, map[uint16]Input{})
	if _, ok, err := fs3.GetFortress("vado_gris_fort"); err != nil || !ok {
		t.Fatalf("recovered file store save: ok=%v err=%v", ok, err)
	}
	_ = protocol.DespawnLeave
}

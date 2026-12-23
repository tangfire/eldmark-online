package game

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// M7-01 §H: temporary-storage backup/restore drill (test copies only) and a
// long multi-round async fortress lifecycle check. No user data or service is
// touched: everything lives in t.TempDir()/in-memory stores.

func TestFortressFileBackupRestoreDrill(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	nowFn := func() int64 { return 1700000000 }
	dir := t.TempDir()
	path := filepath.Join(dir, "fortress_state.json")
	backup := filepath.Join(dir, "fortress_state.backup.json")

	// 1. Produce a real saved state (owner 2, consolidating, damaged gate).
	w1 := NewWorld(DefaultArena())
	site1 := w1.AddFortress(def, layout, 0)
	w1.DrainEvents()
	p1 := NewFortressPersistence(w1, NewFileFortressStore(path), nowFn)
	if err := p1.Load(0); err != nil {
		t.Fatal(err)
	}
	w1.Step(1, map[uint16]Input{})
	if err := p1.Flush(1); err != nil {
		t.Fatalf("initial flush: %v", err)
	}
	site1.State.Owner = 2
	site1.State.Phase = PhaseConsolidating
	site1.State.PhaseTick = 1
	site1.State.GateHealth = 500
	w1.Step(2, map[uint16]Input{})
	if err := p1.Flush(2); err != nil {
		t.Fatalf("second flush: %v", err)
	}
	if err := p1.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	live, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// 2. Backup the temporary store file.
	if err := os.WriteFile(backup, live, 0o644); err != nil {
		t.Fatal(err)
	}
	// 3. Simulate corruption/partial write of the live file: Load must report
	// an error and must NOT overwrite the hidden backup/default state.
	if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	wBad := NewWorld(DefaultArena())
	siteBad := wBad.AddFortress(def, layout, 0)
	wBad.DrainEvents()
	pBad := NewFortressPersistence(wBad, NewFileFortressStore(path), nowFn)
	if err := pBad.Load(0); err == nil {
		t.Fatal("corrupt live store loaded without error")
	}
	if st := pBad.Stats(); st.PutOK != 0 || st.Puts != 0 {
		t.Fatalf("corrupt store accepted a write: %+v", st)
	}
	wBad.Step(1, map[uint16]Input{})
	if err := pBad.Close(); err != nil {
		t.Fatalf("close after blocked load: %v", err)
	}
	// 4. Restore from the backup (temporary test copy) and verify recovery.
	if err := os.WriteFile(path, live, 0o644); err != nil {
		t.Fatal(err)
	}
	w2 := NewWorld(DefaultArena())
	site2 := w2.AddFortress(def, layout, 0)
	w2.DrainEvents()
	p2 := NewFortressPersistence(w2, NewFileFortressStore(path), nowFn)
	if err := p2.Load(0); err != nil {
		t.Fatalf("restored store load: %v", err)
	}
	if p2.Stats().Loaded != 1 || site2.State.Owner != 2 || site2.State.Phase != PhaseConsolidating ||
		site2.State.GateHealth != 500 || len(site2.guards) != 4 || len(site2.defenders) != 4 {
		t.Fatalf("restored state owner=%d phase=%v gate=%d guards=%d defenders=%d stats=%+v",
			site2.State.Owner, site2.State.Phase, site2.State.GateHealth,
			len(site2.guards), len(site2.defenders), p2.Stats())
	}
	if err := p2.Close(); err != nil {
		t.Fatalf("restored close: %v", err)
	}
	// 5. Restored world keeps running and saves a new major change.
	w3 := NewWorld(DefaultArena())
	site3 := w3.AddFortress(def, layout, 0)
	w3.DrainEvents()
	p3 := NewFortressPersistence(w3, NewFileFortressStore(path), nowFn)
	if err := p3.Load(0); err != nil {
		t.Fatal(err)
	}
	site3.State.Owner = 3
	site3.State.Phase = PhaseCapturing
	site3.State.CaptureRealm = 1
	w3.Step(1, map[uint16]Input{})
	if err := p3.Flush(1); err != nil {
		t.Fatalf("post-restore flush: %v", err)
	}
	_ = p3.Close()
	entry, ok, err := NewFileFortressStore(path).GetFortress(site3.ID)
	if err != nil || !ok || !containsBytes(entry.Record, `"owner":3`) {
		t.Fatalf("post-restore record = %+v ok=%v err=%v", entry, ok, err)
	}
	_ = backup
	_ = siteBad
	t.Logf("backup/restore drill: corrupt live rejected without overwrite; backup restored owner=2 gate=500; continued to owner=3 v%d", entry.Version)
}

func containsBytes(raw []byte, sub string) bool {
	return strings.Contains(string(raw), sub)
}

func TestFortressAsyncLongLifecycleRotations(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1700000000)
	store := NewMemoryFortressStore()
	w := NewWorld(DefaultArena())
	site := w.AddFortress(def, layout, 0)
	w.DrainEvents()
	p := NewFortressPersistence(w, store, func() int64 { return now })
	if err := p.Load(0); err != nil {
		t.Fatal(err)
	}
	// Warm-up write of the initial state.
	w.Step(1, map[uint16]Input{})
	if err := p.Flush(1); err != nil {
		t.Fatalf("initial flush: %v", err)
	}
	owners := []int{SideVardheim, SideSolmarch, SideVardheim, SideSolmarch}
	tick := uint32(2)
	for cycle, owner := range owners {
		site.State.Owner = owner
		site.State.Phase = PhaseConsolidating
		site.State.PhaseTick = int64(tick)
		site.State.CaptureRealm = 0
		site.State.CaptureProgressAtStart = 0
		site.State.CaptureRate = 0
		site.State.EmptySinceTick = NoTick
		// Run a short round of simulation while the async writer works.
		for i := 0; i < 120; i++ {
			w.Step(tick, map[uint16]Input{})
			tick++
		}
		if err := p.Flush(tick - 1); err != nil {
			t.Fatalf("cycle %d flush: %v", cycle, err)
		}
		entry, ok, err := store.GetFortress(site.ID)
		if err != nil || !ok {
			t.Fatalf("cycle %d store entry ok=%v err=%v", cycle, ok, err)
		}
		loaded := FortressFromRecord(entry.Record, def, int64(tick-1), now)
		if loaded.Error != "" || loaded.State.Owner != owner {
			t.Fatalf("cycle %d persisted owner=%d want %d err=%q", cycle, loaded.State.Owner, owner, loaded.Error)
		}
		if len(w.order) != len(w.entities) {
			t.Fatalf("cycle %d order/entities mismatch %d/%d", cycle, len(w.order), len(w.entities))
		}
		st := p.Stats()
		if st.Pending != 0 || st.InFlight != 0 || st.PutFailed != 0 || st.PutConflicts != 0 {
			t.Fatalf("cycle %d async stats = %+v", cycle, st)
		}
	}
	goroutines := runtime.NumGoroutine()
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if goroutines > 8 {
		t.Fatalf("unexpected goroutine growth after rotations: %d", goroutines)
	}
	st := p.Stats()
	t.Logf("async long lifecycle: cycles=%d store_version=%d put_ok=%d coalesced=%d peak_pending=%d peak_inflight=%d goroutines=%d",
		len(owners), mustEntryVersion(t, store, site.ID), st.PutOK, st.Coalesced,
		st.PeakPending, st.PeakInFlight, goroutines)
}

func mustEntryVersion(t *testing.T, store *MemoryFortressStore, id string) int64 {
	t.Helper()
	e, ok, err := store.GetFortress(id)
	if err != nil || !ok {
		t.Fatalf("store entry missing: ok=%v err=%v", ok, err)
	}
	return e.Version
}

package game

import (
	"errors"
	"sort"
	"sync"
	"testing"
	"time"
)

// asyncTestStore wraps a MemoryFortressStore with controllable blocking,
// delay, call counting and an optional ambiguous first commit (writes then
// reports a timeout). It never holds its mutex while blocking.
type asyncTestStore struct {
	*MemoryFortressStore
	mu             sync.Mutex
	delay          time.Duration
	release        <-chan struct{}
	entered        chan string
	calls          int
	lastID         string
	lastRecord     FortressRecord
	ambiguousFirst bool
}

func (s *asyncTestStore) PutFortress(id string, record FortressRecord, expectedVersion int64) (FortressRecordEntry, bool, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.lastID = id
	s.lastRecord = cloneFortressRecord(record)
	s.mu.Unlock()
	if s.entered != nil {
		select {
		case s.entered <- id:
		default:
		}
	}
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	if s.release != nil {
		select {
		case <-s.release:
		case <-time.After(5 * time.Second):
			return FortressRecordEntry{}, false, errors.New("test store release timeout")
		}
	}
	if s.ambiguousFirst && call == 1 {
		entry, ok, err := s.MemoryFortressStore.PutFortress(id, record, expectedVersion)
		if err != nil {
			return entry, ok, err
		}
		if ok {
			return entry, false, errors.New("timeout after commit")
		}
		return entry, ok, nil
	}
	return s.MemoryFortressStore.PutFortress(id, record, expectedVersion)
}

func (s *asyncTestStore) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *asyncTestStore) lastPut() (string, FortressRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastID, cloneFortressRecord(s.lastRecord)
}

func waitForTest(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFortressAsyncSlowStoreDoesNotBlockTick(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1_700_000_000)
	w, site := newPersistWorld(t, def, layout, 0)
	release := make(chan struct{})
	entered := make(chan string, 16)
	var releaseOnce sync.Once
	releaseNow := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseNow()
	store := &asyncTestStore{MemoryFortressStore: NewMemoryFortressStore(), release: release, entered: entered}
	p := NewFortressPersistence(w, store, func() int64 { return now })
	if err := p.SetAsyncOptions(FortressAsyncOptions{Workers: 1, MaxPending: 8, RetryBaseTicks: 30, RetryMaxTicks: 360, FlushTimeout: time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := p.Load(0); err != nil {
		t.Fatal(err)
	}
	start := monotonicNanos()
	w.Step(1, map[uint16]Input{})
	firstNs := monotonicNanos() - start
	if firstNs > int64(time.Second/60) {
		t.Fatalf("first World.Step blocked on store: %.3fms (budget 16.67ms)", float64(firstNs)/1e6)
	}
	select {
	case id := <-entered:
		if id != site.ID {
			t.Fatalf("worker entered store for %q, want %q", id, site.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("worker never entered the blocking store")
	}
	// The in-flight snapshot is immutable: mutating the live world must not
	// change the record the worker is already writing.
	firstID, firstRec := store.lastPut()
	if firstID != site.ID || firstRec.Owner != 0 || firstRec.Phase != "garrisoned" {
		t.Fatalf("worker record = %s %+v, want initial neutral garrisoned", firstID, firstRec)
	}
	site.State.Owner = 2
	site.State.Phase = PhaseConsolidating
	site.State.PhaseTick = 1
	_, afterMutate := store.lastPut()
	if afterMutate.Owner != 0 || afterMutate.Phase != "garrisoned" {
		t.Fatalf("in-flight snapshot mutated with live state: %+v", afterMutate)
	}

	// While the store is blocked the world must keep stepping; newer state is
	// coalesced into a single pending snapshot (no per-tick goroutines/writes).
	ticks := make([]float64, 0, 120)
	for tick := uint32(2); tick <= 121; tick++ {
		if tick == 30 {
			site.State.Owner = 3
			site.State.Phase = PhaseConsolidating
			site.State.PhaseTick = int64(tick)
		}
		t0 := monotonicNanos()
		w.Step(tick, map[uint16]Input{})
		ticks = append(ticks, float64(monotonicNanos()-t0)/1000.0)
	}
	sort.Float64s(ticks)
	st := p.Stats()
	if st.Puts != 1 || st.InFlight != 1 || st.Pending != 1 {
		t.Fatalf("while blocked stats = %+v, want puts=1 in_flight=1 pending=1", st)
	}
	if st.Coalesced == 0 || st.Snapshots < 3 {
		t.Fatalf("expected coalesced newer snapshots: %+v", st)
	}
	maxUs := ticks[len(ticks)-1]
	p99 := perfPercentile(ticks, 99)
	if maxUs > float64(time.Second/60/time.Microsecond) {
		t.Fatalf("tick blocked while store blocked: max=%.1fµs p99=%.1fµs", maxUs, p99)
	}
	t.Logf("fortress async blocked store: first=%.3fms ticks=120 p50=%.1fµs p95=%.1fµs p99=%.1fµs max=%.1fµs puts=1 in_flight=1 pending=1 coalesced=%d",
		float64(firstNs)/1e6, perfPercentile(ticks, 50), perfPercentile(ticks, 95), p99, maxUs, st.Coalesced)

	releaseNow()
	if err := p.settleForTest(121, 3*time.Second); err != nil {
		t.Fatalf("settle after release: %v", err)
	}
	st = p.Stats()
	if st.PutOK != 2 || st.Puts != 2 || st.Pending != 0 || st.InFlight != 0 || st.PeakInFlight != 1 {
		t.Fatalf("after release stats = %+v, want 2 successful writes, bounded in-flight", st)
	}
	entry, ok, err := store.GetFortress(site.ID)
	if err != nil || !ok || entry.Version != 2 {
		t.Fatalf("final entry = %+v ok=%v err=%v", entry, ok, err)
	}
	loaded := FortressFromRecord(entry.Record, def, 121, now)
	if loaded.Error != "" || loaded.State.Owner != 3 || loaded.State.Phase != PhaseConsolidating {
		t.Fatalf("final persisted state = %+v err=%q", loaded.State, loaded.Error)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestFortressAsyncDelayedStoreTickLatency(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1_700_000_000)
	w, site := newPersistWorld(t, def, layout, 0)
	store := &asyncTestStore{MemoryFortressStore: NewMemoryFortressStore(), delay: 50 * time.Millisecond}
	p := NewFortressPersistence(w, store, func() int64 { return now })
	if err := p.SetAsyncOptions(FortressAsyncOptions{Workers: 1, MaxPending: 8, RetryBaseTicks: 30, RetryMaxTicks: 360, FlushTimeout: time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := p.Load(0); err != nil {
		t.Fatal(err)
	}
	const total = 300
	samples := make([]float64, 0, total)
	zeros := 0
	for tick := uint32(1); tick <= total; tick++ {
		if tick == 50 {
			site.State.Owner = 2
			site.State.Phase = PhaseConsolidating
			site.State.PhaseTick = 49
		}
		t0 := monotonicNanos()
		w.Step(tick, map[uint16]Input{})
		us := float64(monotonicNanos()-t0) / 1000.0
		if us <= 0 {
			zeros++
		}
		samples = append(samples, us)
	}
	sort.Float64s(samples)
	// Flush waits for the in-flight 50 ms write and a possible coalesced
	// snapshot; the game loop itself never waited.
	if err := p.Flush(total); err != nil {
		t.Fatalf("flush: %v", err)
	}
	st := p.Stats()
	p50, p95, p99, maxUs := perfPercentile(samples, 50), perfPercentile(samples, 95), perfPercentile(samples, 99), samples[len(samples)-1]
	if maxUs > float64(time.Second/60/time.Microsecond) {
		t.Fatalf("50ms store blocked the tick loop: max=%.1fµs", maxUs)
	}
	if st.Puts > 4 {
		t.Fatalf("unexpected write amplification under delay: %+v", st)
	}
	t.Logf("fortress async 50ms delay: ticks=%d samples=%d zeros=%d p50=%.1fµs p95=%.1fµs p99=%.1fµs max=%.1fµs puts=%d put_ok=%d snapshots=%d coalesced=%d (sync baseline: first Step 50.6965ms, writes every 60Hz tick)",
		total, len(samples), zeros, p50, p95, p99, maxUs, st.Puts, st.PutOK, st.Snapshots, st.Coalesced)
	entry, ok, err := store.GetFortress(site.ID)
	if err != nil || !ok {
		t.Fatalf("delayed store entry: ok=%v err=%v", ok, err)
	}
	loaded := FortressFromRecord(entry.Record, def, total, now)
	if loaded.Error != "" || loaded.State.Owner != 2 || loaded.State.Phase != PhaseConsolidating {
		t.Fatalf("delayed final state = %+v err=%q", loaded.State, loaded.Error)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestFortressAsyncFailureBackoffAndRecovery(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1_700_000_000)
	store := NewMemoryFortressStore()
	store.FailPut = errors.New("storage unavailable")
	w, site := newPersistWorld(t, def, layout, 0)
	p := NewFortressPersistence(w, store, func() int64 { return now })
	if err := p.Load(0); err != nil {
		t.Fatal(err)
	}
	// Deterministic failure acks at ticks 1, 31 and 91: backoff 30 then 60.
	stepPersist(t, w, p, 1)
	for tick := uint32(2); tick <= 30; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	if s := p.Stats(); s.Puts != 1 || s.PutFailed != 1 {
		t.Fatalf("retried inside first backoff: %+v", s)
	}
	stepPersist(t, w, p, 31)
	for tick := uint32(32); tick <= 90; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	if s := p.Stats(); s.Puts != 2 || s.PutFailed != 2 {
		t.Fatalf("retried inside second backoff: %+v", s)
	}
	stepPersist(t, w, p, 91)
	for tick := uint32(92); tick <= 120; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	settlePersist(t, p, 120)
	st := p.Stats()
	if st.PutFailed != 3 || st.Puts != 3 || st.PutOK != 0 || st.Backoffs != 3 {
		t.Fatalf("120 failing ticks stats = %+v, want attempts at 1,31,91", st)
	}
	if st.Puts >= 120 {
		t.Fatalf("write attempted every tick: %+v", st)
	}
	t.Logf("fortress async failing store: 120 ticks attempts=%d (sync baseline=120) backoffs=%d retries=%d peak_in_flight=%d pending=%d",
		st.Puts, st.Backoffs, st.Retries, st.PeakInFlight, st.Pending)
	if _, ok, _ := store.GetFortress(site.ID); ok {
		t.Fatal("failed store unexpectedly has a record")
	}
	// Backoff stays active at tick 121 (< 91+120=211); recovery at 211 saves.
	store.FailPut = nil
	w.Step(121, map[uint16]Input{})
	settlePersist(t, p, 121)
	if s := p.Stats(); s.Puts != 3 {
		t.Fatalf("retried before backoff expiry: %+v", s)
	}
	for tick := uint32(122); tick <= 210; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	stepPersist(t, w, p, 211)
	st = p.Stats()
	if st.PutOK != 1 || st.Puts != 4 || st.Retries != 3 || st.PutFailed != 3 {
		t.Fatalf("after recovery stats = %+v", st)
	}
	if entry, ok, _ := store.GetFortress(site.ID); !ok || entry.Version != 1 {
		t.Fatalf("recovered entry = %+v ok=%v", entry, ok)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestFortressAsyncStaleAckIsolationAndCoalescing(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1_700_000_000)
	w, site := newPersistWorld(t, def, layout, 0)
	release := make(chan struct{})
	entered := make(chan string, 16)
	var releaseOnce sync.Once
	releaseNow := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseNow()
	store := &asyncTestStore{MemoryFortressStore: NewMemoryFortressStore(), release: release, entered: entered}
	p := NewFortressPersistence(w, store, func() int64 { return now })
	if err := p.Load(0); err != nil {
		t.Fatal(err)
	}
	w.Step(1, map[uint16]Input{})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("worker did not enter store")
	}
	// State advances while seq1 is in flight: owner 2, then owner 3. The
	// pending snapshot is coalesced; only the latest remains.
	site.State.Owner = 2
	site.State.Phase = PhaseConsolidating
	site.State.PhaseTick = 1
	w.Step(2, map[uint16]Input{})
	site.State.Owner = 3
	site.State.Phase = PhaseConsolidating
	site.State.PhaseTick = 3
	w.Step(3, map[uint16]Input{})
	st := p.Stats()
	if st.Puts != 1 || st.InFlight != 1 || st.Pending != 1 || st.Coalesced < 1 {
		t.Fatalf("coalescing stats = %+v", st)
	}
	releaseNow()
	waitForTest(t, 2*time.Second, "seq1 completion in ack queue", func() bool { return len(p.acks) > 0 })
	// Ack seq1 is applied by the world owner on the next Step; seq2 is then
	// dispatched with the version from seq1, not the stale world snapshot.
	w.Step(4, map[uint16]Input{})
	waitForTest(t, 2*time.Second, "second store call", func() bool { return store.callCount() == 2 })
	st = p.Stats()
	if st.PutOK != 1 || st.InFlight != 1 || st.Puts != 2 || st.Pending != 0 {
		t.Fatalf("after first ack stats = %+v, want PutOK=1 InFlight=1 Puts=2", st)
	}
	waitForTest(t, 2*time.Second, "seq2 completion in ack queue", func() bool { return len(p.acks) > 0 })
	w.Step(5, map[uint16]Input{})
	settlePersist(t, p, 5)
	st = p.Stats()
	if st.PutOK != 2 || st.InFlight != 0 || st.Pending != 0 || st.PutConflicts != 0 {
		t.Fatalf("final stats = %+v", st)
	}
	entry, ok, err := store.GetFortress(site.ID)
	if err != nil || !ok || entry.Version != 2 {
		t.Fatalf("final entry = %+v ok=%v err=%v", entry, ok, err)
	}
	loaded := FortressFromRecord(entry.Record, def, 5, now)
	if loaded.Error != "" || loaded.State.Owner != 3 || loaded.State.Phase != PhaseConsolidating {
		t.Fatalf("final state = %+v err=%q", loaded.State, loaded.Error)
	}
	// A completion from an older generation/sequence is ignored.
	before := p.Stats()
	p.handleAck(fortressWriteResult{Generation: p.generation - 1, Seq: 99, FortressID: site.ID}, 6)
	p.handleAck(fortressWriteResult{Generation: p.generation, Seq: 99, FortressID: site.ID}, 6)
	after := p.Stats()
	if after.StaleAcks != before.StaleAcks+2 || after.PutOK != before.PutOK || after.PutConflicts != before.PutConflicts {
		t.Fatalf("stale acks were not isolated: before=%+v after=%+v", before, after)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestFortressAsyncAmbiguousCommitRecoversWithoutOverwrite(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1_700_000_000)
	w, site := newPersistWorld(t, def, layout, 0)
	store := &asyncTestStore{MemoryFortressStore: NewMemoryFortressStore(), ambiguousFirst: true}
	p := NewFortressPersistence(w, store, func() int64 { return now })
	if err := p.Load(0); err != nil {
		t.Fatal(err)
	}
	// First attempt commits but reports a timeout; the retry conflicts with
	// our own identical record and is adopted as success (no overwrite).
	for tick := uint32(1); tick <= 31; tick++ {
		if tick == 1 {
			stepPersist(t, w, p, tick)
			if st := p.Stats(); st.PutFailed != 1 || st.PutOK != 0 {
				t.Fatalf("first ambiguous attempt stats = %+v", st)
			}
			continue
		}
		w.Step(tick, map[uint16]Input{})
	}
	if err := p.settleForTest(31, 2*time.Second); err != nil {
		t.Fatalf("settle retry: %v", err)
	}
	st := p.Stats()
	if st.PutFailed != 1 || st.PutOK != 1 || st.PutConflicts != 0 || st.Puts != 2 {
		t.Fatalf("ambiguous commit stats = %+v", st)
	}
	entry, ok, err := store.GetFortress(site.ID)
	if err != nil || !ok || entry.Version != 1 {
		t.Fatalf("entry after ambiguous commit = %+v ok=%v err=%v", entry, ok, err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestFortressAsyncQueueBackpressureAndMultiFortress(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1_700_000_000)
	w := NewWorld(DefaultArena())
	s1 := w.AddFortress(def, layout, 0)
	d2 := VadoFortDefinition()
	d2.ID = "vado_gris_fort_2"
	s2 := w.AddFortress(d2, layout, 0)
	d3 := VadoFortDefinition()
	d3.ID = "vado_gris_fort_3"
	s3 := w.AddFortress(d3, layout, 0)
	w.DrainEvents()
	release := make(chan struct{})
	entered := make(chan string, 16)
	var releaseOnce sync.Once
	releaseNow := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseNow()
	store := &asyncTestStore{MemoryFortressStore: NewMemoryFortressStore(), release: release, entered: entered}
	p := NewFortressPersistence(w, store, func() int64 { return now })
	if err := p.SetAsyncOptions(FortressAsyncOptions{Workers: 1, MaxPending: 1, RetryBaseTicks: 30, RetryMaxTicks: 360, FlushTimeout: 200 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if err := p.Load(0); err != nil {
		t.Fatal(err)
	}
	w.Step(1, map[uint16]Input{})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("worker did not enter store")
	}
	st := p.Stats()
	if st.QueueFull == 0 || st.Puts != 1 || st.InFlight != 1 || st.Pending != 0 || st.PeakPending > 1 {
		t.Fatalf("bounded queue stats = %+v", st)
	}
	if _, ok, _ := store.GetFortress(s3.ID); ok {
		t.Fatal("third fortress written while queue was full and worker blocked")
	}
	releaseNow()
	if err := p.settleForTest(1, 2*time.Second); err != nil {
		t.Fatalf("settle first batch: %v", err)
	}
	for tick := uint32(2); tick <= 3; tick++ {
		w.Step(tick, map[uint16]Input{})
		if err := p.settleForTest(tick, 2*time.Second); err != nil {
			t.Fatalf("settle tick %d: %v", tick, err)
		}
	}
	st = p.Stats()
	if st.PutOK != 3 || st.PutFailed != 0 || st.PeakInFlight > 1 || st.Pending != 0 || st.InFlight != 0 {
		t.Fatalf("multi-fortress final stats = %+v", st)
	}
	for _, id := range []string{s1.ID, s2.ID, s3.ID} {
		if entry, ok, err := store.GetFortress(id); err != nil || !ok || entry.Version != 1 {
			t.Fatalf("fortress %s entry = %+v ok=%v err=%v", id, entry, ok, err)
		}
	}
	t.Logf("fortress async backpressure: 3 forts max_pending=1 queue_full=%d peak_pending=%d peak_in_flight=%d final_put_ok=%d",
		st.QueueFull, st.PeakPending, st.PeakInFlight, st.PutOK)
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestFortressAsyncShutdownFlushAndTimeout(t *testing.T) {
	def := VadoFortDefinition()
	layout := VadoFortressLayout()
	now := int64(1_700_000_000)

	// Close flushes pending state within the timeout when the store is slow.
	w1, site1 := newPersistWorld(t, def, layout, 0)
	store1 := &asyncTestStore{MemoryFortressStore: NewMemoryFortressStore(), delay: 50 * time.Millisecond}
	p1 := NewFortressPersistence(w1, store1, func() int64 { return now })
	if err := p1.SetAsyncOptions(FortressAsyncOptions{Workers: 1, MaxPending: 8, RetryBaseTicks: 30, RetryMaxTicks: 360, FlushTimeout: time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := p1.Load(0); err != nil {
		t.Fatal(err)
	}
	t0 := monotonicNanos()
	w1.Step(1, map[uint16]Input{})
	if d := monotonicNanos() - t0; d > int64(time.Second/60) {
		t.Fatalf("Step waited for 50ms store: %v", d)
	}
	t1 := time.Now()
	if err := p1.Close(); err != nil {
		t.Fatalf("close with slow store: %v", err)
	}
	closeDur := time.Since(t1)
	if closeDur > time.Second {
		t.Fatalf("close exceeded timeout: %v", closeDur)
	}
	if entry, ok, _ := store1.GetFortress(site1.ID); !ok || entry.Version != 1 {
		t.Fatalf("close did not flush pending write: %+v ok=%v", entry, ok)
	}
	if st := p1.Stats(); st.PutOK != 1 || st.CloseTimeouts != 0 || st.FlushTimeouts != 0 {
		t.Fatalf("close flush stats = %+v", st)
	}
	t.Logf("fortress async close flush: slow store 50ms flushed in %v", closeDur)

	// A store that never releases before shutdown: Close is bounded by
	// FlushTimeout, reports the timeout, and the worker completes on release.
	w2, site2 := newPersistWorld(t, def, layout, 0)
	release := make(chan struct{})
	entered := make(chan string, 4)
	var releaseOnce sync.Once
	releaseNow := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseNow()
	store2 := &asyncTestStore{MemoryFortressStore: NewMemoryFortressStore(), release: release, entered: entered}
	p2 := NewFortressPersistence(w2, store2, func() int64 { return now })
	if err := p2.SetAsyncOptions(FortressAsyncOptions{Workers: 1, MaxPending: 8, RetryBaseTicks: 30, RetryMaxTicks: 360, FlushTimeout: 60 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if err := p2.Load(0); err != nil {
		t.Fatal(err)
	}
	w2.Step(1, map[uint16]Input{})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("worker did not enter store")
	}
	t2 := time.Now()
	err := p2.Close()
	elapsed := time.Since(t2)
	if err == nil {
		t.Fatal("close reported success while the store was permanently blocked")
	}
	if elapsed > time.Second {
		t.Fatalf("bounded close took too long: %v", elapsed)
	}
	st2 := p2.Stats()
	if st2.FlushTimeouts == 0 {
		t.Fatalf("close timeout not counted: %+v", st2)
	}
	releaseNow()
	waitForTest(t, 2*time.Second, "blocked store write after release", func() bool {
		_, ok, _ := store2.GetFortress(site2.ID)
		return ok
	})
	if entry, ok, _ := store2.GetFortress(site2.ID); !ok || entry.Version != 1 {
		t.Fatalf("released worker did not persist: %+v ok=%v", entry, ok)
	}
	t.Logf("fortress async bounded close: blocked store returned err in %v: %v (flush_timeouts=%d)", elapsed, err, st2.FlushTimeouts)
}

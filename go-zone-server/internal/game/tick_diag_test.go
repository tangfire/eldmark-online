package game

import "testing"

func TestTickDiagnosticsSlowRingGapAndBoundedness(t *testing.T) {
	d := NewTickDiagnostics(2, 1000) // 1 µs threshold for the unit test
	d.SetActiveClients(7)
	const base = int64(1_000_000)

	// Tick 42: Adapter.Step 2000 ns, observed span 3200 ns with a 400 ns gap.
	d.BeginAdapterStep(42, base)
	d.BeginWorld(42, 3, 1, 0, 0, 0)
	d.WorldPhase(DiagPhaseNpcInputs)
	d.WorldPhase(DiagPhaseMovement)
	d.EndWorld(42, 10, 2, 1, 0, 2, 1, 0, 500)
	d.EndAdapterStep(42, base, base+2000)
	d.ObserveDrain(base+2000, base+2100, 1)
	d.ObserveOwnState(42, base+2500, base+2600)
	d.ObserveEntityRecords(base+2600, base+2700, 5)
	d.ObserveSend(base+3000, base+3200, 100)

	// Tick 43 must finalize tick 42; it is fast (no slow record).
	d.BeginAdapterStep(43, base+10_000_000)
	snap := d.Snapshot(0)
	if snap.Summary.TotalTicks != 1 || snap.Summary.SlowCount != 1 || len(snap.Slow) != 1 {
		t.Fatalf("after tick42 summary=%+v slow=%d", snap.Summary, len(snap.Slow))
	}
	r := snap.Slow[0]
	if r.Tick != 42 || r.ActivitySpanNs != 3200 || r.AdapterStepNs != 2000 ||
		r.MaxGapNs != 400 || r.SnapshotPrepNs != 200 || r.SendNs != 200 ||
		r.SendCalls != 1 || r.SendBytes != 100 || r.OwnStateCalls != 1 ||
		r.EntityRecordsCalls != 1 || r.EntityRecordsRows != 5 || r.DrainCalls != 1 ||
		r.Events != 1 || r.Clients != 7 || r.Entities != 10 || r.Npcs != 2 ||
		r.NavSearchesDelta != 1 || r.NavFailuresDelta != 1 || r.NavSearchNsDelta != 500 {
		t.Fatalf("slow record mismatch: %+v", r)
	}
	if !r.Slow || r.AdapterStartMonoNs != base || r.LastObservedEndNs != base+3200 {
		t.Fatalf("slow markers mismatch: %+v", r)
	}
	// Ring is bounded to maxSlow=2: three more slow ticks keep only the newest 2.
	for i := uint32(0); i < 3; i++ {
		tick := uint32(50 + i)
		start := base + int64(20_000_000+i*10_000_000)
		d.BeginAdapterStep(tick, start)
		d.EndAdapterStep(tick, start, start+2000)
		d.ObserveSend(start+2000, start+2500, 10)
	}
	d.BeginAdapterStep(60, base+100_000_000)
	snap = d.Snapshot(0)
	if len(snap.Slow) != 2 || snap.Slow[len(snap.Slow)-1].Tick != 52 || snap.Slow[0].Tick != 51 {
		t.Fatalf("bounded ring records: %+v", snap.Slow)
	}
	if snap.Summary.TotalTicks != 5 || snap.Summary.SlowCount != 4 {
		t.Fatalf("summary counters: %+v", snap.Summary)
	}
	lim := d.Snapshot(1)
	if len(lim.Slow) != 1 || lim.Slow[0].Tick != 52 {
		t.Fatalf("limit snapshot: %+v", lim.Slow)
	}
}

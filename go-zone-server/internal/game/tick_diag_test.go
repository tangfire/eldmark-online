package game

import (
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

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

func TestTickDiagnosticsWireFirstRetransmitAndIncoming(t *testing.T) {
	d := NewTickDiagnostics(4, 400) // 400 ns threshold for the unit test
	const base = int64(5_000_000)
	d.BeginAdapterStep(10, base)
	d.BeginWorld(10, 4, 0, 0, 0, 0)
	d.EndWorld(10, 20, 6, 2, 0, 0, 0, 0, 0)
	d.ObserveDrainedEvents([]protocol.Event{
		{Kind: protocol.EventSpawn, Target: 100},
		{Kind: protocol.EventHit, Attacker: 1, Target: 2},
	})
	d.ObserveWireSend(base+100, base+200, protocol.MsgEvent, 7, protocol.EventSpawn, 1, 60)
	d.ObserveWireSend(base+200, base+300, protocol.MsgSnapshot, 7, 0, 0, 100)
	d.ObserveWireSend(base+300, base+400, protocol.MsgEvent, 7, protocol.EventHit, 2, 50)
	// Same (session,event seq) sent again => retransmit, not a new event.
	d.ObserveWireSend(base+400, base+500, protocol.MsgEvent, 7, protocol.EventHit, 2, 50)
	d.ObserveIncoming(protocol.MsgEventAck)
	d.ObserveIncoming(protocol.MsgInputBatch)
	d.EndAdapterStep(10, base, base+600)
	// Tick 11 finalizes tick 10.
	d.BeginAdapterStep(11, base+1000)
	d.ObserveIncoming(protocol.MsgEventAck)
	snap := d.Snapshot(0)
	if len(snap.Slow) != 1 || snap.Slow[0].Tick != 10 {
		t.Fatalf("slow records = %+v", snap.Slow)
	}
	r := snap.Slow[0]
	if r.SendCalls != 4 || r.SendBytes != 260 || r.SendCallsByType["event"] != 3 ||
		r.SendCallsByType["snapshot"] != 1 || r.SendBytesByType["event"] != 160 ||
		r.EventFirstSends != 2 || r.EventRetransmitSends != 1 ||
		r.EventFirstBytes != 110 || r.EventRetransmitBytes != 50 ||
		r.EventFirstByKind["spawn"] != 1 || r.EventFirstByKind["hit"] != 1 ||
		r.EventRetransmitByKind["hit"] != 1 || r.EventRecipients != 1 ||
		r.AckArrivals != 1 || r.IncomingByType["event_ack"] != 1 ||
		r.IncomingByType["input_batch"] != 1 || r.DrainedEventKinds["spawn"] != 1 ||
		r.DrainedEventKinds["hit"] != 1 {
		t.Fatalf("wire tick record mismatch: %+v", r)
	}
	w := snap.Wire
	if w.EventFirstSends != 2 || w.EventRetransmitSends != 1 || w.AckArrivals != 2 ||
		w.EventFirstByKind["spawn"] != 1 || w.EventFirstByKind["hit"] != 1 ||
		w.EventRetransmitByKind["hit"] != 1 || w.DrainedByKind["spawn"] != 1 ||
		w.DrainedByKind["hit"] != 1 || w.MaxSendCallsPerTick != 4 ||
		w.MaxSendBytesPerTick != 260 || w.MaxEventRecipients != 1 ||
		w.MaxEventFirstPerTick != 2 || w.MaxEventRetransmitPerTick != 1 ||
		w.IncomingByType["event_ack"] != 2 || w.SendCallsByType["event"] != 3 {
		t.Fatalf("wire summary mismatch: %+v", w)
	}
}

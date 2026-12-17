package e2e

import (
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
)

// countSpawns returns how many SPAWN arrivals for the given character name
// the bot received, plus how many DISTINCT sequence numbers carried them:
// a re-broadcast of the same business spawn arrives under a NEW seq, while a
// retransmission reuses the original seq.
func countSpawns(b *bot, name string) (arrivals, distinctSeqs int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	seen := map[uint32]bool{}
	for _, e := range b.events {
		if e.Kind == protocol.EventSpawn && e.Name == name {
			arrivals++
			seen[e.Seq] = true
		}
	}
	return arrivals, len(seen)
}

// TestLateJoinBacklogNotRebroadcast pins M6-1C §1.3: when C joins,
// AnnounceExisting queues SPAWN for every existing entity and fanoutEvents
// delivers that backlog to EVERY session — so A and B receive duplicate
// SPAWNs of entities they already know, and the join backlog becomes
// O(N²) reliable-event traffic per join wave (each copy retransmits every
// EventRetransmitTicks until individually acked).
//
// Before the targeted-join fix the duplicate assertions FAIL: A sees
// SPAWN(Alice)/SPAWN(Bob) under a second sequence number after Carol joins.
func TestLateJoinBacklogNotRebroadcast(t *testing.T) {
	fx := startZone(t)
	a, _, _, _ := joinAuto(t, fx, "char-a", "Alice")
	b, _, _, _ := joinAuto(t, fx, "char-b", "Bob")

	if arrivals, seqs := countSpawns(a, "Alice"); arrivals != 1 || seqs != 1 {
		t.Errorf("A before Carol: SPAWN(Alice) arrivals=%d seqs=%d, want 1/1 (already duplicated by Bob's join)", arrivals, seqs)
	}
	if arrivals, seqs := countSpawns(a, "Bob"); arrivals != 1 || seqs != 1 {
		t.Errorf("A before Carol: SPAWN(Bob) arrivals=%d seqs=%d, want 1/1", arrivals, seqs)
	}

	rep0 := fx.metrics.Snapshot(16 * time.Millisecond)
	c, _, _, _ := joinAuto(t, fx, "char-c", "Carol")
	rep1 := fx.metrics.Snapshot(16 * time.Millisecond)
	t.Logf("C join: EventsSent +%d, EventsAcked +%d, EventsDropped +%d",
		rep1.EventsSent-rep0.EventsSent, rep1.EventsAcked-rep0.EventsAcked,
		rep1.EventsDropped-rep0.EventsDropped)

	// Old sessions must not receive the roster again: the same business
	// spawn may only ever arrive under ONE sequence number.
	for _, tc := range []struct {
		who  *bot
		name string
	}{{a, "Alice"}, {a, "Bob"}, {b, "Alice"}, {b, "Bob"}} {
		if _, seqs := countSpawns(tc.who, tc.name); seqs != 1 {
			who := "A"
			if tc.who == b {
				who = "B"
			}
			t.Errorf("%s after Carol joins: SPAWN(%s) arrived under %d distinct seqs, want 1 (roster must not be re-broadcast)",
				who, tc.name, seqs)
		}
	}
	// Each old session sees the newcomer exactly once.
	if _, seqs := countSpawns(a, "Carol"); seqs != 1 {
		t.Errorf("A: SPAWN(Carol) under %d distinct seqs, want 1", seqs)
	}
	if _, seqs := countSpawns(b, "Carol"); seqs != 1 {
		t.Errorf("B: SPAWN(Carol) under %d distinct seqs, want 1", seqs)
	}
	// The late joiner still holds a complete roster (its own spawn
	// included), however many copies the wire carried.
	for _, name := range []string{"Alice", "Bob", "Carol"} {
		if arrivals, _ := countSpawns(c, name); arrivals < 1 {
			t.Errorf("C: SPAWN(%s) arrivals=%d, want >=1 (complete roster)", name, arrivals)
		}
	}
}

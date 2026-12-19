package partywire

// Seeded chaos for the receiver (M6-2C-NIGHT-02 P): messages are
// delayed (reordered), dropped and duplicated under a fixed seed; a
// fresh PartySnapshot at the end must always converge the state to the
// authoritative one. A failure prints the seed and the exact operation
// trace — the minimal reproducible prefix.

import (
	"math/rand"
	"testing"
)

// chaosSequence is the deterministic message set of one party's journey.
func chaosSequence() []struct {
	label string
	msg   any
} {
	return []struct {
		label string
		msg   any
	}{
		{"roster1", PartyRoster{Type: TypeRoster, PartyID: "7", Revision: "1",
			Leader: "a", Members: []RosterMember{
				{Ref: "a", Name: "A", Online: true}, {Ref: "b", Name: "B", Online: true}}}},
		{"invite", PartyInvitation{Type: TypeInvitation, InviteID: "9",
			From: "c", FromName: "C", TTL: 60}},
		{"status2", PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "2",
			Members: []StatusMember{{Ref: "a", HealthQ: 200, Zone: "z1", Online: true}}}},
		{"joined", PartyMemberJoined{Type: TypeMemberJoined, PartyID: "7",
			Revision: "2", Subject: "c", SubjectName: "C"}},
		{"roster2", PartyRoster{Type: TypeRoster, PartyID: "7", Revision: "2",
			Leader: "a", Members: []RosterMember{
				{Ref: "a", Name: "A", Online: true}, {Ref: "b", Name: "B", Online: true},
				{Ref: "c", Name: "C", Online: true}}}},
		{"status9", PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "9",
			Members: []StatusMember{{Ref: "a", HealthQ: 50, Zone: "z1", Online: true},
				{Ref: "c", HealthQ: 128, Zone: "z2", Online: true}}}},
		{"cancelled", PartyInvitationCancelled{Type: TypeInvitationCancelled,
			InviteID: "9", Reason: "declined"}},
		{"left", PartyMemberLeft{Type: TypeMemberLeft, PartyID: "7",
			Revision: "3", Subject: "c", Reason: "left"}},
		{"roster3", PartyRoster{Type: TypeRoster, PartyID: "7", Revision: "3",
			Leader: "a", Members: []RosterMember{
				{Ref: "a", Name: "A", Online: true}, {Ref: "b", Name: "B", Online: true}}}},
	}
}

func TestReceiverChaosConvergesViaSnapshot(t *testing.T) {
	for seed := int64(1); seed <= 20; seed++ {
		rng := rand.New(rand.NewSource(seed))
		r := NewReceiver()
		seq := chaosSequence()
		final := PartySnapshot{Type: TypeSnapshot, PartyID: "7", Revision: "5",
			Leader: "b", Members: []RosterMember{
				{Ref: "a", Name: "A", Online: true}, {Ref: "b", Name: "B", Online: true}},
			Invites: []PartyInvitation{{Type: TypeInvitation, InviteID: "11",
				From: "d", FromName: "D", TTL: 30}},
			StatusSeq: "12", Status: []StatusMember{
				{Ref: "a", HealthQ: 210, Zone: "z1", Online: true}}}

		// build the chaos stream: drop some, duplicate some, shuffle
		var stream []struct {
			label string
			msg   any
		}
		var trace []string
		for _, item := range seq {
			if rng.Intn(5) == 0 {
				trace = append(trace, "drop:"+item.label)
				continue // delayed past the window: lost
			}
			stream = append(stream, item)
			if rng.Intn(4) == 0 {
				stream = append(stream, item) // duplicate delivery
				trace = append(trace, "dup:"+item.label)
			}
		}
		rng.Shuffle(len(stream), func(i, j int) { stream[i], stream[j] = stream[j], stream[i] })
		for _, item := range stream {
			wire, err := Marshal(item.msg)
			if err != nil {
				t.Fatalf("seed=%d marshal %s: %v", seed, item.label, err)
			}
			r.Apply(wire)
			trace = append(trace, "send:"+item.label)
		}
		// the reconnect snapshot always converges the state
		wire, err := Marshal(final)
		if err != nil {
			t.Fatal(err)
		}
		if out, _ := r.Apply(wire); out != Applied {
			t.Fatalf("seed=%d snapshot not applied (%v)\ntrace: %v", seed, out, trace)
		}
		trace = append(trace, "snapshot")

		roster, ok := r.Roster("7")
		if !ok || roster.Revision != "5" || len(roster.Members) != 2 ||
			roster.Leader != "b" {
			t.Fatalf("seed=%d roster = %+v ok=%v\ntrace: %v", seed, roster, ok, trace)
		}
		if got := r.Invites(); len(got) != 1 || got[0].InviteID != "11" {
			t.Fatalf("seed=%d invites = %+v\ntrace: %v", seed, got, trace)
		}
		states, seqNo, ok := r.Status("7")
		if !ok || seqNo != 12 || len(states) != 1 || states[0].HealthQ != 210 {
			t.Fatalf("seed=%d status = %+v seq=%d\ntrace: %v", seed, states, seqNo, trace)
		}
		if len(r.ResyncPending()) != 0 {
			t.Fatalf("seed=%d pending resync after the snapshot: %v\ntrace: %v",
				seed, r.ResyncPending(), trace)
		}
		t.Logf("seed=%d converged after %d deliveries", seed, len(stream)+1)
	}
}

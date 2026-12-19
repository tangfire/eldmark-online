package partywire

// The reference receiver's ordering rules (M6-2C.1d): contiguous
// revisions, composite event dedup (ONE revision carries SEVERAL
// events), latest-wins status, resync on version jumps, tombstones for
// disbanded/left parties, forward-compatible unknown fields.

import (
	"testing"
)

func mustApply(t *testing.T, r *Receiver, msg any, want Outcome) string {
	t.Helper()
	wire, err := Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	got, partyID := r.Apply(wire)
	if got != want {
		t.Fatalf("%T: outcome = %v, want %v", msg, got, want)
	}
	return partyID
}

func rosterMsg(partyID, rev, leader string, refs ...string) PartyRoster {
	members := make([]RosterMember, 0, len(refs))
	for _, ref := range refs {
		members = append(members, RosterMember{Ref: ref, Name: ref, Online: true})
	}
	return PartyRoster{Type: TypeRoster, PartyID: partyID, Revision: rev,
		Leader: leader, Members: members}
}

// Revisions: baseline, contiguous, duplicate, old and version jump.
func TestReceiverRosterOrdering(t *testing.T) {
	r := NewReceiver()

	// baseline: the first roster fixes the revision (any value)
	mustApply(t, r, rosterMsg("7", "5", "cr_a", "cr_a", "cr_b"), Applied)
	// contiguous
	mustApply(t, r, rosterMsg("7", "6", "cr_a", "cr_a", "cr_b", "cr_c"), Applied)
	// duplicate of the current revision: idempotent echo, same content
	mustApply(t, r, rosterMsg("7", "6", "cr_a", "cr_a", "cr_b", "cr_c"), Applied)
	// an OLD roster (reordered): dropped, state untouched
	mustApply(t, r, rosterMsg("7", "5", "cr_z", "cr_z"), Dropped)
	// a version jump: not applied, snapshot requested (the probe carries
	// members — an EMPTY roster is the leaver clear message, not a jump)
	if pid := mustApply(t, r, rosterMsg("7", "9", "cr_a", "cr_a"), Resync); pid != "7" {
		t.Fatalf("resync party = %q", pid)
	}
	roster, ok := r.Roster("7")
	if !ok || roster.Revision != "6" || len(roster.Members) != 3 {
		t.Fatalf("state after jump = %+v (must stay at the last good revision)", roster)
	}
	if pending := r.ResyncPending(); len(pending) != 1 || pending[0] != "7" {
		t.Fatalf("pending resync = %v", pending)
	}
	if got := r.Resyncs(); got != 1 {
		t.Fatalf("Resyncs = %d, want1 (the version jump)", got)
	}

	// the snapshot recovers and clears the flag (even from a tombstone)
	mustApply(t, r, PartySnapshot{Type: TypeSnapshot, PartyID: "7", Revision: "10",
		Leader: "cr_a", Members: []RosterMember{{Ref: "cr_a", Name: "A", Online: true}},
		StatusSeq: "0"}, Applied)
	if pending := r.ResyncPending(); len(pending) != 0 {
		t.Fatalf("snapshot did not clear the resync: %v", pending)
	}
	roster, _ = r.Roster("7")
	if roster.Revision != "10" || len(roster.Members) != 1 {
		t.Fatalf("post-snapshot roster = %+v", roster)
	}
	// a snapshot OLDER than what we hold is dropped
	mustApply(t, r, PartySnapshot{Type: TypeSnapshot, PartyID: "7", Revision: "9",
		Leader: "cr_a"}, Dropped)
}

// ONE revision can carry SEVERAL different events (a join emits
// cancellations plus member_joined); the revision alone must never dedup
// them, while a redelivered event must never double-notify.
func TestReceiverEventDedupAndSiblings(t *testing.T) {
	r := NewReceiver()
	mustApply(t, r, rosterMsg("7", "6", "cr_a", "cr_a", "cr_b"), Applied)

	// two DIFFERENT events of the same revision: both surface
	mustApply(t, r, PartyMemberLeft{Type: TypeMemberLeft, PartyID: "7",
		Revision: "7", Subject: "cr_b", Reason: "kicked"}, Applied)
	mustApply(t, r, PartyLeaderChanged{Type: TypeLeaderChanged, PartyID: "7",
		Revision: "7", Leader: "cr_a"}, Applied)
	// the exact same event redelivered: dropped
	mustApply(t, r, PartyMemberLeft{Type: TypeMemberLeft, PartyID: "7",
		Revision: "7", Subject: "cr_b", Reason: "kicked"}, Dropped)

	// the roster that follows carries the same revision (echo) and then
	// the next contiguous change
	mustApply(t, r, rosterMsg("7", "7", "cr_a", "cr_a"), Applied)
	mustApply(t, r, PartyMemberJoined{Type: TypeMemberJoined, PartyID: "7",
		Revision: "8", Subject: "cr_c", SubjectName: "C"}, Applied)

	// a stale event (revision already passed) is dropped
	mustApply(t, r, PartyMemberJoined{Type: TypeMemberJoined, PartyID: "7",
		Revision: "6", Subject: "cr_old", SubjectName: "Old"}, Dropped)

	// an event two revisions ahead: version jump → resync, not applied
	mustApply(t, r, PartyMemberJoined{Type: TypeMemberJoined, PartyID: "7",
		Revision: "10", Subject: "cr_x", SubjectName: "X"}, Resync)
	roster, _ := r.Roster("7")
	if roster.Revision != "8" {
		t.Fatalf("revision after event jump = %s, want8", roster.Revision)
	}
}

// Status: latest wins (gaps tolerated), old frames dropped, a frame for
// a party with no roster requests the snapshot instead of guessing.
func TestReceiverStatusRules(t *testing.T) {
	r := NewReceiver()

	// status BEFORE the roster → resync (never applied blind)
	mustApply(t, r, PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "3",
		Members: []StatusMember{{Ref: "cr_a"}}}, Resync)

	mustApply(t, r, rosterMsg("7", "1", "cr_a", "cr_a"), Applied)
	mustApply(t, r, PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "3",
		Members: []StatusMember{{Ref: "cr_a", HealthQ: 200}}}, Applied)
	// an OLDER frame (reordered) is dropped
	mustApply(t, r, PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "2",
		Members: []StatusMember{{Ref: "cr_a", HealthQ: 1}}}, Dropped)
	// a GAP is fine: states are self-contained, latest wins
	mustApply(t, r, PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "9",
		Members: []StatusMember{{Ref: "cr_a", HealthQ: 50}}}, Applied)
	// the same seq redelivered: dropped
	mustApply(t, r, PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "9",
		Members: []StatusMember{{Ref: "cr_a", HealthQ: 50}}}, Dropped)

	_, seq, ok := r.Status("7")
	if !ok || seq != 9 {
		t.Fatalf("seq = %d ok=%v, want9", seq, ok)
	}
	// a stale frame never overwrites a newer one
	mustApply(t, r, PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "4",
		Members: []StatusMember{{Ref: "cr_a", HealthQ: 7}}}, Dropped)
	members, seq, _ := r.Status("7")
	if seq != 9 || members[0].HealthQ != 50 {
		t.Fatalf("stale frame won: seq=%d health=%d", seq, members[0].HealthQ)
	}
}

// Invitations are keyed by id: duplicates are no-ops, a cancellation for
// an unknown id is harmless, and the pending set round-trips.
func TestReceiverInvitationLifecycle(t *testing.T) {
	r := NewReceiver()
	inv := PartyInvitation{Type: TypeInvitation, InviteID: "9",
		From: "cr_c", FromName: "Carol", TTL: 60}
	mustApply(t, r, inv, Applied)
	mustApply(t, r, inv, Dropped) // redelivered

	if got := r.Invites(); len(got) != 1 || got[0].InviteID != "9" {
		t.Fatalf("invites = %+v", got)
	}
	// cancelling an id we never saw: no-op
	mustApply(t, r, PartyInvitationCancelled{Type: TypeInvitationCancelled,
		InviteID: "404", Reason: "expired"}, Dropped)
	// the real one retires
	mustApply(t, r, PartyInvitationCancelled{Type: TypeInvitationCancelled,
		InviteID: "9", Reason: "expired"}, Applied)
	if got := r.Invites(); len(got) != 0 {
		t.Fatalf("invites after cancel = %+v", got)
	}
	mustApply(t, r, PartyInvitationCancelled{Type: TypeInvitationCancelled,
		InviteID: "9", Reason: "expired"}, Dropped) // second cancel: no-op
}

// A disbanded party becomes a tombstone: late events and status frames
// are dropped (never a resync loop), and only a snapshot revives it.
func TestReceiverTombstones(t *testing.T) {
	r := NewReceiver()
	mustApply(t, r, rosterMsg("7", "1", "cr_a", "cr_a", "cr_b"), Applied)
	mustApply(t, r, PartyDisbanded{Type: TypeDisbanded, PartyID: "7",
		Revision: "2"}, Applied)

	// late members of the dead party: dropped by the tombstone, no resync
	mustApply(t, r, PartyMemberLeft{Type: TypeMemberLeft, PartyID: "7",
		Revision: "3", Subject: "cr_b", Reason: "left"}, Dropped)
	mustApply(t, r, PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "99",
		Members: []StatusMember{{Ref: "cr_a"}}}, Dropped)
	if pending := r.ResyncPending(); len(pending) != 0 {
		t.Fatalf("tombstone caused resync: %v", pending)
	}
	if _, ok := r.Roster("7"); ok {
		t.Fatal("a disbanded party must not report a live roster")
	}
	// H4: a snapshot for the DISBANDED id is stale forever — party ids
	// are never reused, so even a newer revision cannot revive it
	mustApply(t, r, PartySnapshot{Type: TypeSnapshot, PartyID: "7", Revision: "4",
		Leader: "cr_a", Members: []RosterMember{{Ref: "cr_a", Name: "A"}}}, Dropped)
	if _, ok := r.Roster("7"); ok {
		t.Fatal("a snapshot revived the disbanded party")
	}
	// a genuinely rebuilt party arrives under a NEW id and recovers
	mustApply(t, r, PartySnapshot{Type: TypeSnapshot, PartyID: "8", Revision: "1",
		Leader: "cr_a", Members: []RosterMember{{Ref: "cr_a", Name: "A"}}}, Applied)
	if _, ok := r.Roster("8"); !ok {
		t.Fatal("the rebuilt party (new id) did not recover")
	}
}

// Forward compatibility: unknown fields inside a known message are
// ignored, unknown message types are skipped, malformed payloads are
// reported without touching state.
func TestReceiverForwardCompatibility(t *testing.T) {
	r := NewReceiver()
	// a roster from a NEWER server with an extra field
	wire := []byte(`{"type":"party_roster","party_id":"7","revision":"1","leader":"cr_a",` +
		`"members":[{"ref":"cr_a","name":"A","online":true,"shard":9}],"future_flag":true}`)
	if got, _ := r.Apply(wire); got != Applied {
		t.Fatalf("unknown fields broke the roster: %v", got)
	}
	// an unknown message type is skipped
	if got, _ := r.Apply([]byte(`{"type":"party_ping_2030","id":"1"}`)); got != Dropped {
		t.Fatalf("unknown type = %v, want dropped", got)
	}
	// malformed payloads
	if got, _ := r.Apply([]byte(`{not json`)); got != Malformed {
		t.Fatalf("garbage = %v, want malformed", got)
	}
	if got, _ := r.Apply([]byte(`{"type":"party_status"}`)); got != Malformed {
		// missing required fields (no party_id/seq) parse but are dropped… —
		// party_id "" is a Dropped by rule; seq missing also Dropped
		if got != Dropped {
			t.Fatalf("fieldless status = %v, want dropped", got)
		}
	}
}

// The full reconnect story: a fresh receiver restored from one snapshot
// ends in the same state as the long-lived one.
func TestReceiverSnapshotRecovery(t *testing.T) {
	long := NewReceiver()
	mustApply(t, long, rosterMsg("7", "4", "cr_a", "cr_a", "cr_b"), Applied)
	mustApply(t, long, PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "6",
		Members: []StatusMember{{Ref: "cr_a", HealthQ: 123, Zone: "inst-1"}}}, Applied)
	mustApply(t, long, PartyInvitation{Type: TypeInvitation, InviteID: "5",
		From: "cr_c", FromName: "Carol", TTL: 30}, Applied)

	fresh := NewReceiver()
	mustApply(t, fresh, PartySnapshot{Type: TypeSnapshot, PartyID: "7",
		Revision: "4", Leader: "cr_a",
		Members: []RosterMember{{Ref: "cr_a", Name: "A", Online: true},
			{Ref: "cr_b", Name: "B", Online: true}},
		Invites:   []PartyInvitation{{Type: TypeInvitation, InviteID: "5", From: "cr_c", FromName: "Carol", TTL: 30}},
		StatusSeq: "6",
		Status:    []StatusMember{{Ref: "cr_a", HealthQ: 123, Zone: "inst-1"}},
	}, Applied)

	a, _ := long.Roster("7")
	b, _ := fresh.Roster("7")
	if a.Revision != b.Revision || len(a.Members) != len(b.Members) || a.Leader != b.Leader {
		t.Fatalf("rosters differ:\n%+v\n%+v", a, b)
	}
	as, aseq, _ := long.Status("7")
	bs, bseq, _ := fresh.Status("7")
	if aseq != bseq || len(as) != len(bs) || as[0].HealthQ != bs[0].HealthQ {
		t.Fatalf("status differs: %d/%+v vs %d/%+v", aseq, as, bseq, bs)
	}
	if len(long.Invites()) != len(fresh.Invites()) || len(fresh.Invites()) != 1 {
		t.Fatalf("invites: %d vs %d", len(long.Invites()), len(fresh.Invites()))
	}
}

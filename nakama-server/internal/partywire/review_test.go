package partywire

import "testing"

func TestReviewDelayedInviteAfterCancel(t *testing.T) {
	r := NewReceiver()
	invite, _ := Marshal(PartyInvitation{Type: TypeInvitation, InviteID: "42", From: "cr_A", FromName: "A", TTL: 60})
	cancel, _ := Marshal(PartyInvitationCancelled{Type: TypeInvitationCancelled, InviteID: "42", Reason: "expired"})
	r.Apply(invite)
	r.Apply(cancel)
	if len(r.Invites()) != 0 {
		t.Fatal("cancel failed")
	}
	r.Apply(invite)
	if len(r.Invites()) != 0 {
		t.Fatal("late invite 42 resurrected after cancellation")
	}
}

func TestReviewStaleSnapshotAfterDisband(t *testing.T) {
	r := NewReceiver()
	members := []RosterMember{{Ref: "a", Name: "A"}, {Ref: "b", Name: "B"}}
	old, _ := Marshal(PartySnapshot{Type: TypeSnapshot, PartyID: "5", Revision: "2", Leader: "a", Members: members, StatusSeq: "0"})
	end, _ := Marshal(PartyDisbanded{Type: TypeDisbanded, PartyID: "5", Revision: "3"})
	r.Apply(old)
	r.Apply(end)
	if _, ok := r.Roster("5"); ok {
		t.Fatal("setup: still alive")
	}
	r.Apply(old)
	if _, ok := r.Roster("5"); ok {
		t.Fatal("revision 2 snapshot revived revision 3 disbanded party")
	}
}
func TestReviewStatusAfterMemberLeft(t *testing.T) {
	r := NewReceiver()
	members := []RosterMember{{Ref: "a", Name: "A"}, {Ref: "b", Name: "B"}, {Ref: "c", Name: "C"}}
	for n := 3; n >= 2; n-- {
		roster, _ := Marshal(PartyRoster{Type: TypeRoster, PartyID: "5", Revision: U64(uint64(5 - n)), Leader: "a", Members: members[:n]})
		r.Apply(roster)
	}
	stale, _ := Marshal(PartyStatus{Type: TypeStatus, PartyID: "5", Seq: "10", Members: []StatusMember{{Ref: "c", HealthQ: 100}}})
	r.Apply(stale)
	states, _, _ := r.Status("5")
	for _, s := range states {
		if s.Ref == "c" {
			t.Fatal("status accepted for departed c")
		}
	}
}

// The explicit partless snapshot clears an OLD roster and installs the
// server's invitation list (H2) — and a zero-value message is never
// involved.
func TestReviewPartylessSnapshotClearsOldRoster(t *testing.T) {
	r := NewReceiver()
	roster, _ := Marshal(PartyRoster{Type: TypeRoster, PartyID: "7", Revision: "3",
		Leader: "a", Members: []RosterMember{{Ref: "a", Name: "A"}, {Ref: "b", Name: "B"}}})
	if out, _ := r.Apply(roster); out != Applied {
		t.Fatalf("roster = %v", out)
	}
	empty := PartySnapshot{Type: TypeSnapshot, PartyID: NoPartyID, Revision: U64(0),
		Members: []RosterMember{}, Invites: []PartyInvitation{{
			Type: TypeInvitation, InviteID: "9", From: "cr_c", FromName: "C", TTL: 40}},
		Status: []StatusMember{}, StatusSeq: U64(0)}
	wire, _ := Marshal(empty)
	if out, _ := r.Apply(wire); out != Applied {
		t.Fatalf("partless snapshot = %v", out)
	}
	if _, ok := r.Roster("7"); ok {
		t.Fatal("the old roster survived the partless snapshot")
	}
	if got := r.Invites(); len(got) != 1 || got[0].InviteID != "9" {
		t.Fatalf("invites = %+v, want the server's list", got)
	}
}

// The leaver's clear message applies at revision0 — terminal for this
// receiver, not a versioned update — and late frames stay dead (H2).
func TestReviewEmptyRosterRevisionZeroClearsLeaver(t *testing.T) {
	r := NewReceiver()
	roster, _ := Marshal(PartyRoster{Type: TypeRoster, PartyID: "5", Revision: "2",
		Leader: "a", Members: []RosterMember{{Ref: "a", Name: "A"}, {Ref: "b", Name: "B"}}})
	r.Apply(roster)
	clearMsg, _ := Marshal(PartyRoster{Type: TypeRoster, PartyID: "5", Revision: "0",
		Leader: "", Members: []RosterMember{}})
	if out, _ := r.Apply(clearMsg); out != Applied {
		t.Fatalf("revision-0 clear = %v, want applied", out)
	}
	if _, ok := r.Roster("5"); ok {
		t.Fatal("the leaver still sees the roster")
	}
	lateStatus, _ := Marshal(PartyStatus{Type: TypeStatus, PartyID: "5", Seq: "99",
		Members: []StatusMember{{Ref: "a", HealthQ: 1}}})
	if out, _ := r.Apply(lateStatus); out != Dropped {
		t.Fatalf("late status after the clear = %v, want dropped", out)
	}
	lateRoster, _ := Marshal(PartyRoster{Type: TypeRoster, PartyID: "5", Revision: "9",
		Leader: "a", Members: []RosterMember{{Ref: "a", Name: "A"}}})
	if out, _ := r.Apply(lateRoster); out != Dropped {
		t.Fatalf("late roster after the clear = %v, want dropped", out)
	}
}

// The wire has no net_id: a zone switch re-labels the SAME member (by
// CharRef) instead of creating a second identity — the old protocol's
// "same net id in another zone" confusion cannot occur (H4 family).
func TestReviewZoneSwitchKeepsSingleMemberIdentity(t *testing.T) {
	r := NewReceiver()
	roster, _ := Marshal(PartyRoster{Type: TypeRoster, PartyID: "7", Revision: "1",
		Leader: "x", Members: []RosterMember{{Ref: "x", Name: "X", Online: true}}})
	r.Apply(roster)

	// he crossed into another instance: same ref, new zone, stale flag
	s1, _ := Marshal(PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "4",
		Members: []StatusMember{{Ref: "x", HealthQ: 200, Zone: "inst-2",
			Online: true, Stale: true}}})
	if out, _ := r.Apply(s1); out != Applied {
		t.Fatalf("cross-zone frame = %v", out)
	}
	states, seq, ok := r.Status("7")
	if !ok || seq != 4 || len(states) != 1 {
		t.Fatalf("states = %+v seq=%d, want exactly one member", states, seq)
	}
	if states[0].Zone != "inst-2" || !states[0].Stale {
		t.Fatalf("member = %+v, want the new instance marked stale", states[0])
	}
	// back home: still ONE member, stale cleared
	s2, _ := Marshal(PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "5",
		Members: []StatusMember{{Ref: "x", HealthQ: 210, Zone: "inst-1", Online: true}}})
	r.Apply(s2)
	states, _, _ = r.Status("7")
	if len(states) != 1 || states[0].Zone != "inst-1" || states[0].Stale {
		t.Fatalf("states after return = %+v, want one fresh member", states)
	}
}

// An invitation dropped by an authoritative snapshot is retired too: a
// delayed create that raced the snapshot cannot resurrect it (H3,
// cross-reconnect path).
func TestReviewSnapshotRetiresAbsentInvitation(t *testing.T) {
	r := NewReceiver()
	invite, _ := Marshal(PartyInvitation{Type: TypeInvitation, InviteID: "77",
		From: "cr_a", FromName: "A", TTL: 60})
	r.Apply(invite)
	// the reconnect snapshot does NOT contain77 (it was cancelled while
	// we were away): the server's list is authoritative
	snap, _ := Marshal(PartySnapshot{Type: TypeSnapshot, PartyID: NoPartyID,
		Revision: U64(0), Members: []RosterMember{}, Invites: []PartyInvitation{},
		Status: []StatusMember{}, StatusSeq: U64(0)})
	r.Apply(snap)
	if len(r.Invites()) != 0 {
		t.Fatalf("snapshot did not drop the invitation: %+v", r.Invites())
	}
	// the create that raced the snapshot arrives late
	r.Apply(invite)
	if len(r.Invites()) != 0 {
		t.Fatal("a delayed create resurrected an invitation the snapshot retired")
	}
}

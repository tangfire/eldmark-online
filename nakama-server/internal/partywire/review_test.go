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

package main

import (
	"encoding/json"
	"testing"

	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

// M6-2C-06 §2.4: the share prompt must show the sender's DISPLAY name;
// the CharRef stays the internal identity (and the fallback only when a
// name cannot be resolved).
func TestReview06ShareOfferCarriesDisplayName(t *testing.T) {
	f := newShareFixture(t)
	aRef := f.alice.CharRef
	f.holdQuest(t, "u-alice", "char-alice", "ford_captain_felled")
	_, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":"ford_captain_felled"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	f.drain(t)
	offers := f.rcv.Offers()
	if len(offers) != 1 {
		t.Fatalf("offers = %+v", offers)
	}
	if offers[0].From != aRef {
		t.Fatalf("offer from = %q, want the CharRef %q", offers[0].From, aRef)
	}
	if offers[0].FromName != "Alice" {
		t.Fatalf("offer from_name = %q, want the display name %q", offers[0].FromName, "Alice")
	}
}

// The reconnect snapshot carries the inviter's display name even when
// the receiver is partyless (only pending invitations): the CharRef is
// only the fallback for an unresolvable name.
func TestReview06SnapshotInvitationCarriesDisplayName(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)
	out, code, msg := f.call(t, rpcIDPartySnapshot, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`"}`)
	if code != 0 {
		t.Fatalf("snapshot: code=%d %s", code, msg)
	}
	var snap partywire.PartySnapshot
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatalf("snapshot payload: %v", err)
	}
	if len(snap.Invites) != 1 {
		t.Fatalf("invites = %+v, want 1", snap.Invites)
	}
	inv := snap.Invites[0]
	if inv.From != aRef {
		t.Fatalf("invite from = %q, want the CharRef %q", inv.From, aRef)
	}
	if inv.FromName != "Alice" {
		t.Fatalf("invite from_name = %q, want the display name %q", inv.FromName, "Alice")
	}
}

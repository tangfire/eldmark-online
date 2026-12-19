package partywire

// Converters: every party core event maps to exactly one wire message,
// offline/reconnect ride the status frame, and a partyless snapshot has
// nothing to restore.

import (
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
)

func TestConvertEventMapping(t *testing.T) {
	names := map[party.CharRef]string{"cr_a": "Alice", "cr_b": "Bob"}
	ttl := party.InviteTTL
	now := time.Unix(1700000000, 0)

	cases := []struct {
		ev   party.Event
		want string // wire type; "" = no message
	}{
		{party.Event{Kind: party.EventInviteCreated, Inviter: "cr_a", InviteID: 4}, TypeInvitation},
		{party.Event{Kind: party.EventInviteCancelled, InviteID: 4, Reason: party.ReasonExpired}, TypeInvitationCancelled},
		{party.Event{Kind: party.EventMemberJoined, PartyID: 3, Revision: 9, Subject: "cr_b"}, TypeMemberJoined},
		{party.Event{Kind: party.EventMemberLeft, PartyID: 3, Revision: 10, Subject: "cr_b", Reason: party.ReasonKicked}, TypeMemberLeft},
		{party.Event{Kind: party.EventLeaderChanged, PartyID: 3, Revision: 11, NewLeader: "cr_b"}, TypeLeaderChanged},
		{party.Event{Kind: party.EventPartyDisbanded, PartyID: 3, Revision: 12}, TypeDisbanded},
		// offline/reconnect have no message of their own: the status
		// frame's online flag carries them
		{party.Event{Kind: party.EventMemberOffline, PartyID: 3, Revision: 13, Subject: "cr_b"}, ""},
		{party.Event{Kind: party.EventMemberReconnected, PartyID: 3, Revision: 14, Subject: "cr_b"}, ""},
	}
	for _, tc := range cases {
		msg, ok := Event(tc.ev, names, ttl, now)
		if tc.want == "" {
			if ok {
				t.Fatalf("%v produced a message, want none", tc.ev.Kind)
			}
			continue
		}
		if !ok {
			t.Fatalf("%v produced no message", tc.ev.Kind)
			continue
		}
		wire, err := Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		env, err := DecodeEnvelope(wire)
		if err != nil || env.Type != tc.want {
			t.Fatalf("%v → type %q err=%v, want %q", tc.ev.Kind, env.Type, err, tc.want)
		}
	}
}

func TestConvertInvitationCarriesNameAndTTL(t *testing.T) {
	names := map[party.CharRef]string{"cr_a": "Alice"}
	now := time.Unix(1700000000, 0)
	// the created event has no timestamp: the countdown comes from the
	// caller's ttl (the core's60 s from NOW at emit time)
	msg, ok := Event(party.Event{Kind: party.EventInviteCreated,
		Inviter: "cr_a", InviteID: 4}, names, party.InviteTTL, now)
	if !ok {
		t.Fatal("no message")
	}
	inv := msg.(PartyInvitation)
	if inv.FromName != "Alice" || inv.TTL != 60 || inv.InviteID != "4" {
		t.Fatalf("invitation = %+v", inv)
	}
	// an unresolved name falls back to the ref itself (never empty)
	msg2 := Invitation(party.InviteSnapshot{ID: 5, Inviter: "cr_unknown",
		ExpiresAt: now.Add(10 * time.Second)}, "", now)
	if msg2.FromName != "cr_unknown" || msg2.TTL != 10 {
		t.Fatalf("fallback = %+v", msg2)
	}
}

func TestConvertSnapshotRefusesPartyless(t *testing.T) {
	if _, ok := Snapshot(party.Snapshot{InParty: false}, nil, nil, 0, time.Now()); ok {
		t.Fatal("a partyless snapshot must not be produced")
	}
	snap, ok := Snapshot(party.Snapshot{
		InParty: true,
		Party: &party.PartySnapshot{ID: 5, Revision: 3, Leader: "cr_a",
			Members: []party.MemberSnapshot{{CharRef: "cr_a", Online: true}}},
	}, map[party.CharRef]string{"cr_a": "Alice"}, nil, 0, time.Now())
	if !ok || snap.PartyID != "5" || snap.Revision != "3" || snap.StatusSeq != "0" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap.Members) != 1 || snap.Members[0].Name != "Alice" {
		t.Fatalf("members = %+v", snap.Members)
	}
}

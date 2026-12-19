package partywire

// Converters from the party core's read models (party.Snapshot,
// party.Event) to wire messages. Name resolution (CharRef → display
// name) is the caller's map — this package never reads storage, and the
// messages carry only fields the RECEIVER is allowed to see (M6-2C.1d):
// no account ids, no tickets, no internal pointers, and never a hidden
// invitation (the core only emits InviteCreated for visible ones).

import (
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
)

// Invitation builds party_invitation from one pending invite snapshot.
// An unresolved inviter name falls back to the CharRef itself (the
// client must never render an empty sender).
func Invitation(inv party.InviteSnapshot, fromName string, now time.Time) PartyInvitation {
	if fromName == "" {
		fromName = string(inv.Inviter)
	}
	return PartyInvitation{
		Type:     TypeInvitation,
		InviteID: U64(uint64(inv.ID)),
		From:     string(inv.Inviter),
		FromName: fromName,
		TTL:      TTLSeconds(inv.ExpiresAt, now),
	}
}

// InvitationCancelled builds party_invitation_cancelled.
func InvitationCancelled(id party.InviteID, reason party.Reason) PartyInvitationCancelled {
	return PartyInvitationCancelled{
		Type: TypeInvitationCancelled, InviteID: U64(uint64(id)), Reason: reason.String(),
	}
}

// Roster builds party_roster from a roster snapshot (names resolved by
// the caller; an unresolved CharRef falls back to the ref itself so the
// client always shows something non-empty).
func Roster(partyID party.PartyID, revision uint64, leader party.CharRef,
	members []party.MemberSnapshot, names map[party.CharRef]string) PartyRoster {
	out := PartyRoster{
		Type: TypeRoster, PartyID: U64(uint64(partyID)),
		Revision: U64(revision), Leader: string(leader),
		Members: make([]RosterMember, 0, len(members)),
	}
	for _, m := range members {
		name := names[m.CharRef]
		if name == "" {
			name = string(m.CharRef)
		}
		out.Members = append(out.Members, RosterMember{
			Ref: string(m.CharRef), Name: name, Online: m.Online,
		})
	}
	return out
}

// Event maps one party core event to its wire message. inviteCreated
// needs the invitation TTL countdown (the core's event carries no
// timestamp); partyEvents return ok=false for invitation-class events,
// which Invitation/InvitationCancelled build instead.
func Event(ev party.Event, names map[party.CharRef]string, inviteTTL time.Duration,
	now time.Time) (msg any, ok bool) {
	switch ev.Kind {
	case party.EventInviteCreated:
		return Invitation(party.InviteSnapshot{
			ID: ev.InviteID, Inviter: ev.Inviter, ExpiresAt: now.Add(inviteTTL),
		}, names[ev.Inviter], now), true
	case party.EventInviteCancelled:
		return InvitationCancelled(ev.InviteID, ev.Reason), true
	case party.EventMemberJoined:
		name := names[ev.Subject]
		if name == "" {
			name = string(ev.Subject)
		}
		return PartyMemberJoined{
			Type: TypeMemberJoined, PartyID: U64(uint64(ev.PartyID)),
			Revision: U64(ev.Revision), Subject: string(ev.Subject), SubjectName: name,
		}, true
	case party.EventMemberLeft:
		return PartyMemberLeft{
			Type: TypeMemberLeft, PartyID: U64(uint64(ev.PartyID)),
			Revision: U64(ev.Revision), Subject: string(ev.Subject),
			Reason: ev.Reason.String(),
		}, true
	case party.EventLeaderChanged:
		return PartyLeaderChanged{
			Type: TypeLeaderChanged, PartyID: U64(uint64(ev.PartyID)),
			Revision: U64(ev.Revision), Leader: string(ev.NewLeader),
		}, true
	case party.EventPartyDisbanded:
		return PartyDisbanded{
			Type: TypeDisbanded, PartyID: U64(uint64(ev.PartyID)),
			Revision: U64(ev.Revision),
		}, true
	default:
		// MemberOffline / MemberReconnected ride the status frame (the
		// online flag); there is no separate message for them.
		return nil, false
	}
}

// Snapshot builds the reconnect payload from the core's snapshot plus
// the freshest status frame the sender has ("" seq = none yet).
//
// A receiver WITHOUT a party still gets a valid message (M6-2C-NIGHT-02
// H2): the explicit partless snapshot carries PartyID NoPartyID, an
// authoritative EMPTY member list (so an old roster is dropped) and the
// still-pending invitations. A zero-value struct is never a success
// result.
func Snapshot(snap party.Snapshot, names map[party.CharRef]string,
	status []StatusMember, statusSeq uint64, now time.Time) PartySnapshot {
	out := PartySnapshot{
		Type:      TypeSnapshot,
		PartyID:   NoPartyID,
		Revision:  U64(0),
		Leader:    "",
		Members:   make([]RosterMember, 0),
		Invites:   make([]PartyInvitation, 0, len(snap.Invites)),
		Status:    make([]StatusMember, 0),
		StatusSeq: U64(0),
	}
	if snap.InParty && snap.Party != nil {
		out.PartyID = U64(uint64(snap.Party.ID))
		out.Revision = U64(snap.Party.Revision)
		out.Leader = string(snap.Party.Leader)
		out.Members = make([]RosterMember, 0, len(snap.Party.Members))
		for _, m := range snap.Party.Members {
			name := names[m.CharRef]
			if name == "" {
				name = string(m.CharRef)
			}
			out.Members = append(out.Members, RosterMember{
				Ref: string(m.CharRef), Name: name, Online: m.Online,
			})
		}
		out.Status = append([]StatusMember(nil), status...)
		out.StatusSeq = U64(statusSeq)
	}
	for _, inv := range snap.Invites {
		out.Invites = append(out.Invites, Invitation(inv, names[inv.Inviter], now))
	}
	return out
}

// Package party implements the pure business core of Eldmark's parties
// (SOC-06, docs/social.md sections 3, 5 and 12.4) as a single-process,
// in-memory Manager with an injectable clock.
//
// Scope (M6-2C.1): membership and invitation rules only. The package
// performs no network IO, no persistence and no text formatting: callers
// (the future Nakama RPC layer) resolve world facts into Facts before each
// call, deliver the returned Events after the call, and render the
// enumerable ErrorCodes with their own copy. See architecture/
// PARTY_MIGRATION.md for the mapping against the original implementation
// and the single-node limitations (the state lives in this process and
// dies with it).
package party

import "time"

// CharRef is the unique key of a character (e.g. "cr_ABC123"). Display
// names, temporary net ids and zone ids are never member keys; account ids
// never enter this package at all (blocks are pre-resolved into Facts by
// the caller).
type CharRef string

// PartyID and InviteID are stable, monotonically assigned identifiers.
type (
	PartyID  uint64
	InviteID uint64
)

// Rules (party_rules.gd, docs/social.md sections 3 and 12.4).
const (
	// MaxSize is the maximum number of members in one party.
	MaxSize = 5
	// InviteTTL is how long an invitation stays valid (3600 ticks at 60 Hz).
	InviteTTL = 60 * time.Second
	// OfflineGrace is how long a real disconnect keeps the seat (SOC-22).
	OfflineGrace = 300 * time.Second
	// MaxPendingPerInviter caps the invitations one character may have sent
	// (hidden ones included), like PartyRules.MAX_PENDING_PER_INVITER.
	MaxPendingPerInviter = 5
	// The invitation rate bucket: one token every two seconds, burst of three
	// (docs/social.md section 5).
	InviteRateInterval = 2 * time.Second
	InviteRateBurst    = 3
	// RequestIDTTL bounds the idempotency table; RequestIDMax bounds its size.
	// Both are swept by Expire.
	RequestIDTTL = 120 * time.Second
	RequestIDMax = 4096
	// RateStateTTL prunes idle per-character rate buckets.
	RateStateTTL = 5 * time.Minute
)

// ErrorCode is the enumerable outcome of a command. The core never formats
// copy: the integration layer maps these codes to the player's messages
// (docs/social.md section 12.4 keeps the original Spanish texts).
type ErrorCode int

const (
	// OK: the command was applied (Result.Events holds what to deliver).
	OK ErrorCode = iota
	// ErrRateLimited: the invitation bucket had no token (caller warns
	// "Invitas demasiado rápido." with its own notice throttle).
	ErrRateLimited
	// ErrTargetUnavailable: the invite target does not exist, is not in the
	// world, is of another realm, or has blocked the inviter — one single
	// code so nothing reveals which (docs/social.md section 12.4).
	ErrTargetUnavailable
	// ErrSelfInvite: inviting yourself.
	ErrSelfInvite
	// ErrInviterPartyFull: the inviter's own party is already at MaxSize.
	ErrInviterPartyFull
	// ErrTargetInOwnParty / ErrTargetInOtherParty: the target already sits
	// in the inviter's party / in another party.
	ErrTargetInOwnParty
	ErrTargetInOtherParty
	// ErrAlreadyInvited: a pending invitation from the same inviter to the
	// same target already exists (hidden ones count).
	ErrAlreadyInvited
	// ErrTooManyPending: the inviter already sent MaxPendingPerInviter.
	ErrTooManyPending
	// ErrNoInvitation: nothing to respond to — no such invitation, a hidden
	// one, or one invalidated by a block discovered at accept time. One code
	// for all three so a blocked invitee cannot be told apart.
	ErrNoInvitation
	// ErrInviteStale: the invitation's original party context no longer
	// matches (the inviter joined another party, changed party, or the
	// character no longer exists) — the invite must not drag the target
	// into a party it was never invited to.
	ErrInviteStale
	// ErrAlreadyInParty: the responder is already in a party.
	ErrAlreadyInParty
	// ErrPartyFull: the party filled up between invite and accept.
	ErrPartyFull
	// ErrNotInParty: the actor has no party (Leave, Kick, TransferLeader,
	// OnOffline, OnReconnect).
	ErrNotInParty
	// ErrNotLeader: the actor is a member but not the captain.
	ErrNotLeader
	// ErrNotMember: the kick/transfer target is not in the actor's party.
	ErrNotMember
	// ErrKickSelf: use Leave instead.
	ErrKickSelf
	// ErrAlreadyLeader: transferring command to yourself.
	ErrAlreadyLeader
	// ErrAlreadyOffline / ErrAlreadyOnline: repeated session transitions.
	ErrAlreadyOffline
	ErrAlreadyOnline
	// ErrStaleTicket: an ExpireOffline ticket whose character reconnected,
	// moved on to a newer session generation, or was already removed — the
	// late callback must not touch anything.
	ErrStaleTicket
	// ErrNotDue: ExpireOffline called before the ticket's deadline.
	ErrNotDue
	// ErrRequestConflict: the same RequestID was already used with a
	// different payload.
	ErrRequestConflict
	// ErrStaleSession: an OnOffline/OnReconnect carrying a session
	// generation older than the one currently bound to the seat — a late
	// message must not overwrite newer facts (M6-2C1A C). The command is a
	// pure no-op: no state, event, revision or counter changes.
	ErrStaleSession
	// ErrPartyMismatch: a roster command (Leave/Kick/TransferLeader) bound
	// to an expected PartyID that is no longer the actor's party — a late
	// command from an old membership must not touch the new one
	// (M6-2C1A A.3). Zero means "no expectation": operate on the current
	// party; the RPC layer should always bind the id the client displayed.
	ErrPartyMismatch
)

// String names the code for logs and tests (never shown to players as-is).
func (c ErrorCode) String() string {
	switch c {
	case OK:
		return "ok"
	case ErrRateLimited:
		return "rate_limited"
	case ErrTargetUnavailable:
		return "target_unavailable"
	case ErrSelfInvite:
		return "self_invite"
	case ErrInviterPartyFull:
		return "inviter_party_full"
	case ErrTargetInOwnParty:
		return "target_in_own_party"
	case ErrTargetInOtherParty:
		return "target_in_other_party"
	case ErrAlreadyInvited:
		return "already_invited"
	case ErrTooManyPending:
		return "too_many_pending"
	case ErrNoInvitation:
		return "no_invitation"
	case ErrInviteStale:
		return "invite_stale"
	case ErrAlreadyInParty:
		return "already_in_party"
	case ErrPartyFull:
		return "party_full"
	case ErrNotInParty:
		return "not_in_party"
	case ErrNotLeader:
		return "not_leader"
	case ErrNotMember:
		return "not_member"
	case ErrKickSelf:
		return "kick_self"
	case ErrAlreadyLeader:
		return "already_leader"
	case ErrAlreadyOffline:
		return "already_offline"
	case ErrAlreadyOnline:
		return "already_online"
	case ErrStaleTicket:
		return "stale_ticket"
	case ErrNotDue:
		return "not_due"
	case ErrRequestConflict:
		return "request_conflict"
	case ErrStaleSession:
		return "stale_session"
	case ErrPartyMismatch:
		return "party_mismatch"
	}
	return "unknown"
}

// MemberState is the connection state of a seat.
type MemberState int

const (
	// Active: the character is connected (or merely changed zone / lost its
	// chat socket — neither leaves the party).
	Active MemberState = iota
	// Offline: a real disconnect; the seat is kept for OfflineGrace.
	Offline
)

// EventKind enumerates the structured events the integration layer turns
// into PARTY_INVITATION / PARTY_ROSTER pushes and system-channel copy.
type EventKind int

const (
	EventInviteCreated EventKind = iota
	EventInviteCancelled
	EventMemberJoined
	EventMemberLeft
	EventLeaderChanged
	EventPartyDisbanded
	EventMemberOffline
	EventMemberReconnected
)

// String names the event kind for logs and tests.
func (k EventKind) String() string {
	switch k {
	case EventInviteCreated:
		return "invite_created"
	case EventInviteCancelled:
		return "invite_cancelled"
	case EventMemberJoined:
		return "member_joined"
	case EventMemberLeft:
		return "member_left"
	case EventLeaderChanged:
		return "leader_changed"
	case EventPartyDisbanded:
		return "party_disbanded"
	case EventMemberOffline:
		return "member_offline"
	case EventMemberReconnected:
		return "member_reconnected"
	}
	return "unknown"
}

// Reason qualifies EventInviteCancelled and EventMemberLeft.
type Reason int

const (
	ReasonNone Reason = iota
	// ReasonDeclined: the target declined (event goes to the inviter).
	ReasonDeclined
	// ReasonExpired: the invitation passed its TTL.
	ReasonExpired
	// ReasonJoinedParty: the invitee (EventInviteCancelled.Target) joined a
	// party, so every invitation held by them died — including the ones
	// they had received, and, when a party forms, the inviter's too.
	ReasonJoinedParty
	// ReasonPartyDisbanded: the invitation's inviter lost their party
	// because the party dissolved; sent invitations die with it (D5). The
	// other membership ends reuse their own reason (Left / Kicked /
	// OfflineExpired) so a cancel says exactly why it happened.
	ReasonPartyDisbanded
	// ReasonLeft: an active Leave.
	ReasonLeft
	// ReasonKicked: removed by the captain.
	ReasonKicked
	// ReasonOfflineExpired: the offline grace ran out.
	ReasonOfflineExpired
)

// String names the reason for logs and tests.
func (r Reason) String() string {
	switch r {
	case ReasonDeclined:
		return "declined"
	case ReasonExpired:
		return "expired"
	case ReasonJoinedParty:
		return "joined_party"
	case ReasonPartyDisbanded:
		return "party_disbanded"
	case ReasonLeft:
		return "left"
	case ReasonKicked:
		return "kicked"
	case ReasonOfflineExpired:
		return "offline_expired"
	}
	return "none"
}

// Event is one structured, copy-free notification. Recipients lists the
// characters it must reach; the integration layer skips offline recipients
// and renders the text itself. Invite events carry PartyID 0 (no party is
// involved yet); party events carry the party id and the revision the party
// reached with this change.
type Event struct {
	Kind       EventKind
	PartyID    PartyID
	Revision   uint64
	InviteID   InviteID
	Inviter    CharRef
	Target     CharRef
	Subject    CharRef // joined / left / kicked / offline / reconnected
	NewLeader  CharRef // EventLeaderChanged
	Reason     Reason
	Recipients []CharRef
}

// InviteFacts are the caller-resolved world facts for an Invite, fetched
// immediately before the call and outside the critical section. The core
// trusts them; freshness is the caller's contract (PARTY_MIGRATION section 4).
type InviteFacts struct {
	TargetExists  bool
	TargetInWorld bool
	TargetRealm   int
	InviterRealm  int
	// TargetBlocksInviter: the target's account ignores the inviter's —
	// the invitation is created hidden (docs/social.md section 9.3): the
	// inviter sees the usual success and nothing reaches the target.
	TargetBlocksInviter bool
	// InviterBlocksTarget: the inviter blocked the target — refused with
	// the unified unavailable code (the inviter knows their own block).
	InviterBlocksTarget bool
}

// RespondFacts are the caller-resolved facts for a Respond. Blocks are
// re-checked at accept time (PARTY_MIGRATION D7): a block created between
// invite and accept silences the exchange without telling either side.
type RespondFacts struct {
	InviterExists bool
	// InviterInWorld: a false value keeps the invitation (it stays valid
	// for the inviter's reconnect within its TTL, PARTY_MIGRATION D9) and
	// fails the accept with ErrNoInvitation — a transient presence gap
	// must never destroy an invitation.
	InviterInWorld bool
	ActorRealm     int
	InviterRealm   int
	// ActorBlocksInviter / InviterBlocksActor: either direction invalidates
	// the invitation (ErrNoInvitation, indistinguishable from a missing one).
	ActorBlocksInviter bool
	InviterBlocksActor bool
}

// OfflineTicket is the handle for a real disconnect's grace period. It is
// returned by OnOffline and may be handed back to ExpireOffline as a late
// timeout callback. The ticket is bound to THREE things (M6-2C1A C): the
// character, the party the seat belongs to, and this one offline episode
// (SeatID). Gen alone is not enough — session generation numbers may be
// reused after a kick/rejoin or by a different party, and a callback whose
// binding no longer matches is ErrStaleTicket even when the generation
// looks right.
type OfflineTicket struct {
	CharRef CharRef
	Gen     uint64
	PartyID PartyID // the party the seat belonged to when offline
	SeatID  uint64  // Manager-unique id of this offline episode
	DueAt   time.Time
}

// Result is what every mutating command returns. Events must be delivered
// by the caller AFTER the call returns (they are built inside the critical
// section but sent outside it) — including when Code != OK: a refused
// command still carries the lazy deadline-sweep's cleanup events (expiry,
// offline removal, succession, dissolution), which must reach their
// recipients exactly once (M6-2C1A A). Replayed means a RequestID
// idempotency hit: the original outcome is returned with no events, so
// nothing is applied twice.
type Result struct {
	Code     ErrorCode
	Events   []Event
	Replayed bool
	PartyID  PartyID       // party the command touched (0 if none)
	Revision uint64        // its revision after the command
	InviteID InviteID      // Invite only: the created invitation (OK)
	Ticket   OfflineTicket // OnOffline only
}

// MemberSnapshot is one entry of a read-only roster: value types only, no
// account ids, no names (the caller resolves names for the wire format).
type MemberSnapshot struct {
	CharRef CharRef
	Online  bool
}

// PartySnapshot is a deep copy of a party: a fresh Members slice every
// call, so a caller mutating it can never reach the Manager's state.
type PartySnapshot struct {
	ID       PartyID
	Revision uint64
	Leader   CharRef
	Members  []MemberSnapshot // arrival order (seniority), like PartyState
}

// InviteSnapshot is a read-only copy of one invitation the character holds.
type InviteSnapshot struct {
	ID        InviteID
	Inviter   CharRef
	ExpiresAt time.Time
}

// Snapshot is the read-only view of one character's party situation,
// enough for the next stage to rebuild PartyState after a reconnect.
type Snapshot struct {
	InParty bool
	// Party is nil when InParty is false.
	Party *PartySnapshot
	// Invites are the visible, pending invitations received by this
	// character, in creation order.
	Invites []InviteSnapshot
}

// Stats are the Manager's counters (mirrors the original get_stats, plus
// the session and idempotency counters of this implementation).
type Stats struct {
	PartiesCreated uint64
	// Replays counts idempotent request_id hits (the original outcome
	// re-served with NO re-delivery) — M6-2C-NIGHT-02 S.
	Replays        uint64
	PartiesCurrent int
	Invitations    uint64
	Accepted       uint64
	Declined       uint64
	Expired        uint64
	Kicks          uint64
	RateLimited    uint64
	Hidden         uint64 // invitations created hidden by a block
	Offline        uint64
	Reconnected    uint64
	PendingCurrent int
}

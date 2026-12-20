package party

import (
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"
)

// --- internal state ---------------------------------------------------------

// member is one seat of a party. The slice position in party.members IS the
// arrival order (seniority): appends go to the end, removals splice, so
// members[0] is always the earliest remaining member.
type member struct {
	charRef       CharRef
	state         MemberState
	sessionGen    uint64 // generation of the session that last touched presence
	offlineGen    uint64 // generation of the last offline episode (ticket anchor)
	offlineSeatID uint64 // Manager-unique id of the current offline episode
	offlineSince  time.Time
}

type party struct {
	id       PartyID
	members  []*member // arrival order; the leader is one of them
	leader   CharRef
	revision uint64 // starts at 1, +1 per command that changes the snapshot
}

type invite struct {
	id         InviteID
	inviter    CharRef
	target     CharRef
	ctxPartyID PartyID // the inviter's party at creation (0 = partyless)
	expiresAt  time.Time
	hidden     bool // the target's account ignores the inviter's
}

type rateState struct {
	tokens float64
	last   time.Time
}

type dedupEntry struct {
	fingerprint string
	at          time.Time
	// identifiers of the original outcome for the replayed Result
	partyID  PartyID
	revision uint64
	inviteID InviteID
	ticket   OfflineTicket
}

// Manager is the single-process party core: one short critical section
// covers every cross-party invariant (partyByMember is the single point
// that enforces "one character, at most one party"). It performs no IO:
// callers resolve world facts into Facts before each call and deliver the
// returned Events after it returns (PARTY_MIGRATION section 4).
type Manager struct {
	mu    sync.Mutex
	clock Clock

	nextPartyID  PartyID
	nextInviteID InviteID
	nextSeatID   uint64 // unique per successful OnOffline (ticket anchor)

	parties          map[PartyID]*party
	partyByMember    map[CharRef]*party
	invites          []*invite // creation order; iteration is deterministic
	pendingByInviter map[CharRef]int
	rate             map[CharRef]*rateState
	dedup            map[string]dedupEntry

	stats Stats
}

// NewManager builds an empty Manager on the given clock (RealClock when nil).
func NewManager(clock Clock) *Manager {
	if clock == nil {
		clock = RealClock{}
	}
	return &Manager{
		clock:            clock,
		nextPartyID:      1,
		nextInviteID:     1,
		parties:          map[PartyID]*party{},
		partyByMember:    map[CharRef]*party{},
		pendingByInviter: map[CharRef]int{},
		rate:             map[CharRef]*rateState{},
		dedup:            map[string]dedupEntry{},
	}
}

func (m *Manager) now() time.Time { return m.clock.Now() }

func fail(code ErrorCode) Result { return Result{Code: code} }

// failWith reports a refusal that still owes the caller cleanup events:
// the lazy deadline sweep this command performed produced cancellations,
// removals, successions or dissolutions that must reach their recipients
// exactly once even though the command itself failed (M6-2C1A A).
func failWith(code ErrorCode, evs []Event) Result {
	if len(evs) == 0 {
		return Result{Code: code}
	}
	return Result{Code: code, Events: evs}
}

// ctxOf is the party id used as an invitation's context (0 = partyless).
func (m *Manager) ctxOf(ref CharRef) PartyID {
	if p := m.partyByMember[ref]; p != nil {
		return p.id
	}
	return 0
}

func findMember(p *party, ref CharRef) *member {
	for _, mem := range p.members {
		if mem.charRef == ref {
			return mem
		}
	}
	return nil
}

func copyRefs(ms []*member) []CharRef {
	out := make([]CharRef, 0, len(ms))
	for _, mem := range ms {
		out = append(out, mem.charRef)
	}
	return out
}

func copyRefSlice(in []CharRef) []CharRef {
	out := make([]CharRef, len(in))
	copy(out, in)
	return out
}

// otherMembers is the recipient list of a state event: everyone but the
// actor it is about.
func otherMembers(p *party, self CharRef) []CharRef {
	out := make([]CharRef, 0, len(p.members))
	for _, mem := range p.members {
		if mem.charRef != self {
			out = append(out, mem.charRef)
		}
	}
	return out
}

// --- idempotency (request ids) ----------------------------------------------

func dedupKey(operator CharRef, requestID string) string {
	if requestID == "" {
		return ""
	}
	return string(operator) + "\x00" + requestID
}

// replay reports whether (operator, requestID) already SUCCEEDED within
// RequestIDTTL. A matching fingerprint replays the original identifiers
// with Replayed=true and NO events (a replay must never re-deliver); a
// different fingerprint is a caller bug (ErrRequestConflict). An entry
// past its TTL is dropped on the spot and treated as absent — the
// idempotency window closes by contract even if Expire has not run yet
// (M6-2C1A A.3). An empty requestID disables dedup. Caller holds the lock.
func (m *Manager) replay(operator CharRef, requestID, fingerprint string, now time.Time) (Result, bool) {
	key := dedupKey(operator, requestID)
	if key == "" {
		return Result{}, false
	}
	e, ok := m.dedup[key]
	if !ok {
		return Result{}, false
	}
	if now.Sub(e.at) > RequestIDTTL {
		delete(m.dedup, key)
		return Result{}, false
	}
	m.stats.Replays++ // a replay attempt reached the dedup table
	if e.fingerprint != fingerprint {
		return Result{Code: ErrRequestConflict}, true
	}
	return Result{
		Code: OK, Replayed: true, PartyID: e.partyID, Revision: e.revision,
		InviteID: e.inviteID, Ticket: e.ticket,
	}, true
}

// remember stores a successful outcome for replay. Only OK results are
// cached: a failure re-executes harmlessly (the commands are deterministic
// against the state that produced it). Caller holds the lock.
func (m *Manager) remember(operator CharRef, requestID, fingerprint string, res Result, now time.Time) {
	key := dedupKey(operator, requestID)
	if key == "" {
		return
	}
	if len(m.dedup) >= RequestIDMax {
		m.pruneDedup(now)
		if len(m.dedup) >= RequestIDMax {
			var oldestKey string
			var oldest time.Time
			first := true
			for k, e := range m.dedup {
				if first || e.at.Before(oldest) {
					oldestKey, oldest, first = k, e.at, false
				}
			}
			delete(m.dedup, oldestKey)
		}
	}
	m.dedup[key] = dedupEntry{
		fingerprint: fingerprint, at: now,
		partyID: res.PartyID, revision: res.Revision,
		inviteID: res.InviteID, ticket: res.Ticket,
	}
}

// pruneDedup drops entries past RequestIDTTL. Caller holds the lock.
func (m *Manager) pruneDedup(now time.Time) {
	for k, e := range m.dedup {
		if now.Sub(e.at) > RequestIDTTL {
			delete(m.dedup, k)
		}
	}
}

// --- invitation rate bucket --------------------------------------------------

// allowInvite takes one token of the inviter's bucket (1 per
// InviteRateInterval, burst InviteRateBurst). A fresh character starts with
// a full burst. Caller holds the lock.
func (m *Manager) allowInvite(actor CharRef, now time.Time) bool {
	r := m.rate[actor]
	if r == nil {
		r = &rateState{tokens: InviteRateBurst, last: now}
		m.rate[actor] = r
	}
	if elapsed := now.Sub(r.last); elapsed > 0 {
		r.tokens += float64(elapsed) / float64(InviteRateInterval)
		if r.tokens > InviteRateBurst {
			r.tokens = InviteRateBurst
		}
		r.last = now
	}
	if r.tokens < 1 {
		return false
	}
	r.tokens--
	return true
}

// --- invite helpers -----------------------------------------------------------

// findInvite is the pending invitation from inviter to target (hidden ones
// included — a hidden invite still blocks a duplicate, like the original).
func (m *Manager) findInvite(inviter, target CharRef) *invite {
	for _, inv := range m.invites {
		if inv.inviter == inviter && inv.target == target {
			return inv
		}
	}
	return nil
}

// findInviteByID resolves one invitation by its stable id. Respond names
// the invitation it acts on (M6-2C1A B): the id, not the pair, identifies
// which invitation a click belongs to, so a delayed accept/decline can
// never touch a replacement created after the original expired.
// InviteInviter reports WHO invited invitee under this invitation id —
// the server-side derivation for a response that omits target_ref
// (M6-2C-03 §2.1). Only an invitation actually addressed to invitee
// (and not hidden by a block) derives; anything else is "not found" so
// the caller falls through to the core's canonical ErrNoInvitation.
// Read-only: the lock is held only for the lookup.
func (m *Manager) InviteInviter(invitee CharRef, inviteID InviteID) (CharRef, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv := m.findInviteByID(inviteID)
	if inv == nil || inv.target != invitee || inv.hidden {
		return "", false
	}
	return inv.inviter, true
}

func (m *Manager) findInviteByID(id InviteID) *invite {
	if id == 0 {
		return nil
	}
	for _, inv := range m.invites {
		if inv.id == id {
			return inv
		}
	}
	return nil
}

// --- lazy deadline sweeps (M6-2C1A A) ----------------------------------------

// sweepInvitesLocked removes every invitation already past its deadline and
// returns the expiry events. Invites are stored in creation order and every
// TTL is InviteTTL, so the expired ones always form a prefix of the slice:
// the walk stops at the first live invitation (O(expired), never a full
// scan — assumes a monotone clock, which both RealClock and the test clock
// provide). Commands call this inside their own critical section so a
// deadline holds even when Expire is scheduled late; Expire is only the
// periodic backstop. Caller holds the lock.
func (m *Manager) sweepInvitesLocked(now time.Time) []Event {
	var evs []Event
	for i := 0; i < len(m.invites); {
		inv := m.invites[i]
		if now.Before(inv.expiresAt) {
			break // creation order ⇒ deadlines are monotone: the rest is live
		}
		m.removeInviteIndex(i)
		m.stats.Expired++
		recips := []CharRef{inv.inviter}
		if !inv.hidden {
			recips = append(recips, inv.target) // a hidden invite never reaches its target
		}
		evs = append(evs, Event{
			Kind: EventInviteCancelled, Reason: ReasonExpired,
			InviteID: inv.id, Inviter: inv.inviter, Target: inv.target,
			Recipients: recips,
		})
	}
	return evs
}

// sweepSeatsLocked removes the offline seats of ONE party whose grace ran
// out, through the same removeMember path as Expire (succession and
// dissolution included), and returns those events. A party holds at most
// MaxSize members, so this is O(5). Caller holds the lock.
func (m *Manager) sweepSeatsLocked(p *party, now time.Time) []Event {
	var evs []Event
	for i := 0; i < len(p.members); {
		mem := p.members[i]
		if mem.state != Offline || now.Before(mem.offlineSince.Add(OfflineGrace)) {
			i++
			continue
		}
		evs = append(evs, m.removeMember(p, mem.charRef, ReasonOfflineExpired, false)...)
		if len(p.members) == 0 || m.parties[p.id] == nil {
			break // dissolved during this removal
		}
		// the splice shifted: the same index now points at the next member
	}
	return evs
}

// removeInvite splices the invitation out and keeps the sent counter in sync.
// Caller holds the lock.
func (m *Manager) removeInvite(inv *invite) {
	for i, candidate := range m.invites {
		if candidate == inv {
			m.removeInviteIndex(i)
			return
		}
	}
}

func (m *Manager) removeInviteIndex(i int) {
	inv := m.invites[i]
	m.invites = append(m.invites[:i], m.invites[i+1:]...)
	m.pendingByInviter[inv.inviter]--
	if m.pendingByInviter[inv.inviter] <= 0 {
		delete(m.pendingByInviter, inv.inviter)
	}
}

// cancelReceived cancels every pending invitation ADDRESSED TO ref (the
// "nobody in a party holds invitations" rule). Caller holds the lock.
func (m *Manager) cancelReceived(ref CharRef, reason Reason) []Event {
	var evs []Event
	for i := 0; i < len(m.invites); {
		inv := m.invites[i]
		if inv.target == ref {
			m.removeInviteIndex(i)
			evs = append(evs, Event{
				Kind: EventInviteCancelled, Reason: reason,
				InviteID: inv.id, Inviter: inv.inviter, Target: inv.target,
				Recipients: []CharRef{ref},
			})
			continue // splice shifted: same index is the next invite
		}
		i++
	}
	return evs
}

// cancelSent cancels every pending invitation SENT BY ref: their party
// membership changed (started or ended), so the invitation's original
// context is gone (D5/D6). Caller holds the lock.
func (m *Manager) cancelSent(ref CharRef, reason Reason) []Event {
	var evs []Event
	for i := 0; i < len(m.invites); {
		inv := m.invites[i]
		if inv.inviter == ref {
			m.removeInviteIndex(i)
			evs = append(evs, Event{
				Kind: EventInviteCancelled, Reason: reason,
				InviteID: inv.id, Inviter: inv.inviter, Target: inv.target,
				Recipients: []CharRef{inv.target},
			})
			continue
		}
		i++
	}
	return evs
}

// --- commands ----------------------------------------------------------------

// Invite sends actor's invitation to target. Facts are resolved by the
// caller immediately before the call; the bucket is checked first so a
// limited attempt reveals nothing about the target (original order).
// Expired invitations are swept before the duplicate/pending checks so a
// lapsed invitation never blocks a re-invite or occupies a pending slot,
// and the inviter's party drops due offline seats before the capacity
// check so a lapsed grace never fills a slot (M6-2C1A A).
func (m *Manager) Invite(actor, target CharRef, f InviteFacts, requestID string) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	fp := "invite:" + string(target)
	if res, hit := m.replay(actor, requestID, fp, now); hit {
		return res
	}
	evs := m.sweepInvitesLocked(now)
	if !m.allowInvite(actor, now) {
		m.stats.RateLimited++
		return failWith(ErrRateLimited, evs)
	}
	// One single unavailable code for "does not exist", "not in the world",
	// "enemy realm" and "has blocked me": nothing tells the inviter which.
	if !f.TargetExists || !f.TargetInWorld || f.TargetRealm != f.InviterRealm {
		return failWith(ErrTargetUnavailable, evs)
	}
	if actor == target {
		return failWith(ErrSelfInvite, evs)
	}
	if f.InviterBlocksTarget {
		return failWith(ErrTargetUnavailable, evs)
	}
	if p := m.partyByMember[actor]; p != nil {
		evs = append(evs, m.sweepSeatsLocked(p, now)...)
		if q := m.partyByMember[actor]; q != nil && len(q.members) >= MaxSize {
			return failWith(ErrInviterPartyFull, evs)
		}
	}
	if tp := m.partyByMember[target]; tp != nil {
		if tp == m.partyByMember[actor] {
			return failWith(ErrTargetInOwnParty, evs)
		}
		return failWith(ErrTargetInOtherParty, evs)
	}
	if m.findInvite(actor, target) != nil {
		return failWith(ErrAlreadyInvited, evs)
	}
	if m.pendingByInviter[actor] >= MaxPendingPerInviter {
		return failWith(ErrTooManyPending, evs)
	}

	inv := &invite{
		id: m.nextInviteID, inviter: actor, target: target,
		ctxPartyID: m.ctxOf(actor), expiresAt: now.Add(InviteTTL),
		hidden: f.TargetBlocksInviter,
	}
	m.nextInviteID++
	m.invites = append(m.invites, inv)
	m.pendingByInviter[actor]++
	m.stats.Invitations++
	if inv.hidden {
		m.stats.Hidden++
	}

	res := Result{Code: OK, Events: evs, InviteID: inv.id}
	if !inv.hidden {
		res.Events = append(res.Events, Event{
			Kind: EventInviteCreated, InviteID: inv.id,
			Inviter: actor, Target: target, Recipients: []CharRef{target},
		})
	}
	m.remember(actor, requestID, fp, res, now)
	return res
}

// Respond accepts or declines the invitation named by inviteID (M6-2C1A
// B): the id — not the sender pair — identifies which invitation a click
// belongs to, so a delayed response can never consume a replacement
// created after the original expired. The id is part of the idempotency
// fingerprint; RequestID names the operation, InviteID names its subject.
//
// The invitation is consumed by every accept-side outcome (like the
// original, a failed accept still burns it) EXCEPT the "inviter not in
// world" one, which keeps it alive for their reconnect within the TTL.
// Decline always works: it is the target's own agency and reveals nothing.
// An invitation already past its TTL is swept before the lookup: it can
// neither be accepted nor declined, and its expiry event rides this
// result — delivered exactly once even though the command fails.
func (m *Manager) Respond(actor, inviter CharRef, inviteID InviteID, accept bool, f RespondFacts, requestID string) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	fp := "respond:" + strconv.FormatUint(uint64(inviteID), 10) + ":" + strconv.FormatBool(accept)
	if res, hit := m.replay(actor, requestID, fp, now); hit {
		return res
	}
	evs := m.sweepInvitesLocked(now)

	inv := m.findInviteByID(inviteID)
	if inv == nil || inv.target != actor || inv.inviter != inviter || inv.hidden {
		// No invitation, a hidden one (the inviter's block), a stale id or
		// an id that names a different conversation — all one silent answer.
		return failWith(ErrNoInvitation, evs)
	}
	if !accept {
		m.removeInvite(inv)
		m.stats.Declined++
		evs = append(evs, Event{
			Kind: EventInviteCancelled, Reason: ReasonDeclined,
			InviteID: inv.id, Inviter: inv.inviter, Target: inv.target,
			Recipients: []CharRef{inv.inviter},
		})
		res := Result{Code: OK, Events: evs}
		m.remember(actor, requestID, fp, res, now)
		return res
	}

	// Accept: re-validate everything the world may have changed since the
	// invitation was created (M6-2C1 §2.3), inside this one critical section.
	if !f.InviterExists {
		m.removeInvite(inv)
		return failWith(ErrInviteStale, evs)
	}
	if !f.InviterInWorld {
		// Keep the invitation: it stays valid for the inviter's reconnect
		// (D9) and a transient presence gap must not destroy it.
		return failWith(ErrNoInvitation, evs)
	}
	// From here on the invitation is consumed by every outcome.
	m.removeInvite(inv)
	// The responder's own party may hold a seat whose grace ran out: drop
	// it before judging "already in a party" so a lapsed seat never blocks
	// a fresh accept (M6-2C1A A).
	if p := m.partyByMember[actor]; p != nil {
		evs = append(evs, m.sweepSeatsLocked(p, now)...)
	}
	if f.ActorBlocksInviter || f.InviterBlocksActor {
		return failWith(ErrNoInvitation, evs) // silent: indistinguishable from "no invitation"
	}
	if m.partyByMember[actor] != nil {
		return failWith(ErrAlreadyInParty, evs)
	}
	if f.ActorRealm != f.InviterRealm {
		return failWith(ErrInviteStale, evs)
	}
	// The inviter's party may have a due seat too (capacity, succession,
	// even the inviter's own lapsed seat): sweep it, then re-read the
	// membership the context check depends on (M6-2C1A A).
	cur := m.partyByMember[inv.inviter]
	if cur != nil {
		evs = append(evs, m.sweepSeatsLocked(cur, now)...)
		cur = m.partyByMember[inv.inviter]
	}
	var curID PartyID
	if cur != nil {
		curID = cur.id
	}
	if curID != inv.ctxPartyID {
		// The inviter's membership changed since the invitation: it must
		// never drag the target into a party it was not invited to (D6).
		return failWith(ErrInviteStale, evs)
	}
	if cur != nil && len(cur.members) >= MaxSize {
		return failWith(ErrPartyFull, evs)
	}

	var p *party
	created := false
	if cur == nil {
		// The party forms on the FIRST accept: never an empty party.
		p = &party{id: m.nextPartyID, revision: 1, leader: inv.inviter}
		m.nextPartyID++
		m.parties[p.id] = p
		p.members = append(p.members, &member{charRef: inv.inviter, state: Active})
		m.partyByMember[inv.inviter] = p
		m.stats.PartiesCreated++
		created = true
	} else {
		p = cur
	}
	p.members = append(p.members, &member{charRef: actor, state: Active})
	m.partyByMember[actor] = p
	p.revision++
	m.stats.Accepted++

	// Held invitations die with a new membership: the joiner's received
	// ones always; the inviter's too when the party just formed; and the
	// sent ones of both whose membership just started (D5/D6).
	evs = append(evs, m.cancelReceived(actor, ReasonJoinedParty)...)
	if created {
		evs = append(evs, m.cancelReceived(inv.inviter, ReasonJoinedParty)...)
		evs = append(evs, m.cancelSent(inv.inviter, ReasonJoinedParty)...)
	}
	evs = append(evs, m.cancelSent(actor, ReasonJoinedParty)...)
	evs = append(evs, Event{
		Kind: EventMemberJoined, PartyID: p.id, Revision: p.revision,
		Subject: actor, Recipients: copyRefs(p.members),
	})

	res := Result{Code: OK, Events: evs, PartyID: p.id, Revision: p.revision}
	m.remember(actor, requestID, fp, res, now)
	return res
}

// Leave removes actor from their party (active departure). expectParty
// binds the command to the membership the caller believes in (0 = no
// expectation): a late leave issued against an old party can never remove
// the actor from a newer one (M6-2C1A A.3).
func (m *Manager) Leave(actor CharRef, expectParty PartyID, requestID string) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if res, hit := m.replay(actor, requestID, "leave", now); hit {
		return res
	}
	evs := m.sweepInvitesLocked(now)
	p := m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs)
	}
	if expectParty != 0 && p.id != expectParty {
		return failWith(ErrPartyMismatch, evs)
	}
	evs = append(evs, m.sweepSeatsLocked(p, now)...)
	p = m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs) // the sweep removed the actor's own lapsed seat
	}
	evs = append(evs, m.removeMember(p, actor, ReasonLeft, false)...)
	res := Result{Code: OK, Events: evs, PartyID: p.id, Revision: p.revision}
	m.remember(actor, requestID, "leave", res, now)
	return res
}

// Kick removes target from the actor's party. Only the captain may kick;
// an offline member may be kicked too (it frees the seat, D17).
// expectParty binds the command like in Leave.
func (m *Manager) Kick(actor, target CharRef, expectParty PartyID, requestID string) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	fp := "kick:" + string(target)
	if res, hit := m.replay(actor, requestID, fp, now); hit {
		return res
	}
	evs := m.sweepInvitesLocked(now)
	p := m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs)
	}
	if expectParty != 0 && p.id != expectParty {
		return failWith(ErrPartyMismatch, evs)
	}
	evs = append(evs, m.sweepSeatsLocked(p, now)...)
	p = m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs)
	}
	if p.leader != actor {
		return failWith(ErrNotLeader, evs)
	}
	if findMember(p, target) == nil {
		return failWith(ErrNotMember, evs)
	}
	if target == actor {
		return failWith(ErrKickSelf, evs)
	}
	m.stats.Kicks++
	evs = append(evs, m.removeMember(p, target, ReasonKicked, true)...)
	res := Result{Code: OK, Events: evs, PartyID: p.id, Revision: p.revision}
	m.remember(actor, requestID, fp, res, now)
	return res
}

// TransferLeader hands the captaincy to target (a member). The captain
// cannot abdicate to themselves (same answer as the original).
// expectParty binds the command like in Leave.
func (m *Manager) TransferLeader(actor, target CharRef, expectParty PartyID, requestID string) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	fp := "leader:" + string(target)
	if res, hit := m.replay(actor, requestID, fp, now); hit {
		return res
	}
	evs := m.sweepInvitesLocked(now)
	p := m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs)
	}
	if expectParty != 0 && p.id != expectParty {
		return failWith(ErrPartyMismatch, evs)
	}
	evs = append(evs, m.sweepSeatsLocked(p, now)...)
	p = m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs)
	}
	if p.leader != actor {
		return failWith(ErrNotLeader, evs)
	}
	if findMember(p, target) == nil {
		return failWith(ErrNotMember, evs)
	}
	if target == actor {
		return failWith(ErrAlreadyLeader, evs)
	}
	p.leader = target
	p.revision++
	evs = append(evs, Event{
		Kind: EventLeaderChanged, PartyID: p.id, Revision: p.revision,
		NewLeader: target, Recipients: copyRefs(p.members),
	})
	res := Result{Code: OK, Events: evs, PartyID: p.id, Revision: p.revision}
	m.remember(actor, requestID, fp, res, now)
	return res
}

// OnZoneSwitch models a zone change: it must NOT touch the party (SOC-22
// cross-zone parties). It exists as an explicit no-op so the four
// departure models of M6-2C1 §2.5 stay separately testable.
func (m *Manager) OnZoneSwitch(_ CharRef) Result {
	return Result{Code: OK}
}

// OnChatDisconnect models losing only the chat socket while the character
// stays in the world: also an explicit no-op (M6-2C1 §2.5).
func (m *Manager) OnChatDisconnect(_ CharRef) Result {
	return Result{Code: OK}
}

// OnOffline records a REAL disconnect: the seat stays reserved for
// OfflineGrace (still occupying capacity) and the returned ticket anchors
// the expiry callback to this session generation, this party and this one
// offline episode (M6-2C1A C). A notice from an OLDER session generation
// than the one bound to the seat is a pure no-op (ErrStaleSession): a late
// message must never overwrite newer facts or re-open a seat a newer
// session already restored.
func (m *Manager) OnOffline(actor CharRef, sessionGen uint64, requestID string) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	fp := "offline:" + strconv.FormatUint(sessionGen, 10)
	if res, hit := m.replay(actor, requestID, fp, now); hit {
		return res
	}
	evs := m.sweepInvitesLocked(now)
	p := m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs)
	}
	evs = append(evs, m.sweepSeatsLocked(p, now)...)
	p = m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs)
	}
	tm := findMember(p, actor)
	if tm == nil {
		return failWith(ErrNotInParty, evs) // defensive: the reverse index guarantees it
	}
	if sessionGen < tm.sessionGen {
		return failWith(ErrStaleSession, evs)
	}
	if tm.state == Offline {
		return failWith(ErrAlreadyOffline, evs)
	}
	tm.state = Offline
	tm.sessionGen = sessionGen
	tm.offlineGen = sessionGen
	tm.offlineSince = now
	m.nextSeatID++
	tm.offlineSeatID = m.nextSeatID
	p.revision++
	m.stats.Offline++
	evs = append(evs, Event{
		Kind: EventMemberOffline, PartyID: p.id, Revision: p.revision,
		Subject: actor, Recipients: otherMembers(p, actor),
	})
	res := Result{
		Code: OK, Events: evs, PartyID: p.id, Revision: p.revision,
		Ticket: OfflineTicket{
			CharRef: actor, Gen: sessionGen, PartyID: p.id,
			SeatID: m.nextSeatID, DueAt: now.Add(OfflineGrace),
		},
	}
	m.remember(actor, requestID, fp, res, now)
	return res
}

// OnReconnect restores a member from the grace period and invalidates every
// older expiry ticket for them (M6-2C1 §2.5: a late timeout must never
// remove a character that came back).
//
// Deadline discipline (M6-2C1A A): the party's due offline seats are
// swept first, so a grace that ran out is treated as a departure instead
// of a restore — even when Expire has not run yet. A notice from an older
// session generation is a pure no-op (ErrStaleSession); a NEWER generation
// rebinds the seat even while the member is already Active (the binding is
// the fact a later stale offline must not overwrite), reported as
// ErrAlreadyOnline with zero events.
func (m *Manager) OnReconnect(actor CharRef, sessionGen uint64, requestID string) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	fp := "reconnect:" + strconv.FormatUint(sessionGen, 10)
	if res, hit := m.replay(actor, requestID, fp, now); hit {
		return res
	}
	evs := m.sweepInvitesLocked(now)
	p := m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs)
	}
	evs = append(evs, m.sweepSeatsLocked(p, now)...)
	p = m.partyByMember[actor]
	if p == nil {
		return failWith(ErrNotInParty, evs) // the sweep removed the lapsed seat
	}
	tm := findMember(p, actor)
	if tm == nil {
		return failWith(ErrNotInParty, evs)
	}
	if sessionGen < tm.sessionGen {
		return failWith(ErrStaleSession, evs)
	}
	if tm.state == Active {
		if sessionGen > tm.sessionGen {
			tm.sessionGen = sessionGen // a valid new session binds even while present
		}
		return failWith(ErrAlreadyOnline, evs)
	}
	tm.state = Active
	tm.sessionGen = sessionGen
	p.revision++
	m.stats.Reconnected++
	evs = append(evs, Event{
		Kind: EventMemberReconnected, PartyID: p.id, Revision: p.revision,
		Subject: actor, Recipients: otherMembers(p, actor),
	})
	res := Result{Code: OK, Events: evs, PartyID: p.id, Revision: p.revision}
	m.remember(actor, requestID, fp, res, now)
	return res
}

// ExpireOffline is the LATE timeout callback for one offline seat. It is
// deliberately strict and performs NO sweep of its own (a callback for one
// seat may not clean up unrelated state): the ticket must name the current
// party, the current offline episode and the seat's actual deadline, and
// the member must still be offline under that episode — an old ticket, a
// kick/rejoin that reused the generation, a wrong due time or an already
// reconnected member all yield ErrStaleTicket and touch nothing
// (M6-2C1A C, M6-2C1 §2.4/§4).
func (m *Manager) ExpireOffline(ticket OfflineTicket) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if now.Before(ticket.DueAt) {
		return fail(ErrNotDue)
	}
	p := m.partyByMember[ticket.CharRef]
	if p == nil || p.id != ticket.PartyID {
		return fail(ErrStaleTicket)
	}
	tm := findMember(p, ticket.CharRef)
	if tm == nil || tm.state != Offline || tm.offlineGen != ticket.Gen ||
		tm.offlineSeatID != ticket.SeatID ||
		!ticket.DueAt.Equal(tm.offlineSince.Add(OfflineGrace)) {
		return fail(ErrStaleTicket)
	}
	evs := m.removeMember(p, ticket.CharRef, ReasonOfflineExpired, false)
	return Result{Code: OK, Events: evs, PartyID: p.id, Revision: p.revision}
}

// --- membership changes --------------------------------------------------------

// removeMember is THE membership-end path (leave, kick, offline expiry,
// dissolution): it splices the subject out, keeps the reverse index exact,
// kills the subject's sent invitations with the same reason (D5), emits
// MemberLeft to the remaining members (plus the subject when kicked), then
// either dissolves the party (<2 remain: every remaining membership ends,
// their sent invitations die too, PartyDisbanded to all of them) or
// succeeds the captaincy (earliest remaining member, original rule).
// One revision bump per call; every event carries the final revision.
// Caller holds the lock.
func (m *Manager) removeMember(p *party, subject CharRef, reason Reason, includeSubject bool) []Event {
	idx := -1
	for i, mem := range p.members {
		if mem.charRef == subject {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil // not a member (defensive; callers check first)
	}
	p.members = append(p.members[:idx], p.members[idx+1:]...)
	delete(m.partyByMember, subject)

	dissolved := len(p.members) < 2
	newLeader := CharRef("")
	successored := false
	if !dissolved && p.leader == subject {
		newLeader = p.members[0].charRef // earliest remaining member
		p.leader = newLeader
		successored = true
	}
	p.revision++

	var evs []Event
	recips := copyRefs(p.members)
	if includeSubject {
		recips = append(recips, subject)
	}
	evs = append(evs, Event{
		Kind: EventMemberLeft, PartyID: p.id, Revision: p.revision,
		Subject: subject, Reason: reason, Recipients: recips,
	})
	evs = append(evs, m.cancelSent(subject, reason)...)

	if dissolved {
		remaining := append([]*member{}, p.members...)
		for _, mem := range remaining {
			delete(m.partyByMember, mem.charRef)
		}
		for _, mem := range remaining {
			evs = append(evs, m.cancelSent(mem.charRef, ReasonPartyDisbanded)...)
		}
		evs = append(evs, Event{
			Kind: EventPartyDisbanded, PartyID: p.id, Revision: p.revision,
			Recipients: copyRefs(remaining),
		})
		delete(m.parties, p.id)
		p.members = nil
		return evs
	}
	if successored {
		evs = append(evs, Event{
			Kind: EventLeaderChanged, PartyID: p.id, Revision: p.revision,
			NewLeader: newLeader, Recipients: copyRefs(p.members),
		})
	}
	return evs
}

// --- sweep, queries -----------------------------------------------------------

// Expire is the periodic backstop that ages everything without a per-item
// goroutine (M6-2C1 §3): expired invitations, offline seats past
// OfflineGrace (treated as a leave, with succession/dissolution), the
// idempotency table and idle rate buckets. Every command ALSO enforces the
// deadlines it depends on through the same sweep helpers, so a late ticker
// cannot let a lapsed invitation or seat act (M6-2C1A A); this call just
// makes sure state that no command touched still gets reclaimed and its
// events reach the recipients. Party order is deterministic (ascending
// id). The returned events must be delivered by the caller after this call
// returns.
func (m *Manager) Expire() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	var evs []Event

	evs = append(evs, m.sweepInvitesLocked(now)...)

	ids := make([]PartyID, 0, len(m.parties))
	for id := range m.parties {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		evs = append(evs, m.sweepSeatsLocked(m.parties[id], now)...)
	}

	for k, e := range m.dedup {
		if now.Sub(e.at) > RequestIDTTL {
			delete(m.dedup, k)
		}
	}
	for k, r := range m.rate {
		if now.Sub(r.last) > RateStateTTL {
			delete(m.rate, k)
		}
	}
	return evs
}

// Snapshot returns a deep, read-only copy of the character's party
// situation: value-typed members in arrival order, the leader, the
// monotonic revision and the visible pending invitations. A caller that
// mutates the result can never reach the Manager's state (M6-2C1 §2.6).
//
// Snapshot is a PURE READ (M6-2C1A A): it never mutates state and
// therefore never produces events to deliver — nothing can be swallowed
// here. Expired invitations are filtered from the view so it agrees with
// what Respond/Invite would see; an offline seat whose grace has run out
// but that no command has swept yet is still listed (marked offline) until
// the next sweep. The integration layer treats the roster as eventually
// consistent with the next command or ticker.
func (m *Manager) Snapshot(actor CharRef) Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	var snap Snapshot
	if p := m.partyByMember[actor]; p != nil {
		snap.InParty = true
		ps := &PartySnapshot{
			ID: p.id, Revision: p.revision, Leader: p.leader,
			Members: make([]MemberSnapshot, 0, len(p.members)),
		}
		for _, mem := range p.members {
			ps.Members = append(ps.Members, MemberSnapshot{
				CharRef: mem.charRef, Online: mem.state == Active,
			})
		}
		snap.Party = ps
	}
	for _, inv := range m.invites {
		if inv.target == actor && !inv.hidden && now.Before(inv.expiresAt) {
			snap.Invites = append(snap.Invites, InviteSnapshot{
				ID: inv.id, Inviter: inv.inviter, ExpiresAt: inv.expiresAt,
			})
		}
	}
	return snap
}

// Party returns the read-only view of ONE party by id (the2 Hz status
// builder needs a roster without an actor; M6-2C-NIGHT-02 M).
func (m *Manager) Party(pid PartyID) (PartySnapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.parties[pid]
	if p == nil {
		return PartySnapshot{}, false
	}
	ps := PartySnapshot{
		ID: p.id, Revision: p.revision, Leader: p.leader,
		Members: make([]MemberSnapshot, 0, len(p.members)),
	}
	for _, mem := range p.members {
		ps.Members = append(ps.Members, MemberSnapshot{
			CharRef: mem.charRef, Online: mem.state == Active,
		})
	}
	return ps, true
}

// PartyOf returns the party a character currently belongs to (the
// heartbeat's roster sync and the share-offer membership check read it
// without an actor; M6-2C-NIGHT-02 N).
func (m *Manager) PartyOf(ref CharRef) (PartySnapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.partyByMember[ref]
	if p == nil {
		return PartySnapshot{}, false
	}
	ps := PartySnapshot{
		ID: p.id, Revision: p.revision, Leader: p.leader,
		Members: make([]MemberSnapshot, 0, len(p.members)),
	}
	for _, mem := range p.members {
		ps.Members = append(ps.Members, MemberSnapshot{
			CharRef: mem.charRef, Online: mem.state == Active,
		})
	}
	return ps, true
}

// PartyIDs lists the live parties (ascending, deterministic) for the
// status scheduler's dynamic membership.
func (m *Manager) PartyIDs() []PartyID {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]PartyID, 0, len(m.parties))
	for id := range m.parties {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// Stats returns a copy of the counters plus the live gauges.
func (m *Manager) Stats() Stats {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.stats
	s.PartiesCurrent = len(m.parties)
	s.PendingCurrent = len(m.invites)
	return s
}

// --- invariants (tests only) ---------------------------------------------------

// checkInvariants re-derives every cross-cutting invariant from the state.
// It is the assertion backbone of the concurrency tests (M6-2C1 §4).
func (m *Manager) checkInvariants() error {
	seen := map[CharRef]PartyID{}
	for id, p := range m.parties {
		if len(p.members) < 2 || len(p.members) > MaxSize {
			return fmt.Errorf("party %d has %d members, want 2..%d", id, len(p.members), MaxSize)
		}
		if p.revision == 0 {
			return fmt.Errorf("party %d has revision 0", id)
		}
		leaderFound := false
		for _, mem := range p.members {
			if mem.charRef == "" {
				return fmt.Errorf("party %d has an empty member", id)
			}
			if prev, ok := seen[mem.charRef]; ok {
				return fmt.Errorf("character %s in parties %d and %d", mem.charRef, prev, id)
			}
			seen[mem.charRef] = id
			if mem.charRef == p.leader {
				leaderFound = true
			}
			if mem.state == Offline && mem.offlineSince.IsZero() {
				return fmt.Errorf("party %d: offline member %s without offlineSince", id, mem.charRef)
			}
		}
		if !leaderFound {
			return fmt.Errorf("party %d: leader %s is not a member", id, p.leader)
		}
	}
	if len(m.partyByMember) != len(seen) {
		return fmt.Errorf("reverse index has %d entries, parties have %d members", len(m.partyByMember), len(seen))
	}
	for ref, p := range m.partyByMember {
		id, ok := seen[ref]
		if !ok || m.parties[id] != p {
			return fmt.Errorf("reverse index entry for %s points at a party that does not contain it", ref)
		}
	}

	pairs := map[[2]CharRef]InviteID{}
	pending := map[CharRef]int{}
	for _, inv := range m.invites {
		if inv.id == 0 || inv.inviter == "" || inv.target == "" {
			return fmt.Errorf("malformed invite %+v", inv)
		}
		key := [2]CharRef{inv.inviter, inv.target}
		if prev, ok := pairs[key]; ok {
			return fmt.Errorf("duplicate invite pair %v (%d and %d)", key, prev, inv.id)
		}
		pairs[key] = inv.id
		pending[inv.inviter]++
		if _, inParty := seen[inv.target]; inParty {
			return fmt.Errorf("invite %d targets %s who is in a party", inv.id, inv.target)
		}
		// The invitation's context always matches the inviter's current
		// party: membership transitions cancel their sent invitations.
		if m.ctxOf(inv.inviter) != inv.ctxPartyID {
			return fmt.Errorf("invite %d ctx=%d but inviter is in %d", inv.id, inv.ctxPartyID, m.ctxOf(inv.inviter))
		}
	}
	if len(pending) != len(m.pendingByInviter) {
		return fmt.Errorf("pendingByInviter has %d keys, invites involve %d inviters", len(m.pendingByInviter), len(pending))
	}
	for ref, n := range pending {
		if m.pendingByInviter[ref] != n {
			return fmt.Errorf("pendingByInviter[%s]=%d, want %d", ref, m.pendingByInviter[ref], n)
		}
	}
	if len(m.dedup) > RequestIDMax {
		return fmt.Errorf("dedup table has %d entries, over the %d bound", len(m.dedup), RequestIDMax)
	}
	return nil
}

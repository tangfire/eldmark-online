package party

// M6-2C.1 functional tests: the rules of architecture/PARTY_MIGRATION.md
// §1–§3 against the public API, on a fake clock (no test ever sleeps for
// the60 s invitation TTL or the300 s offline grace) with the cross-cutting
// invariant checker registered on every manager (M6-2C1 §4).

import (
	"fmt"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// --- fixtures -----------------------------------------------------------------

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

// testReqSeq keeps request ids unique across the package so a helper can
// never accidentally replay an earlier command.
var testReqSeq atomic.Int64

func nextReq(prefix string) string {
	return prefix + "-" + strconv.FormatInt(testReqSeq.Add(1), 10)
}

// newTestManager builds a Manager on a fake clock and checks every
// invariant when the test ends.
func newTestManager(t *testing.T) (*Manager, *fakeClock) {
	t.Helper()
	fc := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	m := NewManager(fc)
	t.Cleanup(func() {
		if err := m.checkInvariants(); err != nil {
			t.Errorf("invariant violated: %v", err)
		}
	})
	return m, fc
}

func inviteFacts(realm int) InviteFacts {
	return InviteFacts{TargetExists: true, TargetInWorld: true, TargetRealm: realm, InviterRealm: realm}
}

func respondFacts(realm int) RespondFacts {
	return RespondFacts{InviterExists: true, InviterInWorld: true, ActorRealm: realm, InviterRealm: realm}
}

func mustOK(t *testing.T, res Result, what string) Result {
	t.Helper()
	if res.Code != OK {
		t.Fatalf("%s: code=%s, want ok", what, res.Code)
	}
	return res
}

func mustCode(t *testing.T, res Result, want ErrorCode, what string) {
	t.Helper()
	if res.Code != want {
		t.Fatalf("%s: code=%s, want %s", what, res.Code, want)
	}
}

func join(t *testing.T, m *Manager, inviter, target CharRef) {
	t.Helper()
	// Every programmatic join steps the fake clock past the invitation
	// bucket (1 per2 s), so setup helpers can never trip the rate limit;
	// tests that care about the bucket call Invite directly.
	if fc, ok := m.clock.(*fakeClock); ok {
		fc.Advance(InviteRateInterval)
	}
	inv := mustOK(t, m.Invite(inviter, target, inviteFacts(1), nextReq("inv")),
		fmt.Sprintf("invite %s->%s", inviter, target))
	mustOK(t, m.Respond(target, inviter, inv.InviteID, true, respondFacts(1), nextReq("acc")),
		fmt.Sprintf("accept %s by %s", target, inviter))
}

func formParty(t *testing.T, m *Manager, leader CharRef, members ...CharRef) {
	t.Helper()
	for _, mem := range members {
		join(t, m, leader, mem)
	}
}

func refs(t *testing.T, m *Manager, ref CharRef) []CharRef {
	t.Helper()
	snap := m.Snapshot(ref)
	if !snap.InParty {
		return nil
	}
	out := make([]CharRef, 0, len(snap.Party.Members))
	for _, ms := range snap.Party.Members {
		out = append(out, ms.CharRef)
	}
	return out
}

func countEvents(evs []Event, kind EventKind) int {
	n := 0
	for _, ev := range evs {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

func findEvent(evs []Event, kind EventKind, reason Reason) (Event, bool) {
	for _, ev := range evs {
		if ev.Kind == kind && ev.Reason == reason {
			return ev, true
		}
	}
	return Event{}, false
}

func containsRef(list []CharRef, ref CharRef) bool {
	for _, r := range list {
		if r == ref {
			return true
		}
	}
	return false
}

// --- invitation lifecycle ------------------------------------------------------

func TestInviteAcceptFlow(t *testing.T) {
	m, _ := newTestManager(t)

	res := mustOK(t, m.Invite("cr_A", "cr_B", inviteFacts(1), nextReq("i")), "invite")
	if res.InviteID == 0 {
		t.Fatal("invite returned no id")
	}
	if len(res.Events) != 1 || res.Events[0].Kind != EventInviteCreated {
		t.Fatalf("invite events = %+v, want one created to the target", res.Events)
	}
	if len(res.Events[0].Recipients) != 1 || res.Events[0].Recipients[0] != "cr_B" {
		t.Fatalf("created recipients = %v, want [cr_B]", res.Events[0].Recipients)
	}
	if m.Stats().PendingCurrent != 1 {
		t.Fatalf("pending = %d, want1", m.Stats().PendingCurrent)
	}

	acc := mustOK(t, m.Respond("cr_B", "cr_A", res.InviteID, true, respondFacts(1), nextReq("a")), "accept")
	if acc.PartyID == 0 || acc.Revision != 2 {
		t.Fatalf("accept party=%d revision=%d, want a fresh party at revision2", acc.PartyID, acc.Revision)
	}
	if got := refs(t, m, "cr_B"); len(got) != 2 || got[0] != "cr_A" || got[1] != "cr_B" {
		t.Fatalf("members = %v, want [cr_A cr_B] in arrival order", got)
	}
	if countEvents(acc.Events, EventMemberJoined) != 1 {
		t.Fatalf("accept events = %+v, want one member_joined", acc.Events)
	}
	joined, _ := findEvent(acc.Events, EventMemberJoined, ReasonNone)
	if len(joined.Recipients) != 2 {
		t.Fatalf("member_joined recipients = %v, want both members", joined.Recipients)
	}
	snap := m.Snapshot("cr_B")
	if !snap.InParty || snap.Party.Leader != "cr_A" || snap.Party.Revision != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap.Invites) != 0 {
		t.Fatalf("accepted invite still pending: %+v", snap.Invites)
	}
	if m.Stats().PartiesCreated != 1 || m.Stats().Accepted != 1 {
		t.Fatalf("stats = %+v", m.Stats())
	}
}

func TestInviteDecline(t *testing.T) {
	m, _ := newTestManager(t)
	inv := mustOK(t, m.Invite("cr_A", "cr_B", inviteFacts(1), nextReq("i")), "invite")

	res := mustOK(t, m.Respond("cr_B", "cr_A", inv.InviteID, false, respondFacts(1), nextReq("d")), "decline")
	ev, ok := findEvent(res.Events, EventInviteCancelled, ReasonDeclined)
	if !ok || len(ev.Recipients) != 1 || ev.Recipients[0] != "cr_A" {
		t.Fatalf("decline events = %+v, want cancelled/declined to the inviter", res.Events)
	}
	if m.Stats().Declined != 1 || m.Stats().PendingCurrent != 0 {
		t.Fatalf("stats = %+v", m.Stats())
	}
	if m.Snapshot("cr_B").InParty {
		t.Fatal("decline must not create a party")
	}
	mustCode(t, m.Respond("cr_B", "cr_A", inv.InviteID, false, respondFacts(1), nextReq("d2")),
		ErrNoInvitation, "second decline")
}

func TestInviteExpiryBoundaries(t *testing.T) {
	m, fc := newTestManager(t)
	mustOK(t, m.Invite("cr_A", "cr_B", inviteFacts(1), nextReq("i")), "invite")

	fc.Advance(InviteTTL - time.Nanosecond) // one nanosecond before the TTL
	if evs := m.Expire(); len(evs) != 0 {
		t.Fatalf("expired early: %+v", evs)
	}
	if got := len(m.Snapshot("cr_B").Invites); got != 1 {
		t.Fatalf("pending before TTL = %d, want1", got)
	}

	fc.Advance(time.Nanosecond) // exactly60 s
	evs := m.Expire()
	ev, ok := findEvent(evs, EventInviteCancelled, ReasonExpired)
	if !ok {
		t.Fatalf("no expiry event at exactly the TTL: %+v", evs)
	}
	if len(ev.Recipients) != 2 || !containsRef(ev.Recipients, "cr_A") || !containsRef(ev.Recipients, "cr_B") {
		t.Fatalf("expiry recipients = %v, want inviter and visible target", ev.Recipients)
	}
	if got := len(m.Snapshot("cr_B").Invites); got != 0 {
		t.Fatalf("pending after TTL = %d, want0", got)
	}
	if m.Stats().Expired != 1 {
		t.Fatalf("stats = %+v", m.Stats())
	}
}

func TestHiddenInviteExpiryNeverReachesTarget(t *testing.T) {
	m, fc := newTestManager(t)
	f := inviteFacts(1)
	f.TargetBlocksInviter = true
	hidden := mustOK(t, m.Invite("cr_A", "cr_B", f, nextReq("i")), "hidden invite")
	if m.Stats().Hidden != 1 {
		t.Fatalf("stats = %+v", m.Stats())
	}
	if got := len(m.Snapshot("cr_B").Invites); got != 0 {
		t.Fatalf("invitee sees %d invitations, want0", got)
	}
	mustCode(t, m.Respond("cr_B", "cr_A", hidden.InviteID, true, respondFacts(1), nextReq("a")),
		ErrNoInvitation, "accept of a hidden invite")

	fc.Advance(InviteTTL)
	ev, _ := findEvent(m.Expire(), EventInviteCancelled, ReasonExpired)
	if len(ev.Recipients) != 1 || ev.Recipients[0] != "cr_A" {
		t.Fatalf("hidden expiry recipients = %v, want only the inviter", ev.Recipients)
	}
}

func TestInviteRateLimit(t *testing.T) {
	m, fc := newTestManager(t)
	for i := 0; i < InviteRateBurst; i++ {
		mustOK(t, m.Invite("cr_A", CharRef(fmt.Sprintf("cr_t%d", i)), inviteFacts(1), nextReq("i")),
			fmt.Sprintf("burst %d", i+1))
	}
	mustCode(t, m.Invite("cr_A", "cr_over", inviteFacts(1), nextReq("i")),
		ErrRateLimited, "4th invite in the burst")

	fc.Advance(InviteRateInterval) // one token refills
	mustOK(t, m.Invite("cr_A", "cr_after", inviteFacts(1), nextReq("i")), "invite after refill")

	if m.Stats().RateLimited != 1 {
		t.Fatalf("stats = %+v", m.Stats())
	}
	if m.Stats().PendingCurrent != InviteRateBurst+1 {
		t.Fatalf("pending = %d, want %d", m.Stats().PendingCurrent, InviteRateBurst+1)
	}
}

func TestInvitePendingCap(t *testing.T) {
	m, fc := newTestManager(t)
	for i := 0; i < MaxPendingPerInviter; i++ {
		fc.Advance(InviteRateInterval) // beyond the burst of3
		mustOK(t, m.Invite("cr_A", CharRef(fmt.Sprintf("cr_p%d", i)), inviteFacts(1), nextReq("i")),
			fmt.Sprintf("pending %d", i+1))
	}
	mustCode(t, m.Invite("cr_A", "cr_p5", inviteFacts(1), nextReq("i")),
		ErrTooManyPending, "6th pending")

	// a hidden invitation still occupies one of the five slots (original)
	m2, fc2 := newTestManager(t)
	for i := 0; i < MaxPendingPerInviter-1; i++ {
		fc2.Advance(InviteRateInterval)
		mustOK(t, m2.Invite("cr_A", CharRef(fmt.Sprintf("cr_q%d", i)), inviteFacts(1), nextReq("i")), "slot")
	}
	fc2.Advance(InviteRateInterval)
	f := inviteFacts(1)
	f.TargetBlocksInviter = true
	mustOK(t, m2.Invite("cr_A", "cr_hidden", f, nextReq("i")), "hidden slot")
	mustCode(t, m2.Invite("cr_A", "cr_last", inviteFacts(1), nextReq("i")),
		ErrTooManyPending, "6th pending with a hidden one")
}

func TestInviteUnifiedUnavailable(t *testing.T) {
	m, fc := newTestManager(t)
	// A refused attempt still spends a rate token (the bucket runs before
	// the target lookup, like the original), so space the probes out.
	probe := func(f InviteFacts, target CharRef) Result {
		fc.Advance(InviteRateInterval)
		return m.Invite("cr_A", target, f, nextReq("i"))
	}

	missing := inviteFacts(1)
	missing.TargetExists = false
	resMissing := probe(missing, "cr_ghost")

	offline := inviteFacts(1)
	offline.TargetInWorld = false
	resOffline := probe(offline, "cr_away")

	enemy := inviteFacts(1) // the inviter stays in realm1…
	enemy.TargetRealm = 2   // …the target is of the enemy realm
	resEnemy := probe(enemy, "cr_foe")

	blocked := inviteFacts(1)
	blocked.InviterBlocksTarget = true // I blocked them myself
	resBlocked := probe(blocked, "cr_blk")

	for name, res := range map[string]Result{
		"missing": resMissing, "offline": resOffline,
		"enemy": resEnemy, "blocked": resBlocked,
	} {
		if res.Code != ErrTargetUnavailable {
			t.Fatalf("%s: code=%s, want the unified unavailable code", name, res.Code)
		}
	}
	if m.Stats().PendingCurrent != 0 {
		t.Fatalf("a refused invite left state behind: %+v", m.Stats())
	}
	// self, party states and duplicates get their own codes
	fc.Advance(InviteRateInterval)
	mustCode(t, m.Invite("cr_A", "cr_A", inviteFacts(1), nextReq("i")),
		ErrSelfInvite, "self invite")

	formParty(t, m, "cr_A", "cr_A2") // A leads one party...
	formParty(t, m, "cr_B", "cr_C")  // ...B leads another
	fc.Advance(InviteRateInterval)
	mustCode(t, m.Invite("cr_B", "cr_C", inviteFacts(1), nextReq("i")),
		ErrTargetInOwnParty, "invite own member")
	fc.Advance(InviteRateInterval)
	mustCode(t, m.Invite("cr_A", "cr_C", inviteFacts(1), nextReq("i")),
		ErrTargetInOtherParty, "invite other party's member")

	f := inviteFacts(1)
	f.TargetBlocksInviter = true
	fc.Advance(InviteRateInterval)
	mustOK(t, m.Invite("cr_B", "cr_F", f, nextReq("i")), "first invite")
	mustCode(t, m.Invite("cr_B", "cr_F", inviteFacts(1), nextReq("i")),
		ErrAlreadyInvited, "duplicate invite (hidden counts)")

	full, _ := newTestManager(t)
	formParty(t, full, "cr_L", "cr_m1", "cr_m2", "cr_m3", "cr_m4") // leader+4 =5
	mustCode(t, full.Invite("cr_L", "cr_x", inviteFacts(1), nextReq("i")),
		ErrInviterPartyFull, "invite from a full party")
}

// --- accept-time re-validation ------------------------------------------------

func TestRespondBlockBetweenInviteAndAccept(t *testing.T) {
	m, _ := newTestManager(t)
	inv1 := mustOK(t, m.Invite("cr_A", "cr_B", inviteFacts(1), nextReq("i")), "invite")
	if got := len(m.Snapshot("cr_B").Invites); got != 1 {
		t.Fatalf("pending = %d, want1", got)
	}

	// the target starts ignoring the inviter's account before accepting
	f := respondFacts(1)
	f.ActorBlocksInviter = true
	res := m.Respond("cr_B", "cr_A", inv1.InviteID, true, f, nextReq("a"))
	mustCode(t, res, ErrNoInvitation, "accept after being blocked")
	if len(res.Events) != 0 {
		t.Fatalf("a blocked accept must be silent, got %+v", res.Events)
	}
	if got := len(m.Snapshot("cr_B").Invites); got != 0 {
		t.Fatalf("the blocked invitation survived: %d", got)
	}

	// the other direction: the inviter blocks the target mid-flight
	inv2 := mustOK(t, m.Invite("cr_C", "cr_D", inviteFacts(1), nextReq("i")), "invite2")
	f2 := respondFacts(1)
	f2.InviterBlocksActor = true
	mustCode(t, m.Respond("cr_D", "cr_C", inv2.InviteID, true, f2, nextReq("a2")),
		ErrNoInvitation, "accept after the inviter blocked me")
	if got := len(m.Snapshot("cr_D").Invites); got != 0 {
		t.Fatalf("the invitation survived a block: %d", got)
	}
}

func TestRespondAlreadyInParty(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B")

	// The public API keeps the invariant "nobody in a party still holds an
	// invitation" (joining cancels the held ones — pinned by
	// TestUnrelatedInvitesUntouched), which makes this accept-time branch
	// unreachable through the API. M6-2C1 §2.2 still requires "invitee
	// already in party" to be an explicit result, so plant the state the
	// branch must reject and pin the code (the failed accept consumes the
	// planted invitation, restoring the invariant for the cleanup check).
	p := m.partyByMember["cr_A"]
	plantedID := m.nextInviteID
	m.invites = append(m.invites, &invite{
		id: plantedID, inviter: "cr_A", target: "cr_X",
		ctxPartyID: p.id, expiresAt: m.now().Add(InviteTTL),
	})
	m.nextInviteID++
	m.pendingByInviter["cr_A"]++
	p.members = append(p.members, &member{charRef: "cr_X", state: Active})
	m.partyByMember["cr_X"] = p
	p.revision++

	mustCode(t, m.Respond("cr_X", "cr_A", plantedID, true, respondFacts(1), nextReq("a")),
		ErrAlreadyInParty, "accept while already grouped")
	// the original burns the invitation even on a failed accept
	if got := len(m.Snapshot("cr_X").Invites); got != 0 {
		t.Fatalf("invitation survived a failed accept: %d", got)
	}
	if got := refs(t, m, "cr_X"); len(got) != 3 || got[0] != "cr_A" {
		t.Fatalf("unexpected party after the refused accept: %v", got)
	}
}

func TestRespondPartyFull(t *testing.T) {
	m, fc := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B", "cr_C", "cr_D") //4 members (three invites = the burst)
	fc.Advance(InviteRateInterval)
	invE := mustOK(t, m.Invite("cr_A", "cr_E", inviteFacts(1), nextReq("i")), "invite while4")
	fc.Advance(InviteRateInterval)
	join(t, m, "cr_A", "cr_F") // a fifth joins through another invitation first

	mustCode(t, m.Respond("cr_E", "cr_A", invE.InviteID, true, respondFacts(1), nextReq("a")),
		ErrPartyFull, "accept into a full party")
	if got := len(m.Snapshot("cr_E").Invites); got != 0 {
		t.Fatalf("invitation survived the full refusal: %d", got)
	}
	if got := refs(t, m, "cr_A"); len(got) != MaxSize {
		t.Fatalf("party size = %d, want %d", len(got), MaxSize)
	}
}

func TestRespondStaleWhenInviterVanishes(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B")
	inv := mustOK(t, m.Invite("cr_A", "cr_X", inviteFacts(1), nextReq("i")), "invite")

	f := respondFacts(1)
	f.InviterExists = false // the inviter's character was deleted (M6-2A)
	mustCode(t, m.Respond("cr_X", "cr_A", inv.InviteID, true, f, nextReq("a")),
		ErrInviteStale, "accept with a vanished inviter")
	if got := len(m.Snapshot("cr_X").Invites); got != 0 {
		t.Fatalf("stale invitation survived: %d", got)
	}
	if got := refs(t, m, "cr_A"); len(got) != 2 {
		t.Fatalf("the party itself was disturbed: %v", got)
	}
}

func TestRespondKeepsInviteWhileInviterOffline(t *testing.T) {
	m, _ := newTestManager(t)
	inv := mustOK(t, m.Invite("cr_A", "cr_B", inviteFacts(1), nextReq("i")), "invite")

	f := respondFacts(1)
	f.InviterInWorld = false
	mustCode(t, m.Respond("cr_B", "cr_A", inv.InviteID, true, f, nextReq("a")),
		ErrNoInvitation, "accept while the inviter is away")
	if got := len(m.Snapshot("cr_B").Invites); got != 1 {
		t.Fatalf("a transient presence gap destroyed the invitation: %d", got)
	}

	mustOK(t, m.Respond("cr_B", "cr_A", inv.InviteID, true, respondFacts(1), nextReq("a2")),
		"accept after their reconnect")
	if got := refs(t, m, "cr_B"); len(got) != 2 {
		t.Fatalf("members = %v, want2", got)
	}
}

func TestRespondIdempotencyAndConflict(t *testing.T) {
	m, _ := newTestManager(t)
	inv := mustOK(t, m.Invite("cr_A", "cr_B", inviteFacts(1), nextReq("i")), "invite")

	req := nextReq("acc")
	first := mustOK(t, m.Respond("cr_B", "cr_A", inv.InviteID, true, respondFacts(1), req), "first accept")
	if countEvents(first.Events, EventMemberJoined) != 1 {
		t.Fatalf("first accept events = %+v", first.Events)
	}
	replay := mustOK(t, m.Respond("cr_B", "cr_A", inv.InviteID, true, respondFacts(1), req), "replay")
	if !replay.Replayed {
		t.Fatal("the repeated request was not marked as a replay")
	}
	if len(replay.Events) != 0 {
		t.Fatalf("a replay must not re-emit events: %+v", replay.Events)
	}
	if got := refs(t, m, "cr_B"); len(got) != 2 {
		t.Fatalf("replay changed the roster: %v", got)
	}
	if m.Stats().Accepted != 1 {
		t.Fatalf("stats = %+v, want exactly one accept", m.Stats())
	}
	if m.Stats().Replays != 1 {
		t.Fatalf("Replays = %d, want1 (the repeated request id)", m.Stats().Replays)
	}
	mustCode(t, m.Respond("cr_B", "cr_A", inv.InviteID, true, respondFacts(1), nextReq("acc2")),
		ErrNoInvitation, "a new request id finds the invitation consumed")

	// the same id with a different payload is a caller bug, not a replay
	inv2 := mustOK(t, m.Invite("cr_C", "cr_D", inviteFacts(1), nextReq("i2")), "invite2")
	reqC := nextReq("c")
	mustOK(t, m.Respond("cr_D", "cr_C", inv2.InviteID, true, respondFacts(1), reqC), "accept C")
	mustCode(t, m.Respond("cr_D", "cr_C", inv2.InviteID, false, respondFacts(1), reqC),
		ErrRequestConflict, "same id, different payload")
	// both replay attempts (the served one and the conflict) are counted
	if got := m.Stats().Replays; got != 2 {
		t.Fatalf("Replays = %d, want2 (served + conflict)", got)
	}
}

// --- captain, kick, transfer, dissolution -------------------------------------

func TestCaptainSuccessionOrder(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B", "cr_C", "cr_D") // A leads (senior)

	res := mustOK(t, m.Leave("cr_A", 0, nextReq("l")), "captain leaves")
	if got := refs(t, m, "cr_B"); len(got) != 3 || got[0] != "cr_B" || got[1] != "cr_C" || got[2] != "cr_D" {
		t.Fatalf("members after succession = %v, want [cr_B cr_C cr_D]", got)
	}
	ev, ok := findEvent(res.Events, EventLeaderChanged, ReasonNone)
	if !ok || ev.NewLeader != "cr_B" {
		t.Fatalf("events = %+v, want succession to the earliest remaining (cr_B)", res.Events)
	}
	if m.Snapshot("cr_B").Party.Leader != "cr_B" {
		t.Fatal("snapshot leader not updated")
	}
	mustOK(t, m.Leave("cr_C", 0, nextReq("l2")), "a non-captain leaves")
	if m.Snapshot("cr_B").Party.Leader != "cr_B" {
		t.Fatal("captaincy moved on a non-captain leave")
	}
}

func TestKickPermissionsAndDissolve(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B", "cr_C") // A captain

	mustCode(t, m.Kick("cr_B", "cr_C", 0, nextReq("k")), ErrNotLeader, "non-captain kicks")
	mustCode(t, m.Kick("cr_A", "cr_A", 0, nextReq("k")), ErrKickSelf, "captain kicks self")
	mustCode(t, m.Kick("cr_A", "cr_nobody", 0, nextReq("k")), ErrNotMember, "kick a stranger")
	mustCode(t, m.Kick("cr_ghost", "cr_B", 0, nextReq("k")), ErrNotInParty, "kick from outside")

	res := mustOK(t, m.Kick("cr_A", "cr_C", 0, nextReq("k")), "captain kicks")
	ev, ok := findEvent(res.Events, EventMemberLeft, ReasonKicked)
	if !ok || !containsRef(ev.Recipients, "cr_C") {
		t.Fatalf("events = %+v, want member_left/kicked reaching the kicked one", res.Events)
	}
	if got := refs(t, m, "cr_A"); len(got) != 2 || containsRef(got, "cr_C") {
		t.Fatalf("members after kick = %v", got)
	}
	if m.Stats().Kicks != 1 {
		t.Fatalf("stats = %+v", m.Stats())
	}

	// kicking the last companion leaves one member: the party dissolves
	res = mustOK(t, m.Kick("cr_A", "cr_B", 0, nextReq("k2")), "kick the last companion")
	if countEvents(res.Events, EventPartyDisbanded) != 1 {
		t.Fatalf("events = %+v, want party_disbanded", res.Events)
	}
	if m.Snapshot("cr_A").InParty {
		t.Fatal("a party of one must dissolve")
	}
	if m.Stats().PartiesCurrent != 0 {
		t.Fatalf("stats = %+v, want no live parties", m.Stats())
	}
}

func TestTransferLeaderRules(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B", "cr_C")

	mustCode(t, m.TransferLeader("cr_B", "cr_C", 0, nextReq("t")), ErrNotLeader, "non-captain transfers")
	mustCode(t, m.TransferLeader("cr_A", "cr_A", 0, nextReq("t")), ErrAlreadyLeader, "transfer to self")
	mustCode(t, m.TransferLeader("cr_A", "cr_stranger", 0, nextReq("t")), ErrNotMember, "transfer to a stranger")
	mustCode(t, m.TransferLeader("cr_ghost", "cr_B", 0, nextReq("t")), ErrNotInParty, "transfer from outside")

	res := mustOK(t, m.TransferLeader("cr_A", "cr_C", 0, nextReq("t")), "transfer")
	ev, _ := findEvent(res.Events, EventLeaderChanged, ReasonNone)
	if ev.NewLeader != "cr_C" || len(ev.Recipients) != 3 {
		t.Fatalf("leader event = %+v", res.Events)
	}
	if m.Snapshot("cr_A").Party.Leader != "cr_C" {
		t.Fatal("snapshot did not follow the transfer")
	}
	mustCode(t, m.Kick("cr_A", "cr_B", 0, nextReq("k")), ErrNotLeader, "the old captain kicks")
}

func TestLeaveDissolvesAndCleansIndexes(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B")

	res := mustOK(t, m.Leave("cr_A", 0, nextReq("l")), "leave the two-member party")
	if countEvents(res.Events, EventPartyDisbanded) != 1 {
		t.Fatalf("events = %+v, want dissolution", res.Events)
	}
	if m.Snapshot("cr_A").InParty || m.Snapshot("cr_B").InParty {
		t.Fatal("both characters must be partyless after the dissolution")
	}
	if m.Stats().PartiesCurrent != 0 {
		t.Fatalf("stats = %+v", m.Stats())
	}
	// the reverse index is clean: re-grouping creates a NEW party
	join(t, m, "cr_A", "cr_B")
	if m.Snapshot("cr_A").Party.ID == res.PartyID {
		t.Fatalf("rejoined the dissolved party %d", res.PartyID)
	}
}

func TestUnrelatedInvitesUntouched(t *testing.T) {
	m, fc := newTestManager(t)
	// A and C both invite X (two inviters, one target — both stay live);
	// B invites Y; X itself had invited Z.
	invAX := mustOK(t, m.Invite("cr_A", "cr_X", inviteFacts(1), nextReq("i")), "A->X")
	mustOK(t, m.Invite("cr_C", "cr_X", inviteFacts(1), nextReq("i")), "C->X")
	mustOK(t, m.Invite("cr_B", "cr_Y", inviteFacts(1), nextReq("i")), "B->Y")
	fc.Advance(InviteRateInterval) // the burst of3 is spent
	mustOK(t, m.Invite("cr_X", "cr_Z", inviteFacts(1), nextReq("i")), "X->Z")

	// X joins A's party: C's invitation to X and X's own invitation to Z
	// die with the new membership; the unrelated B->Y must not notice.
	mustOK(t, m.Respond("cr_X", "cr_A", invAX.InviteID, true, respondFacts(1), nextReq("a")), "X accepts A")

	if got := len(m.Snapshot("cr_X").Invites); got != 0 {
		t.Fatalf("X still holds %d invitations after joining", got)
	}
	if got := len(m.Snapshot("cr_Z").Invites); got != 0 {
		t.Fatalf("X's sent invitation to Z survived the join: %d", got)
	}
	if got := len(m.Snapshot("cr_Y").Invites); got != 1 {
		t.Fatalf("the unrelated B->Y invitation was disturbed: %d", got)
	}
	if got := refs(t, m, "cr_X"); len(got) != 2 || got[0] != "cr_A" {
		t.Fatalf("X's party = %v", got)
	}
}

func TestInviterLeaveInvalidatesSentInvitations(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B", "cr_C")
	inv := mustOK(t, m.Invite("cr_A", "cr_X", inviteFacts(1), nextReq("i")), "A invites X while grouped")

	res := mustOK(t, m.Leave("cr_A", 0, nextReq("l")), "inviter leaves")
	ev, ok := findEvent(res.Events, EventInviteCancelled, ReasonLeft)
	if !ok || !containsRef(ev.Recipients, "cr_X") {
		t.Fatalf("events = %+v, want X's invitation cancelled with reason left", res.Events)
	}
	if got := len(m.Snapshot("cr_X").Invites); got != 0 {
		t.Fatalf("the dead invitation survived the inviter's leave: %d", got)
	}
	mustCode(t, m.Respond("cr_X", "cr_A", inv.InviteID, true, respondFacts(1), nextReq("a")),
		ErrNoInvitation, "accept after the inviter left")
}

func TestInviterJoinInvalidatesSentInvitations(t *testing.T) {
	m, _ := newTestManager(t)
	// A is partyless and invites X, then joins C's party through another
	// invitation: X's invitation must not drag X into that new party
	// (the "old invite leaks into a new party" case, M6-2C1 §2.3).
	inv := mustOK(t, m.Invite("cr_A", "cr_X", inviteFacts(1), nextReq("i")), "A invites X while partyless")
	join(t, m, "cr_C", "cr_A") // A accepts C's invitation

	if got := len(m.Snapshot("cr_X").Invites); got != 0 {
		t.Fatalf("X's invitation survived A joining another party: %d", got)
	}
	mustCode(t, m.Respond("cr_X", "cr_A", inv.InviteID, true, respondFacts(1), nextReq("a")),
		ErrNoInvitation, "accept of the pre-join invitation")
	if got := refs(t, m, "cr_X"); got != nil {
		t.Fatalf("X joined a party it was never invited to: %v", got)
	}
}

func TestDissolveAndRebuildOldInviteCannotPollute(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B") // party P
	inv := mustOK(t, m.Invite("cr_A", "cr_X", inviteFacts(1), nextReq("i")), "invite while in P")

	// B leaves → P dissolves → A's membership ends → A's sent invitation dies
	leave := mustOK(t, m.Leave("cr_B", 0, nextReq("l")), "B leaves")
	if countEvents(leave.Events, EventPartyDisbanded) != 1 {
		t.Fatalf("events = %+v", leave.Events)
	}
	ev, ok := findEvent(leave.Events, EventInviteCancelled, ReasonPartyDisbanded)
	if !ok || !containsRef(ev.Recipients, "cr_X") {
		t.Fatalf("events = %+v, want X's invitation cancelled by the dissolution", leave.Events)
	}
	if got := len(m.Snapshot("cr_X").Invites); got != 0 {
		t.Fatalf("old invitation survived the dissolution: %d", got)
	}

	// A rebuilds a NEW party with Z
	join(t, m, "cr_A", "cr_Z")
	newID := m.Snapshot("cr_A").Party.ID

	// the old invitation cannot drag X into the new party
	mustCode(t, m.Respond("cr_X", "cr_A", inv.InviteID, true, respondFacts(1), nextReq("a")),
		ErrNoInvitation, "accept of the pre-dissolution invitation")
	if got := refs(t, m, "cr_A"); len(got) != 2 || containsRef(got, "cr_X") {
		t.Fatalf("the new party %d was polluted: %v", newID, got)
	}
	if got := len(m.Snapshot("cr_X").Invites); got != 0 {
		t.Fatalf("X holds an invitation again: %d", got)
	}
}

// --- session models --------------------------------------------------------------

func TestZoneSwitchAndChatDisconnectDoNotLeave(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B")
	before := m.Snapshot("cr_A")

	if res := m.OnZoneSwitch("cr_A"); res.Code != OK || len(res.Events) != 0 {
		t.Fatalf("zone switch = %+v, want a silent ok", res)
	}
	if res := m.OnChatDisconnect("cr_A"); res.Code != OK || len(res.Events) != 0 {
		t.Fatalf("chat disconnect = %+v, want a silent ok", res)
	}
	after := m.Snapshot("cr_A")
	if !after.InParty || after.Party.Revision != before.Party.Revision ||
		len(after.Party.Members) != len(before.Party.Members) {
		t.Fatalf("membership changed without a departure: before=%+v after=%+v", before, after)
	}
	if m.Stats().Offline != 0 {
		t.Fatalf("stats = %+v, a chat socket drop is not a real offline", m.Stats())
	}
}

func TestOfflineGraceAndReconnectAt299Seconds(t *testing.T) {
	m, fc := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B")

	off := mustOK(t, m.OnOffline("cr_B", 1, nextReq("o")), "offline")
	if off.Ticket.Gen != 1 || off.Ticket.CharRef != "cr_B" {
		t.Fatalf("ticket = %+v", off.Ticket)
	}
	if !off.Ticket.DueAt.Equal(fc.Now().Add(OfflineGrace)) {
		t.Fatalf("ticket due = %v, want now+300s", off.Ticket.DueAt)
	}
	snap := m.Snapshot("cr_B")
	if !snap.InParty || snap.Party.Members[1].Online {
		t.Fatal("the offline seat must be kept but marked offline")
	}

	fc.Advance(299 * time.Second)
	if evs := m.Expire(); countEvents(evs, EventMemberLeft) != 0 {
		t.Fatalf("the seat expired before its deadline: %+v", evs)
	}
	rec := mustOK(t, m.OnReconnect("cr_B", 2, nextReq("r")), "reconnect at299s")
	if countEvents(rec.Events, EventMemberReconnected) != 1 {
		t.Fatalf("reconnect events = %+v", rec.Events)
	}

	fc.Advance(time.Second) // the original deadline passes
	if evs := m.Expire(); countEvents(evs, EventMemberLeft) != 0 {
		t.Fatalf("a reconnected member was expired: %+v", evs)
	}
	mustCode(t, m.ExpireOffline(off.Ticket), ErrStaleTicket, "old ticket after reconnect")
	if !m.Snapshot("cr_B").InParty {
		t.Fatal("the member was removed by a stale callback")
	}
}

func TestOfflineExpiryAtExactly300Seconds(t *testing.T) {
	m, fc := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B") // two members: the expiry dissolves

	mustOK(t, m.OnOffline("cr_B", 1, nextReq("o")), "offline")
	fc.Advance(OfflineGrace - time.Nanosecond)
	if evs := m.Expire(); countEvents(evs, EventMemberLeft) != 0 {
		t.Fatalf("expired %v early", time.Nanosecond)
	}
	if m.Snapshot("cr_B").InParty == false {
		t.Fatal("the seat was lost before its deadline")
	}

	fc.Advance(time.Nanosecond) // exactly300 s
	evs := m.Expire()
	ev, ok := findEvent(evs, EventMemberLeft, ReasonOfflineExpired)
	if !ok {
		t.Fatalf("no offline-expiry leave at exactly the deadline: %+v", evs)
	}
	if containsRef(ev.Recipients, "cr_B") {
		t.Fatalf("the offline subject was addressed: %v", ev.Recipients)
	}
	if m.Snapshot("cr_B").InParty {
		t.Fatal("the expired seat still holds a place")
	}
	if countEvents(evs, EventPartyDisbanded) != 1 {
		t.Fatalf("events = %+v, want the two-member party dissolved", evs)
	}
}

func TestOfflineExpirySucceedsCaptain(t *testing.T) {
	m, fc := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B", "cr_C") // A is the captain

	mustOK(t, m.OnOffline("cr_A", 1, nextReq("o")), "captain goes offline")
	if m.Snapshot("cr_A").Party.Leader != "cr_A" {
		t.Fatal("an offline captain lost the captaincy during the grace")
	}
	fc.Advance(OfflineGrace)
	evs := m.Expire()
	ev, ok := findEvent(evs, EventLeaderChanged, ReasonNone)
	if !ok || ev.NewLeader != "cr_B" {
		t.Fatalf("events = %+v, want succession to the earliest member (cr_B)", evs)
	}
	if m.Snapshot("cr_B").Party.Leader != "cr_B" {
		t.Fatal("snapshot leader not updated after the expiry succession")
	}
}

func TestSessionTransitionsAndStaleCallbacks(t *testing.T) {
	m, fc := newTestManager(t)
	// three members: removing A's seat must leave B in a living party
	formParty(t, m, "cr_A", "cr_B", "cr_C")

	mustCode(t, m.OnOffline("cr_ghost", 1, nextReq("o")), ErrNotInParty, "offline outside a party")
	mustCode(t, m.OnReconnect("cr_ghost", 1, nextReq("r")), ErrNotInParty, "reconnect outside a party")

	first := mustOK(t, m.OnOffline("cr_A", 1, nextReq("o1")), "first offline")
	mustCode(t, m.OnOffline("cr_A", 2, nextReq("o2")), ErrAlreadyOffline, "second offline")
	if m.Stats().Offline != 1 || countEvents(first.Events, EventMemberOffline) != 1 {
		t.Fatalf("stats/events = %+v / %+v", m.Stats(), first.Events)
	}
	mustOK(t, m.OnReconnect("cr_A", 2, nextReq("r1")), "reconnect")
	mustCode(t, m.OnReconnect("cr_A", 3, nextReq("r2")), ErrAlreadyOnline, "second reconnect")
	if m.Stats().Reconnected != 1 {
		t.Fatalf("stats = %+v", m.Stats())
	}

	// an old timeout interleaved with a newer offline episode of the same seat
	oldTicket := mustOK(t, m.OnOffline("cr_A", 3, nextReq("o3")), "offline gen3").Ticket
	mustOK(t, m.OnReconnect("cr_A", 4, nextReq("r3")), "reconnect gen4")
	newTicket := mustOK(t, m.OnOffline("cr_A", 5, nextReq("o4")), "offline gen5").Ticket
	fc.Advance(OfflineGrace + time.Second)
	mustCode(t, m.ExpireOffline(oldTicket), ErrStaleTicket, "stale ticket of an older episode")
	snap := m.Snapshot("cr_A")
	if !snap.InParty || snap.Party.Members[0].Online {
		t.Fatalf("the stale callback disturbed the current episode: %+v", snap)
	}
	mustCode(t, m.ExpireOffline(newTicket), OK, "the current ticket removes the seat")
	if m.Snapshot("cr_A").InParty {
		t.Fatal("the current ticket did not remove the seat")
	}

	t2 := mustOK(t, m.OnOffline("cr_B", 1, nextReq("o5")), "B offline").Ticket
	mustCode(t, m.ExpireOffline(t2), ErrNotDue, "callback before its deadline")
	if !m.Snapshot("cr_B").InParty {
		t.Fatal("an early callback removed the seat")
	}
	fc.Advance(OfflineGrace)
	m.Expire()
	mustCode(t, m.OnReconnect("cr_B", 2, nextReq("r4")), ErrNotInParty, "reconnect after the seat expired")
}

// --- identities, snapshots, counters --------------------------------------------

func TestIdentitiesAreCharRefsAndBlocksComeFromFacts(t *testing.T) {
	m, _ := newTestManager(t)
	// Two characters that share one display name in the product are two
	// distinct CharRefs here: the core never sees a name, an account or a
	// net id (M6-2C1 §2.1, PARTY_MIGRATION D1/D2/D18).
	invT1 := mustOK(t, m.Invite("cr_A1", "cr_T1", inviteFacts(1), nextReq("i")), "invite to ref1")
	mustOK(t, m.Invite("cr_A1", "cr_T2", inviteFacts(1), nextReq("i")), "invite to ref2")
	if m.Stats().PendingCurrent != 2 {
		t.Fatalf("same-name targets collapsed: %+v", m.Stats())
	}
	// naming T1's invitation as T3 proves the id binds the TARGET too:
	// the invitation exists, but it is not addressed to the responder
	mustCode(t, m.Respond("cr_T3", "cr_A1", invT1.InviteID, true, respondFacts(1), nextReq("a")),
		ErrNoInvitation, "respond as a character nobody invited")
	mustOK(t, m.Respond("cr_T1", "cr_A1", invT1.InviteID, true, respondFacts(1), nextReq("a")), "accept as ref1")
	if got := refs(t, m, "cr_T1"); len(got) != 2 {
		t.Fatalf("T1 party = %v", got)
	}
	// Account blocks never enter the package: they arrive pre-resolved per
	// command, so a character switch on the same account simply presents a
	// different CharRef with the caller's resolved block facts.
	f := inviteFacts(1)
	f.TargetBlocksInviter = true
	mustOK(t, m.Invite("cr_A2", "cr_T4", f, nextReq("i")), "blocked invite after a character switch")
	if got := len(m.Snapshot("cr_T4").Invites); got != 0 {
		t.Fatalf("a resolved block fact was ignored: %d", got)
	}
}

func TestSnapshotIsolation(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B", "cr_C")
	// The roster view: an in-party character never holds invitations (the
	// invariant), so the two views are pinned on two characters.
	snap := m.Snapshot("cr_A")
	if snap.Party == nil || len(snap.Party.Members) != 3 || len(snap.Invites) != 0 {
		t.Fatalf("snapshot = %+v", snap)
	}
	// the invite view of a partyless character
	mustOK(t, m.Invite("cr_D", "cr_E", inviteFacts(1), nextReq("i")), "pending invite")
	invSnap := m.Snapshot("cr_E")
	if invSnap.InParty || len(invSnap.Invites) != 1 {
		t.Fatalf("invite snapshot = %+v", invSnap)
	}

	// a hostile caller mutates everything it received
	snap.Party.Leader = "cr_HACK"
	snap.Party.Revision = 999
	snap.Party.Members[0].CharRef = "cr_HACK"
	snap.Party.Members[0].Online = false
	snap.Party.Members = append(snap.Party.Members, MemberSnapshot{CharRef: "cr_INTRUDER"})
	invSnap.Invites[0].Inviter = "cr_HACK"
	invSnap.Invites = append(invSnap.Invites, InviteSnapshot{ID: 999})

	again := m.Snapshot("cr_A")
	if again.Party.Leader != "cr_A" || len(again.Party.Members) != 3 {
		t.Fatalf("the caller reached internal party state: %+v", again.Party)
	}
	if again.Party.Members[0].CharRef != "cr_A" || !again.Party.Members[0].Online {
		t.Fatalf("member state mutated: %+v", again.Party.Members)
	}
	againInv := m.Snapshot("cr_E")
	if len(againInv.Invites) != 1 || againInv.Invites[0].Inviter != "cr_D" {
		t.Fatalf("invites mutated: %+v", againInv.Invites)
	}
	third := m.Snapshot("cr_A")
	third.Party.Members[1].CharRef = "cr_X"
	if m.Snapshot("cr_A").Party.Members[1].CharRef != "cr_B" {
		t.Fatal("snapshot slices alias each other")
	}
}

func TestStatsCounters(t *testing.T) {
	m, fc := newTestManager(t)
	formParty(t, m, "cr_A", "cr_B") // A leads {A,B}: one invitation, one accept
	invC := mustOK(t, m.Invite("cr_A", "cr_C", inviteFacts(1), nextReq("i")), "invite")
	mustOK(t, m.Respond("cr_C", "cr_A", invC.InviteID, false, respondFacts(1), nextReq("d")), "decline")
	f := inviteFacts(1)
	f.TargetBlocksInviter = true
	mustOK(t, m.Invite("cr_A", "cr_D", f, nextReq("i")), "hidden")
	fc.Advance(InviteRateInterval) // the burst of3 is spent
	mustOK(t, m.Invite("cr_A", "cr_E", inviteFacts(1), nextReq("i")), "another invite")

	// a second, unrelated party takes the kick: kicking inside {A,B} would
	// dissolve it and cancel A's pending invitations before the sweep.
	formParty(t, m, "cr_F", "cr_G", "cr_H")
	mustOK(t, m.Kick("cr_F", "cr_H", 0, nextReq("k")), "kick")

	fc.Advance(InviteTTL)
	evs := m.Expire() // the hidden and the plain invitation expire
	if n := countEvents(evs, EventInviteCancelled); n != 2 {
		t.Fatalf("expiry events = %d (%+v), want2", n, evs)
	}

	s := m.Stats()
	if s.PartiesCreated != 2 || s.Accepted != 3 || s.Declined != 1 ||
		s.Hidden != 1 || s.Kicks != 1 || s.Expired != 2 || s.Invitations != 6 {
		t.Fatalf("stats = %+v", s)
	}
	if s.PartiesCurrent != 2 || s.PendingCurrent != 0 {
		t.Fatalf("gauges = %+v", s)
	}
}

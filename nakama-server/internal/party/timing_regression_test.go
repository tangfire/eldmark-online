package party

// M6-2C.1a timing regressions (M6-2C1A appendix): five cases reproduced
// against the M6-2C.1 baseline (dac759c) where a business deadline that had
// already passed was still honoured because only Expire() enforced it, a
// delayed first click named no invitation id, and a reused session
// generation let an old timeout ticket remove a fresh seat.
//
// RED RUN: written against the baseline API (Respond without an InviteID)
// so the five counter-examples fail exactly as documented in M6-2C1A
// section 2. After the fix the calls carry the real invitation ids and
// these tests become the permanent regression suite.

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// The invitation is exactly60 s old and no Expire() has run: the accept
// must still refuse it (59.999 s is valid — pinned in
// TestInviteExpiryBoundaries), and the lazy cleanup's expiry event must be
// delivered exactly once even though the command itself failed.
func TestReviewAcceptAtDeadline(t *testing.T) {
	m, c := newTestManager(t)
	inv := mustOK(t, m.Invite("A", "B", inviteFacts(1), "i"), "invite")
	c.Advance(60 * time.Second)
	r := m.Respond("B", "A", inv.InviteID, true, respondFacts(1), "yes")
	if r.Code == OK || m.Snapshot("B").InParty {
		t.Fatalf("expired invite accepted: code=%v inParty=%v", r.Code, m.Snapshot("B").InParty)
	}
	// the lazy cleanup's expiry event rides the refused command…
	if ev, ok := findEvent(r.Events, EventInviteCancelled, ReasonExpired); !ok ||
		ev.InviteID != inv.InviteID || len(ev.Recipients) != 2 {
		t.Fatalf("refused accept events = %+v, want the one expiry event", r.Events)
	}
	// …and is delivered exactly once: a later sweep has nothing left
	if evs := m.Expire(); len(evs) != 0 {
		t.Fatalf("the expiry event was delivered twice: %+v", evs)
	}
	if got := m.Stats().Expired; got != 1 {
		t.Fatalf("expired counter = %d, want1", got)
	}
}

// The offline seat is exactly300 s old and no Expire() has run: the
// reconnect must not revive it (299 s reconnects — pinned in
// TestOfflineGraceAndReconnectAt299Seconds).
func TestReviewReconnectAtDeadline(t *testing.T) {
	m, c := newTestManager(t)
	formParty(t, m, "A", "B")
	mustOK(t, m.OnOffline("B", 1, "off"), "offline")
	c.Advance(300 * time.Second)
	r := m.OnReconnect("B", 2, "online")
	m.Expire()
	if r.Code == OK || m.Snapshot("B").InParty {
		t.Fatalf("late reconnect: code=%v after sweep inParty=%v", r.Code, m.Snapshot("B").InParty)
	}
}

// A delayed disconnect notice from session generation1 arrives after
// generation2 reconnected: it must be a no-op (no state, event, revision or
// counter change), not a fresh offline episode that expires the seat five
// minutes later.
func TestReviewLateDisconnect(t *testing.T) {
	m, c := newTestManager(t)
	formParty(t, m, "A", "B")
	mustOK(t, m.OnOffline("B", 1, "off"), "offline")
	mustOK(t, m.OnReconnect("B", 2, "online"), "online")
	r := m.OnOffline("B", 1, "delayed")
	c.Advance(300 * time.Second)
	m.Expire()
	if !m.Snapshot("B").InParty {
		t.Fatalf("old disconnect accepted code=%v, removed reconnected player", r.Code)
	}
}

// Invitation1 expires, a replacement invitation2 is created for the same
// pair, and invitation1's first click arrives afterwards. The response
// names its invitation by id (M6-2C1A B): the late accept must neither
// succeed nor consume invitation2, while a click naming invitation2 still
// works.
func TestReviewOldResponse(t *testing.T) {
	m, c := newTestManager(t)
	old := mustOK(t, m.Invite("A", "B", inviteFacts(1), "i1"), "invite")
	c.Advance(60 * time.Second)
	m.Expire()
	fresh := mustOK(t, m.Invite("A", "B", inviteFacts(1), "i2"), "invite")
	r := m.Respond("B", "A", old.InviteID, true, respondFacts(1), "delayed-first-click")
	if r.Code == OK {
		t.Fatalf("old click cannot name invite %d; accepted replacement %d; inParty=%v",
			old.InviteID, fresh.InviteID, m.Snapshot("B").InParty)
	}
	if m.Snapshot("B").InParty {
		t.Fatalf("the late accept dragged B into a party (invite %d)", old.InviteID)
	}
	if got := len(m.Snapshot("B").Invites); got != 1 {
		t.Fatalf("the late accept disturbed the replacement: %d pending, want1", got)
	}
	// the replacement invitation is still the target's to act on
	mustOK(t, m.Respond("B", "A", fresh.InviteID, true, respondFacts(1), "fresh-click"),
		"accept with the current invitation id")
	if got := refs(t, m, "B"); len(got) != 2 {
		t.Fatalf("members = %v, want [A B]", got)
	}
	// the same late click against an id that never existed is also refused
	mustCode(t, m.Respond("C", "A", old.InviteID, true, respondFacts(1), "stranger-click"),
		ErrNoInvitation, "respond as a character the invitation was not addressed to")
}

// B leaves one party, joins another, goes offline again with the SAME
// session generation number, and the first membership's timeout ticket
// arrives late: it must not remove B from the new party ~200 s before the
// new seat's own deadline.
func TestReviewReusedGenerationAfterRejoin(t *testing.T) {
	m, c := newTestManager(t)
	formParty(t, m, "A", "B")
	old := mustOK(t, m.OnOffline("B", 1, "off1"), "offline")
	c.Advance(200 * time.Second)
	mustOK(t, m.Kick("A", "B", 0, "kick"), "remove former member")
	formParty(t, m, "C", "B")
	current := mustOK(t, m.OnOffline("B", 1, "off2"), "new membership first offline")
	c.Advance(old.Ticket.DueAt.Sub(c.Now()))
	if !c.Now().Before(current.Ticket.DueAt) {
		t.Fatal("setup error")
	}
	r := m.ExpireOffline(old.Ticket)
	if !m.Snapshot("B").InParty {
		t.Fatalf("old ticket removed new membership %v early: code=%v",
			current.Ticket.DueAt.Sub(c.Now()), r.Code)
	}
}

// --- deadline vs sweep ordering (M6-2C1A A) ----------------------------------

// The invitation deadline under BOTH sweep orders (command-triggered lazy
// cleanup first, or the periodic Expire first) at -1 ns, exactly, and
// +1 ns: the outcomes must be indistinguishable, and the expiry event must
// be delivered exactly once no matter which call produced it.
func TestReviewInviteDeadlineSweepOrders(t *testing.T) {
	for _, delta := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
		for _, order := range []string{"command-first", "expire-first"} {
			t.Run(fmt.Sprintf("%dns/%s", delta.Nanoseconds(), order), func(t *testing.T) {
				m, c := newTestManager(t)
				inv := mustOK(t, m.Invite("A", "B", inviteFacts(1), "i"), "invite")
				c.Advance(InviteTTL + delta)

				var cmd, sweep []Event
				respond := func() {
					r := m.Respond("B", "A", inv.InviteID, true, respondFacts(1), "yes")
					cmd = r.Events
					if delta < 0 {
						mustOK(t, r, "accept one nanosecond before the deadline")
					} else {
						mustCode(t, r, ErrNoInvitation, "accept at/past the deadline")
					}
				}
				if order == "command-first" {
					respond()
					sweep = m.Expire()
				} else {
					sweep = m.Expire()
					respond()
				}

				expired := countEvents(cmd, EventInviteCancelled) + countEvents(sweep, EventInviteCancelled)
				if delta < 0 {
					if expired != 0 {
						t.Fatalf("a live invitation expired: cmd=%+v sweep=%+v", cmd, sweep)
					}
					if got := refs(t, m, "B"); len(got) != 2 {
						t.Fatalf("members = %v, want the accepted pair", got)
					}
					return
				}
				if expired != 1 {
					t.Fatalf("expiry events = %d (cmd=%+v sweep=%+v), want exactly1",
						expired, cmd, sweep)
				}
				if got := m.Stats().Expired; got != 1 {
					t.Fatalf("expired counter = %d, want1 (delivered once)", got)
				}
				if m.Snapshot("B").InParty {
					t.Fatal("the expired invitation still formed a party")
				}
				if got := len(m.Snapshot("B").Invites); got != 0 {
					t.Fatalf("pending invitations = %d, want0", got)
				}
				if got := m.Stats().PendingCurrent; got != 0 {
					t.Fatalf("pending gauge = %d, want0 (the slot was freed)", got)
				}
			})
		}
	}
}

// The offline-seat deadline under BOTH sweep orders at -1 ns, exactly, and
// +1 ns:299.999 s reconnects, at exactly300 s the seat is treated as a
// departure (never revived) and its removal events come out exactly once.
func TestReviewSeatDeadlineSweepOrders(t *testing.T) {
	for _, delta := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
		for _, order := range []string{"command-first", "expire-first"} {
			t.Run(fmt.Sprintf("%dns/%s", delta.Nanoseconds(), order), func(t *testing.T) {
				m, c := newTestManager(t)
				formParty(t, m, "A", "B")
				mustOK(t, m.OnOffline("B", 1, "off"), "offline")
				c.Advance(OfflineGrace + delta)

				var cmd, sweep []Event
				reconnect := func() {
					r := m.OnReconnect("B", 2, "on")
					cmd = r.Events
					if delta < 0 {
						mustOK(t, r, "reconnect one nanosecond before the deadline")
					} else {
						mustCode(t, r, ErrNotInParty, "reconnect at/past the deadline")
					}
				}
				if order == "command-first" {
					reconnect()
					sweep = m.Expire()
				} else {
					sweep = m.Expire()
					reconnect()
				}

				removed := countEvents(cmd, EventMemberLeft) + countEvents(sweep, EventMemberLeft)
				disbanded := countEvents(cmd, EventPartyDisbanded) + countEvents(sweep, EventPartyDisbanded)
				if delta < 0 {
					if removed != 0 || disbanded != 0 {
						t.Fatalf("a live seat was removed: cmd=%+v sweep=%+v", cmd, sweep)
					}
					if !m.Snapshot("B").InParty || m.Stats().Reconnected != 1 {
						t.Fatalf("the reconnect did not restore the seat: %+v / %+v",
							m.Snapshot("B"), m.Stats())
					}
					return
				}
				if removed != 1 || disbanded != 1 {
					t.Fatalf("removal events: %d left, %d disbanded (cmd=%+v sweep=%+v), want1/1",
						removed, disbanded, cmd, sweep)
				}
				if m.Snapshot("B").InParty || m.Snapshot("A").InParty {
					t.Fatal("the lapsed seat still holds a party")
				}
				if m.Stats().Reconnected != 0 {
					t.Fatalf("a lapsed seat was revived: %+v", m.Stats())
				}
			})
		}
	}
}

// The idempotency window closes by contract at RequestIDTTL even if no
// sweep ran: within the window a replay returns the original receipt with
// zero events, at exactly the TTL it still replays, past it the key is
// gone and the command re-executes against current state (here: the
// invitation is already consumed, so the answer is no_invitation) — the
// same answer whether or not Expire ran first.
func TestReviewDedupTTLWithoutSweep(t *testing.T) {
	newAccepted := func(t *testing.T) (*Manager, *fakeClock, string) {
		t.Helper()
		m, c := newTestManager(t)
		inv := mustOK(t, m.Invite("A", "B", inviteFacts(1), "i"), "invite")
		req := nextReq("acc")
		mustOK(t, m.Respond("B", "A", inv.InviteID, true, respondFacts(1), req), "accept")
		return m, c, req
	}

	t.Run("within-ttl", func(t *testing.T) {
		m, c, req := newAccepted(t)
		c.Advance(RequestIDTTL - time.Nanosecond)
		r := m.Respond("B", "A", 1, true, respondFacts(1), req)
		mustOK(t, r, "replay just before the TTL")
		if !r.Replayed || len(r.Events) != 0 {
			t.Fatalf("replay = %+v, want the original receipt with zero events", r)
		}
	})

	t.Run("exactly-ttl", func(t *testing.T) {
		m, c, req := newAccepted(t)
		c.Advance(RequestIDTTL)
		r := m.Respond("B", "A", 1, true, respondFacts(1), req)
		mustOK(t, r, "replay at exactly the TTL")
		if !r.Replayed || len(r.Events) != 0 {
			t.Fatalf("replay = %+v, want the original receipt with zero events", r)
		}
	})

	past := func(t *testing.T, swept bool) ErrorCode {
		t.Helper()
		m, c, req := newAccepted(t)
		c.Advance(RequestIDTTL + time.Nanosecond)
		if swept {
			m.Expire() // closes the window proactively…
		}
		r := m.Respond("B", "A", 1, true, respondFacts(1), req)
		if r.Replayed {
			t.Fatalf("an expired request id still replayed: %+v", r)
		}
		// …and the lazy check inside replay must reach the same place:
		// the command re-executes and finds the invitation consumed.
		return r.Code
	}
	t.Run("past-ttl-no-sweep", func(t *testing.T) {
		if got := past(t, false); got != ErrNoInvitation {
			t.Fatalf("code = %s, want no_invitation (re-executed)", got)
		}
	})
	t.Run("past-ttl-swept", func(t *testing.T) {
		if got := past(t, true); got != ErrNoInvitation {
			t.Fatalf("code = %s, want no_invitation (equivalent to the lazy path)", got)
		}
	})
}

// --- business deadlines beyond the appendix -----------------------------------

// An offline seat whose grace ran out but that no sweep has touched yet
// must not fill a capacity slot: the next invitation into that party is
// accepted and the lapsed seat's removal event rides the invitation.
func TestReviewDueSeatFreesCapacity(t *testing.T) {
	m, c := newTestManager(t)
	formParty(t, m, "A", "B", "C", "D", "E") // full house
	mustOK(t, m.OnOffline("E", 1, "off"), "E disconnects")
	c.Advance(OfflineGrace) // E is due; no Expire() ran

	inv := mustOK(t, m.Invite("A", "X", inviteFacts(1), "i"), "invite into the freed slot")
	ev, ok := findEvent(inv.Events, EventMemberLeft, ReasonOfflineExpired)
	if !ok || ev.Subject != "E" {
		t.Fatalf("invite events = %+v, want E's offline-expiry removal", inv.Events)
	}
	mustOK(t, m.Respond("X", "A", inv.InviteID, true, respondFacts(1), "a"), "X accepts")
	if got := refs(t, m, "A"); len(got) != MaxSize || got[3] != "D" || got[4] != "X" {
		t.Fatalf("members = %v, want [A B C D X]", got)
	}
	if err := m.checkInvariants(); err != nil {
		t.Fatalf("invariant violated: %v", err)
	}
}

// A captain whose grace ran out must not block succession: the next roster
// command sweeps the seat, promotes the earliest remaining member and
// delivers the events exactly once.
func TestReviewDueCaptainSuccessionOnRosterCommand(t *testing.T) {
	m, c := newTestManager(t)
	formParty(t, m, "A", "B", "C") // A captains
	mustOK(t, m.OnOffline("A", 1, "off"), "captain disconnects")
	c.Advance(OfflineGrace) // due; no Expire() ran

	res := mustOK(t, m.Leave("C", 0, nextReq("l")), "a member leaves")
	ev, ok := findEvent(res.Events, EventLeaderChanged, ReasonNone)
	if !ok || ev.NewLeader != "B" {
		t.Fatalf("events = %+v, want succession to the earliest remaining (B)", res.Events)
	}
	if countEvents(res.Events, EventPartyDisbanded) != 1 {
		t.Fatalf("events = %+v, want the last member's leave to dissolve", res.Events)
	}
	if m.Snapshot("B").InParty || m.Snapshot("A").InParty {
		t.Fatal("the party survived with only a lapsed seat and one member")
	}
}

// Roster commands can bind the PartyID the caller believes in: a command
// bound to a different (or dead) membership is refused with zero side
// effects, while the current membership and the unbound form still work.
func TestReviewBoundRosterCommands(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "A", "B", "C")
	pid := m.Snapshot("A").Party.ID

	// bound to a party the actor is not in: refused, nothing moves
	mustCode(t, m.Leave("B", pid+99, nextReq("l")), ErrPartyMismatch, "bound leave")
	mustCode(t, m.Kick("A", "C", pid+99, nextReq("k")), ErrPartyMismatch, "bound kick")
	mustCode(t, m.TransferLeader("A", "C", pid+99, nextReq("t")), ErrPartyMismatch, "bound transfer")
	if got := refs(t, m, "A"); len(got) != 3 || m.Snapshot("A").Party.Leader != "A" {
		t.Fatalf("a refused bound command changed the roster: leader=%s members=%v",
			m.Snapshot("A").Party.Leader, got)
	}

	// the correct binding works, and so does the unbound form
	mustOK(t, m.TransferLeader("A", "C", pid, nextReq("t")), "bound transfer with the right id")
	mustOK(t, m.Leave("C", pid, nextReq("l")), "bound leave with the right id")
	mustOK(t, m.Leave("B", 0, nextReq("l")), "unbound leave dissolves the rest")

	// a late command still bound to the dead membership cannot touch the
	// rebuilt party either
	join(t, m, "A", "B")
	fresh := m.Snapshot("A").Party.ID
	if fresh == pid {
		t.Fatal("setup error: the rebuilt party reused the old id")
	}
	mustCode(t, m.Leave("A", pid, nextReq("l")), ErrPartyMismatch,
		"late leave bound to the dissolved party")
	if got := refs(t, m, "A"); len(got) != 2 {
		t.Fatalf("the rebuilt party was touched: %v", got)
	}
}

// Session generations: older offline/reconnect notices are pure no-ops,
// repeated same-generation messages are idempotent, and a NEWER generation
// rebinds the seat even while the member is shown Active so a later stale
// offline cannot overwrite it (M6-2C1A C).
func TestReviewSessionGenerationRules(t *testing.T) {
	m, _ := newTestManager(t)
	formParty(t, m, "A", "B")

	off := mustOK(t, m.OnOffline("B", 5, nextReq("o")), "offline on generation5")
	if off.Ticket.Gen != 5 {
		t.Fatalf("ticket = %+v, want generation5", off.Ticket)
	}
	rev := m.Snapshot("A").Party.Revision

	// older notices change nothing at all
	mustCode(t, m.OnOffline("B", 4, nextReq("o2")), ErrStaleSession, "older offline")
	mustCode(t, m.OnReconnect("B", 4, nextReq("r")), ErrStaleSession, "older reconnect")
	if got := m.Snapshot("A").Party.Revision; got != rev {
		t.Fatalf("revision moved from %d to %d on stale notices", rev, got)
	}
	if got := m.Stats().Offline; got != 1 {
		t.Fatalf("offline counter = %d, want1", got)
	}

	// same generation reconnect restores; repeating it is a pure answer
	mustOK(t, m.OnReconnect("B", 5, nextReq("r2")), "reconnect on the same generation")
	mustCode(t, m.OnReconnect("B", 5, nextReq("r3")), ErrAlreadyOnline, "duplicate reconnect")
	// a NEWER generation binds even though the member is already Active…
	mustCode(t, m.OnReconnect("B", 6, nextReq("r4")), ErrAlreadyOnline, "new session while present")
	// …which is observable: the previously valid generation5 offline is now stale
	mustCode(t, m.OnOffline("B", 5, nextReq("o3")), ErrStaleSession,
		"the old session's offline notice after the new session bound")
	mustOK(t, m.OnOffline("B", 6, nextReq("o4")), "the current session goes offline")
	mustCode(t, m.OnOffline("B", 6, nextReq("o5")), ErrAlreadyOffline, "duplicate offline")
	if got := m.Stats().Reconnected; got != 1 {
		t.Fatalf("reconnected counter = %d, want1 (only the real restore counted)", got)
	}
}

// --- concurrency at the deadline (M6-2C1A §3) --------------------------------

// Two accepts race the invitation deadline from the same advanced clock:
// neither may join, the expiry event is produced exactly once, and the
// pending slot is freed exactly once —50 rounds.
func TestReviewConcurrentAcceptAtDeadline(t *testing.T) {
	for round := 0; round < raceRounds; round++ {
		m, c := newRoundManager()
		inv := mustOK(t, m.Invite("cr_A", "cr_B", inviteFacts(1), nextReq("i")), "invite")
		c.Advance(InviteTTL) // exactly the deadline

		start := make(chan struct{})
		var r1, r2 Result
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			r1 = m.Respond("cr_B", "cr_A", inv.InviteID, true, respondFacts(1), nextReq("a1"))
		}()
		go func() {
			defer wg.Done()
			<-start
			r2 = m.Respond("cr_B", "cr_A", inv.InviteID, true, respondFacts(1), nextReq("a2"))
		}()
		close(start)
		wg.Wait()

		if r1.Code != ErrNoInvitation || r2.Code != ErrNoInvitation {
			t.Fatalf("round %d: codes = %s/%s, want both refused at the deadline",
				round, r1.Code, r2.Code)
		}
		expired := countEvents(r1.Events, EventInviteCancelled) +
			countEvents(r2.Events, EventInviteCancelled)
		if expired != 1 {
			t.Fatalf("round %d: %d expiry events across both results, want exactly1", round, expired)
		}
		if m.Snapshot("cr_B").InParty {
			t.Fatalf("round %d: the expired invitation formed a party", round)
		}
		s := m.Stats()
		if s.Expired != 1 || s.PendingCurrent != 0 {
			t.Fatalf("round %d: stats = %+v, want Expired=1 Pending=0", round, s)
		}
		checkRound(t, m, round)
	}
}

// A reconnect races the periodic sweep at the seat deadline from the same
// advanced clock: the seat is removed exactly once (with exactly one
// dissolution), never revived, and both serializations converge —50
// rounds.
func TestReviewConcurrentReconnectAtDeadline(t *testing.T) {
	for round := 0; round < raceRounds; round++ {
		m, c := newRoundManager()
		formParty(t, m, "cr_A", "cr_B")
		mustOK(t, m.OnOffline("cr_B", 1, nextReq("o")), "offline")
		c.Advance(OfflineGrace) // exactly the deadline

		start := make(chan struct{})
		var r Result
		var sweep []Event
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			r = m.OnReconnect("cr_B", 2, nextReq("rc"))
		}()
		go func() {
			defer wg.Done()
			<-start
			sweep = m.Expire()
		}()
		close(start)
		wg.Wait()

		if r.Code != ErrNotInParty {
			t.Fatalf("round %d: reconnect = %s, want not_in_party (the lapsed seat never revives)",
				round, r.Code)
		}
		removed := countEvents(r.Events, EventMemberLeft) + countEvents(sweep, EventMemberLeft)
		disbanded := countEvents(r.Events, EventPartyDisbanded) + countEvents(sweep, EventPartyDisbanded)
		if removed != 1 || disbanded != 1 {
			t.Fatalf("round %d: %d removed / %d disbanded across both results, want1/1",
				round, removed, disbanded)
		}
		if m.Snapshot("cr_A").InParty || m.Snapshot("cr_B").InParty {
			t.Fatalf("round %d: a party survived the lapsed seat", round)
		}
		if got := m.Stats().Reconnected; got != 0 {
			t.Fatalf("round %d: reconnected counter = %d, want0", round, got)
		}
		checkRound(t, m, round)
	}
}

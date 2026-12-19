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
	"testing"
	"time"
)

// The invitation is exactly60 s old and no Expire() has run: the accept
// must still refuse it (59.999 s is valid — pinned in
// TestInviteExpiryBoundaries), and the lazy cleanup's expiry event must be
// delivered exactly once even though the command itself failed.
func TestReviewAcceptAtDeadline(t *testing.T) {
	m, c := newTestManager(t)
	mustOK(t, m.Invite("A", "B", inviteFacts(1), "i"), "invite")
	c.Advance(60 * time.Second)
	r := m.Respond("B", "A", true, respondFacts(1), "yes")
	if r.Code == OK || m.Snapshot("B").InParty {
		t.Fatalf("expired invite accepted: code=%v inParty=%v", r.Code, m.Snapshot("B").InParty)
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
// pair, and invitation1's first click arrives afterwards (it never named an
// id on the old API). The late accept must not consume invitation2.
func TestReviewOldResponse(t *testing.T) {
	m, c := newTestManager(t)
	old := mustOK(t, m.Invite("A", "B", inviteFacts(1), "i1"), "invite")
	c.Advance(60 * time.Second)
	m.Expire()
	fresh := mustOK(t, m.Invite("A", "B", inviteFacts(1), "i2"), "invite")
	r := m.Respond("B", "A", true, respondFacts(1), "delayed-first-click")
	if r.Code == OK {
		t.Fatalf("old click cannot name invite %d; accepted replacement %d; inParty=%v",
			old.InviteID, fresh.InviteID, m.Snapshot("B").InParty)
	}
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
	mustOK(t, m.Kick("A", "B", "kick"), "remove former member")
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

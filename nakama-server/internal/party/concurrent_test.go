package party

// M6-2C.1 concurrency tests (§4): every key race starts its goroutines on
// a closed channel so they contend for the single critical section, runs
// for50 rounds, and after each round checks BOTH return values, the
// emitted events, the full membership and the reverse index
// (checkInvariants).

import (
	"sync"
	"testing"
	"time"
)

const raceRounds = 50

// newRoundManager is a fresh Manager per round (the invariant cleanup of
// newTestManager would only run at test end; each round checks explicitly).
func newRoundManager() (*Manager, *fakeClock) {
	fc := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	return NewManager(fc), fc
}

func checkRound(t *testing.T, m *Manager, round int) {
	t.Helper()
	if err := m.checkInvariants(); err != nil {
		t.Fatalf("round %d: invariant violated: %v", round, err)
	}
}

// The last seat of a four-member party: two candidates accept at the same
// instant — exactly one joins, the other gets the explicit full answer.
func TestConcurrentLastSlotRace(t *testing.T) {
	for round := 0; round < raceRounds; round++ {
		m, fc := newRoundManager()
		formParty(t, m, "cr_A", "cr_B", "cr_C", "cr_D") //4 members
		fc.Advance(InviteRateInterval)
		irx := mustOK(t, m.Invite("cr_A", "cr_X", inviteFacts(1), nextReq("i")), "invite X")
		fc.Advance(InviteRateInterval)
		iry := mustOK(t, m.Invite("cr_A", "cr_Y", inviteFacts(1), nextReq("i")), "invite Y")

		start := make(chan struct{})
		var rx, ry Result
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			rx = m.Respond("cr_X", "cr_A", irx.InviteID, true, respondFacts(1), nextReq("rx"))
		}()
		go func() {
			defer wg.Done()
			<-start
			ry = m.Respond("cr_Y", "cr_A", iry.InviteID, true, respondFacts(1), nextReq("ry"))
		}()
		close(start)
		wg.Wait()

		winners := 0
		for _, r := range []Result{rx, ry} {
			switch r.Code {
			case OK:
				winners++
			case ErrPartyFull:
				// the loser's invitation is consumed by the refused accept
			default:
				t.Fatalf("round %d: unexpected loser code %s (rx=%s ry=%s)",
					round, r.Code, rx.Code, ry.Code)
			}
		}
		if winners != 1 {
			t.Fatalf("round %d: %d winners, want exactly1 (rx=%s ry=%s)",
				round, winners, rx.Code, ry.Code)
		}
		joined := countEvents(rx.Events, EventMemberJoined) +
			countEvents(ry.Events, EventMemberJoined)
		if joined != 1 {
			t.Fatalf("round %d: %d member_joined events, want1", round, joined)
		}
		if got := refs(t, m, "cr_A"); len(got) != MaxSize {
			t.Fatalf("round %d: membership = %v, want %d members", round, got, MaxSize)
		}
		checkRound(t, m, round)
	}
}

// Two parties invite the same character simultaneously (both invitations
// must exist) and then both accepts race: exactly one party gains the
// member, the loser's invitation died with the winner's join.
func TestConcurrentTwoPartiesInviteAndClaim(t *testing.T) {
	for round := 0; round < raceRounds; round++ {
		m, _ := newRoundManager()
		formParty(t, m, "cr_P1", "cr_P1b")
		formParty(t, m, "cr_P2", "cr_P2b")

		start := make(chan struct{})
		var ir1, ir2 Result
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			ir1 = m.Invite("cr_P1", "cr_X", inviteFacts(1), nextReq("i1"))
		}()
		go func() {
			defer wg.Done()
			<-start
			ir2 = m.Invite("cr_P2", "cr_X", inviteFacts(1), nextReq("i2"))
		}()
		close(start)
		wg.Wait()
		if ir1.Code != OK || ir2.Code != OK {
			t.Fatalf("round %d: racing invites = %s/%s, both must succeed", round, ir1.Code, ir2.Code)
		}
		if m.Stats().PendingCurrent != 2 {
			t.Fatalf("round %d: pending = %d, want2", round, m.Stats().PendingCurrent)
		}

		start = make(chan struct{})
		var ra1, ra2 Result
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			ra1 = m.Respond("cr_X", "cr_P1", ir1.InviteID, true, respondFacts(1), nextReq("a1"))
		}()
		go func() {
			defer wg.Done()
			<-start
			ra2 = m.Respond("cr_X", "cr_P2", ir2.InviteID, true, respondFacts(1), nextReq("a2"))
		}()
		close(start)
		wg.Wait()

		winners := 0
		for _, r := range []Result{ra1, ra2} {
			switch r.Code {
			case OK:
				winners++
			case ErrNoInvitation:
				// its invitation died when X joined the winner's party
			default:
				t.Fatalf("round %d: unexpected loser code %s (a1=%s a2=%s)",
					round, r.Code, ra1.Code, ra2.Code)
			}
		}
		if winners != 1 {
			t.Fatalf("round %d: %d winners, want exactly1 (a1=%s a2=%s)",
				round, winners, ra1.Code, ra2.Code)
		}
		// X sits in exactly one party, which grew to3
		snap := m.Snapshot("cr_X")
		if !snap.InParty || len(snap.Party.Members) != 3 {
			t.Fatalf("round %d: X snapshot = %+v, want to sit in a3-member party", round, snap)
		}
		if got := m.Snapshot("cr_P1").InParty; !got {
			t.Fatalf("round %d: P1 lost its party", round)
		}
		if got := m.Snapshot("cr_P2").InParty; !got {
			t.Fatalf("round %d: P2 lost its party", round)
		}
		checkRound(t, m, round)
	}
}

// The same invitation accepted twice: with the same request id the second
// call replays the first result (no second join, no second event); with a
// fresh id it finds the invitation consumed. Either way exactly one change.
func TestConcurrentDuplicateAccept(t *testing.T) {
	for round := 0; round < raceRounds; round++ {
		m, _ := newRoundManager()
		formParty(t, m, "cr_A", "cr_B")
		fc := m.clock.(*fakeClock)
		fc.Advance(InviteRateInterval)
		inv := mustOK(t, m.Invite("cr_A", "cr_X", inviteFacts(1), nextReq("i")), "invite X")

		sameID := round%2 == 0
		req := nextReq("dup")
		start := make(chan struct{})
		var r1, r2 Result
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			r1 = m.Respond("cr_X", "cr_A", inv.InviteID, true, respondFacts(1), req)
		}()
		go func() {
			defer wg.Done()
			<-start
			id := req
			if !sameID {
				id = nextReq("dup2")
			}
			r2 = m.Respond("cr_X", "cr_A", inv.InviteID, true, respondFacts(1), id)
		}()
		close(start)
		wg.Wait()

		if sameID {
			// one real accept and one silent replay, in either order
			replays := 0
			for _, r := range []Result{r1, r2} {
				switch {
				case r.Code == OK && r.Replayed:
					replays++
					if len(r.Events) != 0 {
						t.Fatalf("round %d: a replay emitted events: %+v", round, r.Events)
					}
				case r.Code == OK && !r.Replayed:
					// the real accept
				default:
					t.Fatalf("round %d: same-id call = %s, want ok (real or replay)", round, r.Code)
				}
			}
			if replays != 1 {
				t.Fatalf("round %d: %d replays, want exactly1 (r1=%+v r2=%+v)", round, replays, r1, r2)
			}
		} else {
			wins := 0
			for _, r := range []Result{r1, r2} {
				switch r.Code {
				case OK:
					wins++
				case ErrNoInvitation:
					// the invitation was consumed by the winner
				default:
					t.Fatalf("round %d: fresh-id call = %s, want ok or no_invitation", round, r.Code)
				}
			}
			if wins != 1 {
				t.Fatalf("round %d: %d winners, want exactly1 (r1=%s r2=%s)",
					round, wins, r1.Code, r2.Code)
			}
		}
		joined := countEvents(r1.Events, EventMemberJoined) +
			countEvents(r2.Events, EventMemberJoined)
		if joined != 1 {
			t.Fatalf("round %d: %d member_joined events, want1", round, joined)
		}
		if got := refs(t, m, "cr_X"); len(got) != 3 {
			t.Fatalf("round %d: X's party = %v, want3 members", round, got)
		}
		checkRound(t, m, round)
	}
}

// The inviter leaves while the target accepts: whichever serializes
// first wins — the accept either lands in the party that then loses its
// inviter, or finds the invitation cancelled by the leave. Both
// serializations must leave a consistent state.
func TestConcurrentInviterLeaveVsAccept(t *testing.T) {
	for round := 0; round < raceRounds; round++ {
		m, fc := newRoundManager()
		formParty(t, m, "cr_A", "cr_B", "cr_C") // A leads {A,B,C}
		fc.Advance(InviteRateInterval)
		inv := mustOK(t, m.Invite("cr_A", "cr_X", inviteFacts(1), nextReq("i")), "invite X")

		start := make(chan struct{})
		var rl, ra Result
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			rl = m.Leave("cr_A", 0, nextReq("l"))
		}()
		go func() {
			defer wg.Done()
			<-start
			ra = m.Respond("cr_X", "cr_A", inv.InviteID, true, respondFacts(1), nextReq("a"))
		}()
		close(start)
		wg.Wait()

		if rl.Code != OK {
			t.Fatalf("round %d: leave = %s, want ok", round, rl.Code)
		}
		switch ra.Code {
		case OK:
			// accept first: X joined, then the inviter left — the party
			// survives with X and the succession went to the earliest
			// remaining member.
			got := refs(t, m, "cr_X")
			if len(got) != 3 || !containsRef(got, "cr_X") || !containsRef(got, "cr_B") {
				t.Fatalf("round %d: membership after accept-then-leave = %v", round, got)
			}
			if m.Snapshot("cr_X").Party.Leader != "cr_B" {
				t.Fatalf("round %d: leader = %s, want the earliest remaining (cr_B)",
					round, m.Snapshot("cr_X").Party.Leader)
			}
		case ErrNoInvitation:
			// leave first: the invitation died with the inviter's membership
			if m.Snapshot("cr_X").InParty {
				t.Fatalf("round %d: X joined without an accept", round)
			}
			if got := len(m.Snapshot("cr_X").Invites); got != 0 {
				t.Fatalf("round %d: the dead invitation survived: %d", round, got)
			}
			if got := refs(t, m, "cr_B"); len(got) != 2 {
				t.Fatalf("round %d: remaining party = %v, want [cr_B cr_C]", round, got)
			}
		default:
			t.Fatalf("round %d: accept = %s, want ok or no_invitation", round, ra.Code)
		}
		checkRound(t, m, round)
	}
}

// The party dissolves while its last invitation is being accepted: the
// accept either lands before the dissolution (and then survives it as a
// three-member party losing one) or finds every context gone.
func TestConcurrentDissolveVsAccept(t *testing.T) {
	for round := 0; round < raceRounds; round++ {
		m, fc := newRoundManager()
		formParty(t, m, "cr_A", "cr_B") // A leads {A,B}
		fc.Advance(InviteRateInterval)
		inv := mustOK(t, m.Invite("cr_A", "cr_X", inviteFacts(1), nextReq("i")), "invite X")

		start := make(chan struct{})
		var rl, ra Result
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			rl = m.Leave("cr_B", 0, nextReq("l")) // B leaves → the party dissolves
		}()
		go func() {
			defer wg.Done()
			<-start
			ra = m.Respond("cr_X", "cr_A", inv.InviteID, true, respondFacts(1), nextReq("a"))
		}()
		close(start)
		wg.Wait()

		if rl.Code != OK {
			t.Fatalf("round %d: leave = %s, want ok", round, rl.Code)
		}
		switch ra.Code {
		case OK:
			// accept first: X joined {A,B,X}, then B's leave leaves {A,X}
			got := refs(t, m, "cr_X")
			if len(got) != 2 || !containsRef(got, "cr_X") || !containsRef(got, "cr_A") {
				t.Fatalf("round %d: membership after accept-then-dissolve = %v", round, got)
			}
		case ErrNoInvitation:
			// dissolve first: the invitation died with A's membership and
			// nothing was created afterwards
			if m.Snapshot("cr_X").InParty || m.Snapshot("cr_A").InParty {
				t.Fatalf("round %d: a party survived a dissolution that killed the invitation", round)
			}
			if got := len(m.Snapshot("cr_X").Invites); got != 0 {
				t.Fatalf("round %d: the dead invitation survived: %d", round, got)
			}
		default:
			t.Fatalf("round %d: accept = %s, want ok or no_invitation", round, ra.Code)
		}
		checkRound(t, m, round)
	}
}

// The captain transfers command and leaves at the same instant: both
// serializations are legal and must converge on a two-member party with a
// captain that is actually a member.
func TestConcurrentTransferAndLeave(t *testing.T) {
	for round := 0; round < raceRounds; round++ {
		m, _ := newRoundManager()
		formParty(t, m, "cr_A", "cr_B", "cr_C") // A leads [A,B,C]

		start := make(chan struct{})
		var rt, rl Result
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			rt = m.TransferLeader("cr_A", "cr_C", 0, nextReq("t")) // NOT the successor
		}()
		go func() {
			defer wg.Done()
			<-start
			rl = m.Leave("cr_A", 0, nextReq("l"))
		}()
		close(start)
		wg.Wait()

		if rl.Code != OK {
			t.Fatalf("round %d: leave = %s, want ok", round, rl.Code)
		}
		got := refs(t, m, "cr_B")
		if len(got) != 2 || !containsRef(got, "cr_B") || !containsRef(got, "cr_C") {
			t.Fatalf("round %d: membership = %v, want [cr_B cr_C]", round, got)
		}
		leader := m.Snapshot("cr_B").Party.Leader
		switch {
		case rt.Code == OK && leader == "cr_C":
			// transfer first: C leads, then A's leave needs no succession
		case rt.Code == ErrNotInParty && leader == "cr_B":
			// leave first: the succession promoted B, A no longer commands
		default:
			t.Fatalf("round %d: transfer=%s leader=%s — no legal serialization",
				round, rt.Code, leader)
		}
		// the events name the same final leader
		var leaderEv int
		for _, ev := range append(append([]Event{}, rt.Events...), rl.Events...) {
			if ev.Kind == EventLeaderChanged {
				leaderEv++
				if ev.NewLeader != leader {
					t.Fatalf("round %d: leader event says %s, snapshot says %s",
						round, ev.NewLeader, leader)
				}
			}
		}
		if leaderEv > 1 {
			t.Fatalf("round %d: %d leader_changed events, want at most1", round, leaderEv)
		}
		checkRound(t, m, round)
	}
}

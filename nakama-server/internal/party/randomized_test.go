package party

// Deterministic randomized state-machine testing (M6-2C.1f):20 fixed
// seeds ×500 operations over a pool of characters, mixing invites,
// responses (including duplicates and stale ids), roster commands
// (bound and unbound), session transitions (including stale
// generations), clock jumps across the60 s /300 s deadlines, sweeps,
// late ticket callbacks, no-op commands and hostile snapshot reads.
//
// After EVERY operation the full invariant set is re-derived
// (checkInvariants: size bounds, captaincy, bidirectional reverse
// index, one-party-per-character, invitation pair uniqueness, context
// match, counters) plus the event-recipient scope rules. A failure
// prints the seed, the step and the recorded operation prefix — that
// prefix is the reproducible case (the PRNG is seeded, so re-running
// the same seed replays it exactly).

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
)

const (
	randSeeds = 20
	randSteps = 500
	randPool  = 8 // characters r0..r7
)

// opLog records the executed operations so a failure can print a
// reproducible prefix.
type opLog struct{ ops []string }

func (l *opLog) record(format string, args ...any) {
	l.ops = append(l.ops, fmt.Sprintf(format, args...))
}

func (l *opLog) dump(failStep int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "failing step %d; replay with the same seed:\n", failStep)
	for i, op := range l.ops {
		fmt.Fprintf(&b, "\t%3d %s\n", i, op)
	}
	return b.String()
}

// checkEventScope verifies the recipient lists this package promises
// (PARTY_MIGRATION §3.4): who may be addressed by each event kind.
func checkEventScope(t *testing.T, m *Manager, ev Event, step int) {
	t.Helper()
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf("step %d: event %v: %s", step, ev, fmt.Sprintf(format, args...))
	}
	switch ev.Kind {
	case EventInviteCreated:
		if len(ev.Recipients) != 1 || ev.Recipients[0] != ev.Target {
			fail("invite_created recipients = %v, want [%v]", ev.Recipients, ev.Target)
		}
	case EventInviteCancelled:
		for _, r := range ev.Recipients {
			if r != ev.Inviter && r != ev.Target {
				fail("invite_cancelled to outsider %v", r)
			}
		}
	case EventMemberJoined:
		p := m.parties[ev.PartyID]
		if p == nil {
			fail("member_joined for a dead party")
		}
		if len(ev.Recipients) != len(p.members) {
			fail("member_joined recipients = %v, members = %d", ev.Recipients, len(p.members))
		}
	case EventMemberLeft:
		// after a dissolution the remaining members are partyless too, so
		// only emptiness is checkable post-hoc; the subject may or may
		// not be addressed (kicks include them)
		for _, r := range ev.Recipients {
			if r == "" {
				fail("member_left with an empty recipient")
			}
		}
	case EventLeaderChanged:
		p := m.parties[ev.PartyID]
		if p == nil || p.leader != ev.NewLeader {
			fail("leader_changed names %v but the party says otherwise", ev.NewLeader)
		}
	case EventPartyDisbanded:
		if len(ev.Recipients) == 0 {
			fail("party_disbanded with no recipients")
		}
	}
}

func runRandomPartyMachine(t *testing.T, seed int64) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	clk := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	m := NewManager(clk)
	log := &opLog{}

	ref := func() CharRef { return CharRef(fmt.Sprintf("r%d", rng.Intn(randPool))) }
	partyID := func() PartyID { return PartyID(rng.Int63n(5) + 1) }

	var tickets []OfflineTicket
	fail := func(step int, format string, args ...any) {
		t.Helper()
		t.Fatalf("seed=%d %s\n%s", seed, fmt.Sprintf(format, args...), log.dump(step))
	}

	for step := 0; step < randSteps; step++ {
		var lastEvents []Event
		switch rng.Intn(14) {
		case 0: // invite
			a, b := ref(), ref()
			res := m.Invite(a, b, inviteFacts(1), fmt.Sprintf("s%d-%s", step, a))
			lastEvents = res.Events
			log.record("Invite(%s,%s) → %s", a, b, res.Code)
		case 1: // respond to a random pending invitation (often valid)
			invites := m.invites
			if len(invites) == 0 {
				log.record("Respond(skip: no invites)")
				break
			}
			inv := invites[rng.Intn(len(invites))]
			accept := rng.Intn(3) != 0
			id := inv.id
			if rng.Intn(6) == 0 {
				id = InviteID(rng.Int63n(1000) + 1) // stale/foreign id
			}
			req := fmt.Sprintf("s%d", step)
			if rng.Intn(8) == 0 && step > 0 {
				req = fmt.Sprintf("s%d", step-1) // duplicate request id
			}
			res := m.Respond(inv.target, inv.inviter, id, accept, respondFacts(1), req)
			lastEvents = res.Events
			log.record("Respond(%s←%s id=%d accept=%v req=%s) → %s",
				inv.target, inv.inviter, id, accept, req, res.Code)
		case 2: // leave, sometimes bound to a possibly-wrong party
			a := ref()
			var bound PartyID
			if rng.Intn(2) == 0 {
				bound = partyID()
			}
			res := m.Leave(a, bound, fmt.Sprintf("s%d", step))
			lastEvents = res.Events
			log.record("Leave(%s bound=%d) → %s", a, bound, res.Code)
		case 3: // kick / transfer as a random actor
			a, b := ref(), ref()
			var bound PartyID
			if rng.Intn(2) == 0 {
				bound = partyID()
			}
			if rng.Intn(2) == 0 {
				res := m.Kick(a, b, bound, fmt.Sprintf("s%d", step))
				lastEvents = res.Events
				log.record("Kick(%s,%s bound=%d) → %s", a, b, bound, res.Code)
			} else {
				res := m.TransferLeader(a, b, bound, fmt.Sprintf("s%d", step))
				lastEvents = res.Events
				log.record("Transfer(%s,%s bound=%d) → %s", a, b, bound, res.Code)
			}
		case 4: // offline with a random generation (often stale)
			a := ref()
			gen := uint64(rng.Intn(4) + 1)
			res := m.OnOffline(a, gen, fmt.Sprintf("s%d", step))
			lastEvents = res.Events
			if res.Code == OK {
				tickets = append(tickets, res.Ticket)
			}
			log.record("Offline(%s gen=%d) → %s", a, gen, res.Code)
		case 5: // reconnect with a random generation (often stale)
			a := ref()
			gen := uint64(rng.Intn(4) + 1)
			res := m.OnReconnect(a, gen, fmt.Sprintf("s%d", step))
			lastEvents = res.Events
			log.record("Reconnect(%s gen=%d) → %s", a, gen, res.Code)
		case 6: // clock jump: sometimes across a deadline
			var d time.Duration
			switch rng.Intn(4) {
			case 0:
				d = time.Duration(rng.Intn(1000)) * time.Millisecond
			case 1:
				d = time.Duration(rng.Intn(70)) * time.Second // crosses60 s
			case 2:
				d = time.Duration(rng.Intn(330)) * time.Second // may cross300 s
			default:
				d = time.Duration(rng.Intn(5)) * time.Minute
			}
			clk.Advance(d)
			log.record("Advance(%s) → now+%s", d, d)
		case 7: // periodic sweep
			evs := m.Expire()
			lastEvents = evs
			log.record("Expire() → %d events", len(evs))
		case 8: // late ticket callback (often stale)
			if len(tickets) == 0 {
				log.record("ExpireOffline(skip: no tickets)")
				break
			}
			idx := rng.Intn(len(tickets))
			tk := tickets[idx]
			if rng.Intn(4) == 0 {
				tk.Gen++ // corrupt the ticket on purpose
			}
			res := m.ExpireOffline(tk)
			lastEvents = res.Events
			if res.Code == OK {
				tickets = append(tickets[:idx], tickets[idx+1:]...)
			}
			log.record("ExpireOffline(%s gen=%d) → %s", tk.CharRef, tk.Gen, res.Code)
		case 9: // no-op departure models
			a := ref()
			if rng.Intn(2) == 0 {
				res := m.OnZoneSwitch(a)
				lastEvents = res.Events
				log.record("ZoneSwitch(%s) → %s", a, res.Code)
			} else {
				res := m.OnChatDisconnect(a)
				lastEvents = res.Events
				log.record("ChatDisconnect(%s) → %s", a, res.Code)
			}
		case 10: // snapshot + hostile mutation + re-read (isolation)
			a := ref()
			snap := m.Snapshot(a)
			if snap.Party != nil {
				snap.Party.Leader = "HACK"
				snap.Party.Revision = 999999
				if len(snap.Party.Members) > 0 {
					snap.Party.Members[0].CharRef = "HACK"
				}
			}
			again := m.Snapshot(a)
			if again.Party != nil && (again.Party.Leader == "HACK" ||
				again.Party.Revision == 999999) {
				fail(step, "snapshot mutation leaked into the manager for %s", a)
			}
			log.record("Snapshot(%s) hostile-mutate → clean", a)
		case 11: // stats read (exercises the gauges under churn)
			s := m.Stats()
			log.record("Stats() → parties=%d pending=%d", s.PartiesCurrent, s.PendingCurrent)
		case 12: // bound roster command with the actor's REAL party id
			a := ref()
			var bound PartyID
			if p := m.partyByMember[a]; p != nil {
				bound = p.id
			}
			switch rng.Intn(3) {
			case 0:
				res := m.Leave(a, bound, fmt.Sprintf("s%d", step))
				lastEvents = res.Events
				log.record("Leave(%s bound=%d real) → %s", a, bound, res.Code)
			case 1:
				res := m.Kick(a, ref(), bound, fmt.Sprintf("s%d", step))
				lastEvents = res.Events
				log.record("Kick(bound=%d real) → %s", bound, res.Code)
			default:
				res := m.TransferLeader(a, ref(), bound, fmt.Sprintf("s%d", step))
				lastEvents = res.Events
				log.record("Transfer(bound=%d real) → %s", bound, res.Code)
			}
		case 13: // a full accept attempt with an expired-but-unswept invite
			invites := m.invites
			if len(invites) == 0 {
				log.record("Accept-at-deadline(skip)")
				break
			}
			inv := invites[rng.Intn(len(invites))]
			clk.Advance(InviteTTL) // likely past this invitation's deadline
			res := m.Respond(inv.target, inv.inviter, inv.id, true, respondFacts(1),
				fmt.Sprintf("s%d", step))
			lastEvents = res.Events
			log.record("Accept-at-deadline(%s id=%d) → %s", inv.target, inv.id, res.Code)
		}

		if err := m.checkInvariants(); err != nil {
			fail(step, "invariant violated: %v", err)
		}
		// every event the last command produced must respect the
		// recipient scope, checked against the state AFTER the command
		for _, ev := range lastEvents {
			checkEventScope(t, m, ev, step)
		}
	}
}

// TestRandomizedStateMachine runs the chaos suite for every fixed seed.
func TestRandomizedStateMachine(t *testing.T) {
	for seed := int64(1); seed <= randSeeds; seed++ {
		runRandomPartyMachine(t, seed)
	}
}

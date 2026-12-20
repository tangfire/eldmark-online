package main

// Quest share rules (social.md §3.3, quests.md §2.5): pure tests over
// QuestShareBoard with a fixed clock (now is always a parameter).

import (
	"errors"
	"testing"

	ptypes "github.com/heroiclabs/nakama-project-template/internal/party"
)

const shareNow = int64(1700000000)

// shareTestParty is the offers' original team id in these board-level
// rules (only equality with the responder's current party matters, and
// that check lives at the RPC layer).
var shareTestParty ptypes.PartyID = 7

func member(ref, zone string, q *QuestProgress) ShareMember {
	return ShareMember{Ref: ref, Zone: zone, Quests: q}
}

// activeWith builds a progress holding questID with the given objective
// counters (as if the sender had been working on it).
func activeWith(questID string, progress map[string]int, period string) *QuestProgress {
	return &QuestProgress{Active: []ActiveQuest{{
		QuestID: questID, Progress: progress, AcceptedAt: shareNow, Period: period,
	}}}
}

func completed(ids ...string) *QuestProgress {
	return &QuestProgress{Completed: append([]string{}, ids...)}
}

// The offer reaches exactly the eligible members: same zone, has not
// done it, prerequisites met — never the sender, never another instance,
// never someone who already holds or completed it. The3 s per-sender
// cooldown is exact, and a newer offer supersedes the previous id.
func TestQuestShareOfferRecipientsAndRate(t *testing.T) {
	board := NewQuestShareBoard()
	def, _ := questDef("ford_captain_felled")

	sender := member("cr_leader", "z1", activeWith(def.ID, map[string]int{"kill_captain": 1}, ""))
	eligible := member("cr_mate", "z1", &QuestProgress{})
	otherZone := member("cr_far", "z2", &QuestProgress{})
	done := member("cr_done", "z1", completed(def.ID))
	holding := member("cr_holding", "z1", activeWith(def.ID, map[string]int{}, ""))
	party := []ShareMember{sender, eligible, otherZone, done, holding}

	offer, recipients, err := board.Offer("cr_leader", def.ID, "z1", party, shareTestParty, shareNow)
	if err != nil {
		t.Fatalf("offer: %v", err)
	}
	if len(recipients) != 1 || recipients[0] != "cr_mate" {
		t.Fatalf("recipients = %v, want [cr_mate]", recipients)
	}
	if offer.Zone != "z1" || offer.ExpiresAt != shareNow+questShareTTLSeconds {
		t.Fatalf("offer = %+v", offer)
	}

	// exact cooldown:2.999 s later is still limited,3 s later is not
	if _, _, err := board.Offer("cr_leader", def.ID, "z1", party, shareTestParty, shareNow+2); !errors.Is(err, ErrShareRateLimited) {
		t.Fatalf("at +2s: err = %v, want rate limited", err)
	}
	offer2, _, err := board.Offer("cr_leader", def.ID, "z1", party, shareTestParty, shareNow+3)
	if err != nil {
		t.Fatalf("at +3s: %v", err)
	}
	if offer2.OfferID == offer.OfferID {
		t.Fatal("the second offer reused the id")
	}
	if _, ok := board.Live(offer.OfferID); ok {
		t.Fatal("the superseded offer must be dead")
	}
	// an offer is only of a quest the sender actually holds
	if _, _, err := board.Offer("cr_leader", "fort_conquer", "z1", party, shareTestParty, shareNow+6); !errors.Is(err, ErrQuestNotActive) {
		t.Fatalf("sender without the quest: err = %v, want ErrQuestNotActive", err)
	}
	// a refused attempt does not consume the cooldown: the sender still
	// holds ford_captain_felled, so a retry right after still works
	if _, _, err := board.Offer("cr_leader", def.ID, "z1", party, shareTestParty, shareNow+6); err != nil {
		t.Fatalf("retry after refusal: %v", err)
	}
}

// Accepting starts at stage 0 on the RESPONDER's progress: the sender's
// counters are never copied, and the responder claims their own reward.
func TestQuestShareRespondStartsAtStage0(t *testing.T) {
	board := NewQuestShareBoard()
	def, _ := questDef("ford_captain_felled")

	senderQ := activeWith(def.ID, map[string]int{"kill_captain": 1}, "")
	sender := member("cr_leader", "z1", senderQ)
	mateQ := &QuestProgress{}
	mate := member("cr_mate", "z1", mateQ)
	party := []ShareMember{sender, mate}

	offer, _, err := board.Offer("cr_leader", def.ID, "z1", party, shareTestParty, shareNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := board.Respond(offer.OfferID, "cr_mate", party, shareNow+1); err != nil {
		t.Fatalf("respond: %v", err)
	}
	if len(mateQ.Active) != 1 || mateQ.Active[0].QuestID != def.ID {
		t.Fatalf("responder active = %+v", mateQ.Active)
	}
	if len(mateQ.Active[0].Progress) != 0 {
		t.Fatalf("responder inherited the sender's progress: %+v", mateQ.Active[0].Progress)
	}
	if senderQ.Active[0].Progress["kill_captain"] != 1 {
		t.Fatal("the sender's progress was disturbed")
	}
	// the responder completes the objective with THEIR OWN kill event and
	// turns in in person: the reward is the def's, earned once by them
	var changes []QuestAdvance
	if ok := mateQ.ApplyEvent("evt:mate-kills-captain", ObjectiveKillNPC,
		"Ford Captain", shareNow+5, &changes); !ok {
		t.Fatal("the responder's own event did not apply")
	}
	if mateQ.Active[0].Progress["kill_captain"] != 1 {
		t.Fatalf("responder progress = %+v", mateQ.Active[0].Progress)
	}
	xp, gold, err := mateQ.Claim(def, shareNow+10)
	if err != nil || xp != def.XP || gold != def.Gold {
		t.Fatalf("claim = %d/%d/%v, want %d/%d", xp, gold, err, def.XP, def.Gold)
	}
}

// The four response-time re-checks: party membership, zone instance,
// duplicate response and quest eligibility — each refused with zero side
// effects on the responder and the offer.
func TestQuestShareRespondRevalidates(t *testing.T) {
	def, _ := questDef("fort_conquer") // has a prerequisite

	newBoard := func(t *testing.T, responder ShareMember) (*QuestShareBoard, QuestShareOffer, []ShareMember) {
		t.Helper()
		board := NewQuestShareBoard()
		sender := member("cr_leader", "z1", activeWith(def.ID, map[string]int{}, ""))
		party := []ShareMember{sender, responder}
		offer, _, err := board.Offer("cr_leader", "fort_conquer", "z1", party, shareTestParty, shareNow)
		if err != nil {
			t.Fatalf("offer: %v", err)
		}
		return board, offer, party
	}
	refuse := func(t *testing.T, err, want error, what string) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("%s: err = %v, want %v", what, err, want)
		}
	}

	// prerequisite not met
	q := &QuestProgress{}
	board, offer, party := newBoard(t, member("cr_mate", "z1", q))
	_, err := board.Respond(offer.OfferID, "cr_mate", party, shareNow+1)
	refuse(t, err, ErrQuestPrereq, "prereq unmet")
	if len(q.Active) != 0 {
		t.Fatal("a refused response changed the responder's state")
	}

	// left the party: the roster passed at response time no longer has them
	q = &QuestProgress{}
	board, offer, _ = newBoard(t, member("cr_mate", "z1", q))
	_, err = board.Respond(offer.OfferID, "cr_mate",
		[]ShareMember{member("cr_leader", "z1", activeWith("fort_conquer", map[string]int{}, ""))},
		shareNow+1)
	refuse(t, err, ErrShareNotInParty, "left the party")
	if len(q.Active) != 0 {
		t.Fatal("a refused response changed the responder's state")
	}

	// switched zone: same roster, different instance
	q = &QuestProgress{}
	mate := member("cr_mate", "z1", q)
	board, offer, party = newBoard(t, mate)
	mate.Zone = "z2" // they crossed a zone line after the offer
	party = []ShareMember{party[0], mate}
	_, err = board.Respond(offer.OfferID, "cr_mate", party, shareNow+1)
	refuse(t, err, ErrShareWrongZone, "zone switch")
	if len(q.Active) != 0 {
		t.Fatal("a refused response changed the responder's state")
	}

	// already completed elsewhere
	q = completed("fort_conquer")
	board, offer, party = newBoard(t, member("cr_mate", "z1", q))
	_, err = board.Respond(offer.OfferID, "cr_mate", party, shareNow+1)
	refuse(t, err, ErrQuestCompleted, "already completed")

	// already holding it
	q = activeWith("fort_conquer", map[string]int{}, "")
	board, offer, party = newBoard(t, member("cr_mate", "z1", q))
	_, err = board.Respond(offer.OfferID, "cr_mate", party, shareNow+1)
	refuse(t, err, ErrQuestActive, "already active")

	// the offer itself must still exist
	if _, err := board.Respond("share:cr_nobody:999", "cr_mate", party, shareNow+1); !errors.Is(err, ErrShareOfferNotFound) {
		t.Fatalf("unknown offer: %v", err)
	}
}

// A duplicate response never double-accepts: the second call is refused
// with zero side effects ("repeated claim" of the same offer).
func TestQuestShareDuplicateRespond(t *testing.T) {
	board := NewQuestShareBoard()
	def, _ := questDef("ford_captain_felled")
	sender := member("cr_leader", "z1", activeWith(def.ID, map[string]int{}, ""))
	q := &QuestProgress{}
	mate := member("cr_mate", "z1", q)
	party := []ShareMember{sender, mate}

	offer, _, err := board.Offer("cr_leader", def.ID, "z1", party, shareTestParty, shareNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := board.Respond(offer.OfferID, "cr_mate", party, shareNow+1); err != nil {
		t.Fatal(err)
	}
	if _, err := board.Respond(offer.OfferID, "cr_mate", party, shareNow+2); !errors.Is(err, ErrShareAlreadyResponded) {
		t.Fatalf("duplicate: err = %v", err)
	}
	if len(q.Active) != 1 {
		t.Fatalf("active = %d, want1 (no double accept)", len(q.Active))
	}
	live, ok := board.Live(offer.OfferID)
	if !ok || len(live.Responded) != 1 {
		t.Fatalf("offer responded = %+v", live)
	}
}

// Offers expire by the clock (lazily on response and through the
// periodic sweep) and never linger in the board.
func TestQuestShareExpired(t *testing.T) {
	board := NewQuestShareBoard()
	def, _ := questDef("ford_captain_felled")
	sender := member("cr_leader", "z1", activeWith(def.ID, map[string]int{}, ""))
	mate := member("cr_mate", "z1", &QuestProgress{})
	party := []ShareMember{sender, mate}

	offer, _, err := board.Offer("cr_leader", def.ID, "z1", party, shareTestParty, shareNow)
	if err != nil {
		t.Fatal(err)
	}
	// expiry is strict (now > ExpiresAt): AT the deadline the offer is
	// still live and the responder accepts…
	if _, err := board.Respond(offer.OfferID, "cr_mate", party,
		shareNow+questShareTTLSeconds); err != nil {
		t.Fatalf("at the deadline: %v", err)
	}
	// …one tick later it is expired — the expiry check runs before the
	// duplicate-response check and drops the offer.
	if _, err := board.Respond(offer.OfferID, "cr_mate", party,
		shareNow+questShareTTLSeconds+1); !errors.Is(err, ErrShareOfferExpired) {
		t.Fatalf("past the deadline: err = %v, want expired", err)
	}
	if _, ok := board.Live(offer.OfferID); ok {
		t.Fatal("an expired offer must be dropped")
	}
	if _, err := board.Respond(offer.OfferID, "cr_mate", party, shareNow+99); !errors.Is(err, ErrShareOfferNotFound) {
		t.Fatalf("after the drop: err = %v, want not found", err)
	}

	// the periodic sweep clears whatever nobody answered
	o2, _, err := board.Offer("cr_leader", def.ID, "z1", party, shareTestParty, shareNow+10)
	if err != nil {
		t.Fatal(err)
	}
	if expired := board.Expire(shareNow + 10 + questShareTTLSeconds + 1); len(expired) != 1 {
		t.Fatalf("swept %d offers, want1", len(expired))
	}
	if _, ok := board.Live(o2.OfferID); ok {
		t.Fatal("the sweep left a dead offer behind")
	}
}

// The daily boundary: a responder's YESTERDAY daily is reset by the same
// rule the accept RPC uses, so the shared quest starts fresh in TODAY's
// period at stage 0.
func TestQuestShareCrossDayBoundary(t *testing.T) {
	board := NewQuestShareBoard()
	def, _ := questDef("daily_patrol")
	today := dailyPeriodKey(shareNow)
	yesterday := dailyPeriodKey(shareNow - 86400)
	if today == yesterday {
		t.Fatal("setup error: the fixed now must sit after a day boundary")
	}

	sender := member("cr_leader", "z1", activeWith(def.ID, map[string]int{"kill_two": 2}, today))
	stale := activeWith(def.ID, map[string]int{"kill_two": 1}, yesterday)
	mate := member("cr_mate", "z1", stale)
	party := []ShareMember{sender, mate}

	offer, recipients, err := board.Offer("cr_leader", def.ID, "z1", party, shareTestParty, shareNow)
	if err != nil {
		t.Fatalf("offer: %v", err)
	}
	if len(recipients) != 1 || recipients[0] != "cr_mate" {
		t.Fatalf("recipients = %v — the stale daily must reset before CanAccept", recipients)
	}
	if _, err := board.Respond(offer.OfferID, "cr_mate", party, shareNow+1); err != nil {
		t.Fatalf("respond: %v", err)
	}
	if len(stale.Active) != 1 {
		t.Fatalf("responder actives = %+v, want the fresh one", stale.Active)
	}
	a := stale.Active[0]
	if a.Period != today || len(a.Progress) != 0 || a.AcceptedAt != shareNow+1 {
		t.Fatalf("fresh daily = %+v, want today's period at stage0", a)
	}
}

// An UNNAMED offer shares the sender's OLDEST active quest — the client
// keeps no quest state of its own, so the server derives it, the same
// derive-when-absent contract as the invitation's target_ref
// (M6-2C-03 §3). With nothing active there is simply nothing to share.
func TestQuestShareOfferDerivesOldestActive(t *testing.T) {
	board := NewQuestShareBoard()
	// two held quests: fort_conquer was accepted FIRST (the older one)
	q := &QuestProgress{Active: []ActiveQuest{
		{QuestID: "fort_conquer", AcceptedAt: shareNow},
		{QuestID: "ford_captain_felled", AcceptedAt: shareNow + 60},
	}}
	sender := member("cr_leader", "z1", q)
	eligible := member("cr_mate", "z1", &QuestProgress{})
	party := []ShareMember{sender, eligible}

	offer, _, err := board.Offer("cr_leader", "", "z1", party, shareTestParty, shareNow)
	if err != nil {
		t.Fatalf("unnamed offer: %v", err)
	}
	if offer.QuestID != "fort_conquer" {
		t.Fatalf("quest = %q, want the OLDEST active (fort_conquer)", offer.QuestID)
	}

	// a sender with nothing active is refused with the quest error —
	// never a generic share failure
	bare := member("cr_bare", "z1", &QuestProgress{})
	if _, _, err := board.Offer("cr_bare", "", "z1",
		[]ShareMember{bare, eligible}, shareTestParty, shareNow); !errors.Is(err, ErrQuestNotActive) {
		t.Fatalf("no active quest: err = %v, want ErrQuestNotActive", err)
	}
}

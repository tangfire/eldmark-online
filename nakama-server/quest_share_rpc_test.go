package main

// N: the quest share RPCs end to end over the real handlers and the
// OCC character mutation, plus the settle/quest fault-convergence
// scenario (N.5) with REAL injected storage failures.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// shareFixture = the party RPC fixture + a board wired exactly like
// InitModule does (handlers + the ONE sweep hook).
type shareFixture struct {
	*partyRPCFixture
	board   *QuestShareBoard
	shareFn map[string]nakamaRpcFunc
}

func newShareFixture(t *testing.T) *shareFixture {
	t.Helper()
	f := newPartyRPCFixture(t)
	// form the party {alice, bob} through the real handlers (the share
	// rules only make sense for members)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)
	mustRPC(t, f, rpcIDPartyRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","target_ref":"`+aRef+`","invite_id":"1","accept":true,"request_id":"r1"}`)
	// the formation pushes are irrelevant here: start the stream counters
	// from zero so the share assertions see only their own deliveries
	f.stream.mu.Lock()
	f.stream.sent = nil
	f.stream.sentData = nil
	f.drained = 0
	f.stream.mu.Unlock()

	board := NewQuestShareBoard()
	deps := &questShareDeps{
		svc: f.svc, sessions: f.sessions, store: f.store,
		push: f.push, board: board,
	}
	f.svc.AddSweepHook(shareExpiryHook(f.push, board))
	return &shareFixture{partyRPCFixture: f, board: board,
		shareFn: questShareRPCHandlers(deps)}
}

// holdQuest seeds an ACTIVE quest on a character (as if they accepted it).
func (f *shareFixture) holdQuest(t *testing.T, uid, charID, questID string) {
	t.Helper()
	def, ok := questDef(questID)
	if !ok {
		t.Fatalf("unknown quest %s", questID)
	}
	if _, err := mutateCharacter(context.Background(), f.store, uid, charID, false,
		func(s *CharacterState) error {
			s.Quests.resetExpiredDaily(nowTick())
			return s.Quests.Accept(def, nowTick())
		}); err != nil {
		t.Fatal(err)
	}
}

func (f *shareFixture) callShare(t *testing.T, id, uid, sessionID, payload string) (string, int) {
	t.Helper()
	fn, ok := f.shareFn[id]
	if !ok {
		t.Fatalf("rpc %s not registered", id)
	}
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, uid)
	ctx = context.WithValue(ctx, runtime.RUNTIME_CTX_SESSION_ID, sessionID)
	out, err := fn(ctx, silentLogger{}, nil, nil, payload)
	if err != nil {
		re, ok := err.(*runtime.Error)
		if !ok {
			t.Fatalf("%s: unexpected error %T: %v", id, err, err)
		}
		return "", re.Code
	}
	return out, 0
}

// The full share journey: A (holding the quest) offers → B's socket
// receives the prompt (the receiver applies it) → B accepts through the
// OCC mutation and starts at stage0 on THEIR progress — the sender's
// counters are never copied — a duplicate response is refused.
func TestQuestShareOfferAcceptFlow(t *testing.T) {
	f := newShareFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	f.holdQuest(t, "u-alice", "char-alice", "ford_captain_felled")

	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":"ford_captain_felled"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	var resp questShareResp
	if err := json.Unmarshal([]byte(out), &resp); err != nil || !resp.OK || resp.OfferID == "" {
		t.Fatalf("offer response %q: %v", out, err)
	}
	// the prompt reached B's socket and the receiver applies it
	f.drain(t)
	offers := f.rcv.Offers()
	if len(offers) != 1 || offers[0].OfferID != resp.OfferID || offers[0].QuestID != "ford_captain_felled" {
		t.Fatalf("receiver offers = %+v", offers)
	}

	// B accepts: their OWN quest state starts at stage0
	out, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","offer_id":"`+resp.OfferID+`","accept":true}`)
	if code != 0 {
		t.Fatalf("accept: code=%d", code)
	}
	bobState, _, err := peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(bobState.Quests.Active) != 1 || bobState.Quests.Active[0].QuestID != "ford_captain_felled" {
		t.Fatalf("bob active = %+v", bobState.Quests.Active)
	}
	if len(bobState.Quests.Active[0].Progress) != 0 {
		t.Fatalf("bob inherited the sender's progress: %+v", bobState.Quests.Active[0].Progress)
	}
	// the sender's own state is untouched
	aliceState, _, _ := peekCharacter(context.Background(), f.store, "u-alice", "char-alice")
	if !aliceState.Quests.IsActive("ford_captain_felled") {
		t.Fatal("the sender lost their quest")
	}

	// a duplicate response is refused (one answer per member)
	_, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","offer_id":"`+resp.OfferID+`","accept":true}`)
	if code != shareCodeResponded {
		t.Fatalf("duplicate: code=%d, want %d", code, shareCodeResponded)
	}
}

// Decline records the answer without touching quest state; a FAILED
// accept (prerequisite) does not consume the response slot — the same
// member can accept later, once eligible — and the3 s cooldown is
// measured on the frozen clock.
func TestQuestShareDeclineAndFailureDoesNotConsume(t *testing.T) {
	f := newShareFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	// the sender completed the prerequisite and holds the shareable quest
	if _, err := mutateCharacter(context.Background(), f.store, "u-alice", "char-alice", false,
		func(s *CharacterState) error {
			s.Quests.Completed = append(s.Quests.Completed, "ford_captain_felled")
			return s.Quests.Accept(mustDef(t, "fort_conquer"), nowTick())
		}); err != nil {
		t.Fatal(err)
	}

	base := time.Now().Unix()
	prev := nowTick
	now := base
	nowTick = func() int64 { return now }
	defer func() { nowTick = prev }()

	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":"fort_conquer"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	var resp questShareResp
	_ = json.Unmarshal([]byte(out), &resp)

	// B lacks the prerequisite → the accept fails and consumes nothing
	_, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","offer_id":"`+resp.OfferID+`","accept":true}`)
	if code != 9 { // ErrQuestPrereq → FAILED_PRECONDITION
		t.Fatalf("prereq accept: code=%d, want9", code)
	}
	offer, ok := f.board.Live(resp.OfferID)
	if !ok || len(offer.Responded) != 0 {
		t.Fatalf("a failed accept consumed the response slot: %+v", offer)
	}

	// after completing the prerequisite the SAME offer accepts fine
	if _, err := mutateCharacter(context.Background(), f.store, "u-bob", "char-bob", false,
		func(s *CharacterState) error {
			s.Quests.Completed = append(s.Quests.Completed, "ford_captain_felled")
			return nil
		}); err != nil {
		t.Fatal(err)
	}
	if _, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","offer_id":"`+resp.OfferID+`","accept":true}`); code != 0 {
		t.Fatalf("retry after prereq: code=%d", code)
	}

	// a fresh offer after the cooldown; C-side decline records exactly
	// one answer and never writes quest state
	now = base + questShareCooldownSeconds + 1
	out2, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":"fort_conquer"}`)
	if code != 0 {
		t.Fatalf("second offer after cooldown: code=%d", code)
	}
	var resp2 questShareResp
	_ = json.Unmarshal([]byte(out2), &resp2)
	if _, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","offer_id":"`+resp2.OfferID+`","accept":false}`); code != 0 {
		t.Fatalf("decline: code=%d", code)
	}
	offer2, ok := f.board.Live(resp2.OfferID)
	if !ok || len(offer2.Responded) != 1 {
		t.Fatalf("decline did not record the answer: %+v", offer2)
	}
	bobState, _, _ := peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
	// exactly one active quest (the accepted fort) — the declined offer
	// wrote nothing
	if len(bobState.Quests.Active) != 1 || bobState.Quests.Active[0].QuestID != "fort_conquer" {
		t.Fatalf("active = %+v, want only the accepted fort_conquer", bobState.Quests.Active)
	}
	// and a repeated decline of the same offer is refused
	if _, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","offer_id":"`+resp2.OfferID+`","accept":false}`); code != shareCodeResponded {
		t.Fatalf("repeated decline: code=%d", code)
	}
}

// Two concurrent accepts of ONE offer: the board's mutex serializes
// them — exactly one lands, the other is the already-answered refusal.
func TestQuestShareConcurrentAccept(t *testing.T) {
	f := newShareFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	f.holdQuest(t, "u-alice", "char-alice", "ford_captain_felled")
	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":"ford_captain_felled"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	var resp questShareResp
	_ = json.Unmarshal([]byte(out), &resp)

	payload := `{"actor_ref":"` + bRef + `","offer_id":"` + resp.OfferID + `","accept":true}`
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, codes[i] = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob", payload)
		}(i)
	}
	wg.Wait()
	okCount := 0
	for _, c := range codes {
		if c == 0 {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("concurrent accepts: %d succeeded, want exactly1 (%v)", okCount, codes)
	}
	state, _, err := peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Quests.Active) != 1 {
		t.Fatalf("active = %d, want1 (no double accept)", len(state.Quests.Active))
	}
}

// The sweep expires an offer and pushes the cancellation to the
// recipients + sender; the receiver retires it.
func TestQuestShareExpiryPushedOnSweep(t *testing.T) {
	f := newShareFixture(t)
	aRef := f.alice.CharRef
	f.holdQuest(t, "u-alice", "char-alice", "ford_captain_felled")

	// freeze BOTH clocks the two sides read (handlers: nowTick, Service:
	// the fixture's injectable clock) on the same instant
	base := f.clk.Now().Unix()
	prev := nowTick
	nowTick = func() int64 { return base }
	defer func() { nowTick = prev }()

	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":"ford_captain_felled"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	var resp questShareResp
	_ = json.Unmarshal([]byte(out), &resp)
	f.drain(t)
	if len(f.rcv.Offers()) != 1 {
		t.Fatal("the offer never reached the receiver")
	}

	// past the deadline: the ONE sweep driver expires it and pushes the
	// cancellation (advance the Service clock the hook reads)
	before := f.stream.sendCalls()
	f.clk.Advance(time.Duration(questShareTTLSeconds+1) * time.Second)
	nowTick = func() int64 { return f.clk.Now().Unix() }
	f.svc.Sweep()

	f.drain(t)
	if got := len(f.rcv.Offers()); got != 0 {
		t.Fatalf("receiver still shows %d offers after the expiry push", got)
	}
	if f.stream.sendCalls() <= before {
		t.Fatal("no expiry cancellation was pushed")
	}
}

// Kill progress and quest sharing are INDEPENDENT paths: a shared
// accept never advances a kill counter, and a kill event never touches
// an offer.
func TestQuestShareIndependentFromKillProgress(t *testing.T) {
	f := newShareFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	f.holdQuest(t, "u-bob", "char-bob", "daily_patrol") // B holds the KILL quest
	f.holdQuest(t, "u-alice", "char-alice", "ford_captain_felled")

	// the kill path: a progress_event advances B's kill counter once —
	// through the REAL OCC mutation (a peek copy is never written back)
	if _, err := mutateCharacter(context.Background(), f.store, "u-bob", "char-bob", false,
		func(s *CharacterState) error {
			var ch []QuestAdvance
			s.Quests.resetExpiredDaily(nowTick())
			if !s.Quests.IsActive("daily_patrol") {
				if aerr := s.Quests.Accept(mustDef(t, "daily_patrol"), nowTick()); aerr != nil {
					return aerr
				}
			}
			if !s.Quests.ApplyEvent("kill:test:1", "kill_npc", "whatever", nowTick(), &ch) {
				return errors.New("kill event did not apply")
			}
			return nil
		}); err != nil {
		t.Fatal(err)
	}
	bobState, _, _ := peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
	if got := bobState.Quests.Active[0].Progress["kill_two"]; got != 1 {
		t.Fatalf("kill progress = %d, want1", got)
	}

	// the share path: B accepts A's offered quest
	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":"ford_captain_felled"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	var resp questShareResp
	_ = json.Unmarshal([]byte(out), &resp)
	if _, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","offer_id":"`+resp.OfferID+`","accept":true}`); code != 0 {
		t.Fatalf("accept: code=%d", code)
	}

	// independence: the daily kill counter is untouched by the share,
	// and the new quest is at stage0 (no kill progress copied into it)
	bobState, _, _ = peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
	if got := bobState.Quests.Active[0].Progress["kill_two"]; got != 1 {
		t.Fatalf("share accept moved the kill counter to %d", got)
	}
	for _, a := range bobState.Quests.Active {
		if a.QuestID == "ford_captain_felled" && len(a.Progress) != 0 {
			t.Fatalf("shared quest inherited progress: %+v", a.Progress)
		}
	}
	// and the offer state never recorded a kill
	offer, ok := f.board.Live(resp.OfferID)
	if !ok || len(offer.Responded) != 1 {
		t.Fatalf("offer state = %+v", offer)
	}
}

// N.5 fault convergence with REAL injected failures: the grant for one
// recipient succeeds, the second recipient's settle fails at the storage
// layer (every OCC write injected to fail), and the quest event fails
// the same way — then ONE retry of the whole batch converges: paid
// exactly once each, the quest advanced exactly once.
func TestKillSettleFaultConvergence(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	const eventID = "kill:inst-x#1#0:55"

	mk := func(user, char string) {
		if _, err := readCharacter(ctx, store, user, char, true); err != nil {
			t.Fatal(err)
		}
	}
	mk("u1", "c1")
	mk("u2", "c2")

	grant1 := SettleGrant{GrantID: eventID + ":cr_a", CharacterID: "c1", UserID: "u1", XP: 40, Gold: 2}
	grant2 := SettleGrant{GrantID: eventID + ":cr_b", CharacterID: "c2", UserID: "u2", XP: 40, Gold: 2}

	// step1: recipient1 settles fine
	if ok, err := settleOne(ctx, store, grant1); err != nil || !ok {
		t.Fatalf("step1: ok=%v err=%v", ok, err)
	}
	// step2: recipient2's write fails hard (every OCC attempt injected)
	store.writeConflicts = occAttempts
	if ok, err := settleOne(ctx, store, grant2); err == nil || ok {
		t.Fatalf("step2: ok=%v err=%v, want a hard failure", ok, err)
	}
	store.writeConflicts = 0

	// the quest event fails the same way before any retry
	store.writeConflicts = occAttempts
	_, err := mutateCharacter(ctx, store, "u1", "c1", false, func(s *CharacterState) error {
		var ch []QuestAdvance
		s.Quests.Accept(mustDef(t, "daily_patrol"), nowTick())
		s.Quests.ApplyEvent(eventID, "kill_npc", "Bandit", nowTick(), &ch)
		return nil
	})
	if err == nil {
		t.Fatal("the injected event failure did not fail")
	}
	store.writeConflicts = 0

	// ONE retry of the whole batch: grant1 is a duplicate, grant2 lands,
	// the event applies exactly once
	if ok, err := settleOne(ctx, store, grant1); err != nil || ok {
		t.Fatalf("retry grant1: ok=%v err=%v, want duplicate", ok, err)
	}
	if ok, err := settleOne(ctx, store, grant2); err != nil || !ok {
		t.Fatalf("retry grant2: ok=%v err=%v", ok, err)
	}
	_, err = mutateCharacter(ctx, store, "u1", "c1", false, func(s *CharacterState) error {
		var ch []QuestAdvance
		s.Quests.resetExpiredDaily(nowTick())
		if !s.Quests.IsActive("daily_patrol") {
			if aerr := s.Quests.Accept(mustDef(t, "daily_patrol"), nowTick()); aerr != nil {
				return aerr
			}
		}
		s.Quests.ApplyEvent(eventID, "kill_npc", "Bandit", nowTick(), &ch)
		return nil
	})
	if err != nil {
		t.Fatalf("retry event: %v", err)
	}

	// converged: both paid once, the quest advanced exactly once
	st1, _ := readCharacter(ctx, store, "u1", "c1", false)
	st2, _ := readCharacter(ctx, store, "u2", "c2", false)
	if st1.XP != 40 || st2.XP != 40 || st1.Gold != 2 || st2.Gold != 2 {
		t.Fatalf("totals = %d/%d xp, %d/%d gold, want40/40 and2/2",
			st1.XP, st2.XP, st1.Gold, st2.Gold)
	}
	if len(st1.SettledGrants) != 1 || len(st2.SettledGrants) != 1 {
		t.Fatalf("settled = %v / %v", st1.SettledGrants, st2.SettledGrants)
	}
	var ch []QuestAdvance
	applied := st1.Quests.ApplyEvent(eventID, "kill_npc", "Bandit", nowTick(), &ch)
	if applied || len(ch) != 0 {
		t.Fatalf("the replayed event advanced again: applied=%v changes=%v", applied, ch)
	}
	if got := st1.Quests.Active[0].Progress["kill_two"]; got != 1 {
		t.Fatalf("kill progress = %d, want1", got)
	}
}

// mustDef loads a quest definition or fails the test.
func mustDef(t *testing.T, id string) QuestDefinition {
	t.Helper()
	def, ok := questDef(id)
	if !ok {
		t.Fatalf("quest %s missing", id)
	}
	return def
}

// The UNNAMED offer end to end: the server derives the held quest, the
// wire carries its TITLE (a prompt reads a title, never a raw id), and
// a member with nothing active gets the Spanish refusal instead of a
// generic failure (M6-2C-03 §3).
func TestQuestShareOfferDerivesAndTitles(t *testing.T) {
	f := newShareFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	f.holdQuest(t, "u-alice", "char-alice", "ford_captain_felled")

	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":""}`)
	if code != 0 {
		t.Fatalf("unnamed offer: code=%d", code)
	}
	var resp questShareResp
	if err := json.Unmarshal([]byte(out), &resp); err != nil || !resp.OK || resp.OfferID == "" {
		t.Fatalf("offer response %q: %v", out, err)
	}
	f.drain(t)
	offers := f.rcv.Offers()
	if len(offers) != 1 || offers[0].QuestID != "ford_captain_felled" {
		t.Fatalf("receiver offers = %+v, want the derived quest", offers)
	}
	if offers[0].Title == "" {
		t.Fatal("the wire offer carries no title for the prompt")
	}

	// the OTHER member holds nothing: an unnamed offer has nothing to
	// share and says so (code9, the quest error family)
	_, code = f.callShare(t, rpcIDQuestShareOffer, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","quest_id":""}`)
	if code != 9 {
		t.Fatalf("no active quest: code=%d, want9", code)
	}
}

// A NEW offer supersedes the previous id WITH an explicit cancellation:
// the recipients' prompt for the old id dies at once — never a silent
// delete that leaves it lingering until the local TTL (M6-2C-03 §3).
func TestQuestShareSupersededOfferCancelsPrompt(t *testing.T) {
	f := newShareFixture(t)
	aRef := f.alice.CharRef

	prev := nowTick
	now := time.Now().Unix()
	nowTick = func() int64 { return now }
	defer func() { nowTick = prev }()
	f.holdQuest(t, "u-alice", "char-alice", "ford_captain_felled")

	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":"ford_captain_felled"}`)
	if code != 0 {
		t.Fatalf("first offer: code=%d", code)
	}
	var first questShareResp
	if err := json.Unmarshal([]byte(out), &first); err != nil || !first.OK {
		t.Fatalf("first response %q: %v", out, err)
	}
	f.drain(t)
	if n := len(f.rcv.Offers()); n != 1 {
		t.Fatalf("after the first offer: %d prompts, want1", n)
	}

	// past the3 s cooldown: the second offer supersedes the first id
	now += questShareCooldownSeconds
	out2, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","quest_id":"ford_captain_felled"}`)
	if code != 0 {
		t.Fatalf("second offer: code=%d", code)
	}
	var second questShareResp
	if err := json.Unmarshal([]byte(out2), &second); err != nil || !second.OK {
		t.Fatalf("second response %q: %v", out2, err)
	}
	if second.OfferID == first.OfferID {
		t.Fatal("the second offer reused the id")
	}
	f.drain(t)
	offers := f.rcv.Offers()
	if len(offers) != 1 || offers[0].OfferID != second.OfferID {
		t.Fatalf("after the supersede: prompts = %+v, want only %s", offers, second.OfferID)
	}
}

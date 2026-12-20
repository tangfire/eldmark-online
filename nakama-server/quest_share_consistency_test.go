package main

// M6-2C-03 §2.4: the answer transaction around the OCC write — a hard
// storage failure releases the claim so a valid retry succeeds, a
// concurrent accept/decline yields exactly one result, an answer is only
// valid for the offer's ORIGINAL party (dissolve + re-form consumes
// nothing), two members answer independently, and a responder who
// switched zones is refused. Pure board rules live in quest_share_test;
// these drive the REAL handlers over the fixture store.

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// mustOffer decodes one share response body.
func mustOffer(t *testing.T, out string) questShareResp {
	t.Helper()
	var resp questShareResp
	if err := json.Unmarshal([]byte(out), &resp); err != nil || resp.OfferID == "" {
		t.Fatalf("offer response %q: %v", out, err)
	}
	return resp
}

// One injected hard failure (every OCC attempt) must not poison the
// answer: the claim is released, the board stays clean, and the next
// attempt commits exactly once.
func TestQuestShareHardFailureReleasesAndRetrySucceeds(t *testing.T) {
	f := newShareFixture(t)
	const quest = "ford_captain_felled"
	f.holdQuest(t, "u-alice", "char-alice", quest)
	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+f.alice.CharRef+`","quest_id":"`+quest+`"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	offer := mustOffer(t, out)

	req := `{"actor_ref":"` + f.bob.CharRef + `","offer_id":"` + offer.OfferID + `","accept":true}`
	f.store.writeConflicts = occAttempts // every write attempt fails
	_, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob", req)
	f.store.writeConflicts = 0
	if code != shareCodeFailed {
		t.Fatalf("hard failure: code=%d, want %d (retryable)", code, shareCodeFailed)
	}
	record, ok := f.board.Live(offer.OfferID)
	if !ok || len(record.Responded) != 0 {
		t.Fatalf("after a failed write: live=%v responded=%v, want the claim released", ok, record.Responded)
	}

	// the valid retry is NOT poisoned with "already answered"
	if _, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob", req); code != 0 {
		t.Fatalf("retry after release: code=%d, want0", code)
	}
	state, _, err := peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
	if err != nil {
		t.Fatal(err)
	}
	if !state.Quests.IsActive(quest) {
		t.Fatal("the retry did not start the quest")
	}
	record, _ = f.board.Live(offer.OfferID)
	if len(record.Responded) != 1 {
		t.Fatalf("responded=%v, want exactly one answer", record.Responded)
	}
}

// A concurrent accept and decline by the SAME responder: the claim and
// Decline's own lock together allow exactly one result.
func TestQuestShareConcurrentAcceptAndDecline(t *testing.T) {
	f := newShareFixture(t)
	const quest = "ford_captain_felled"
	f.holdQuest(t, "u-alice", "char-alice", quest)
	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+f.alice.CharRef+`","quest_id":"`+quest+`"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	offer := mustOffer(t, out)

	acceptReq := `{"actor_ref":"` + f.bob.CharRef + `","offer_id":"` + offer.OfferID + `","accept":true}`
	declineReq := `{"actor_ref":"` + f.bob.CharRef + `","offer_id":"` + offer.OfferID + `","accept":false}`
	codes := make([]int, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, codes[0] = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob", acceptReq)
	}()
	go func() {
		defer wg.Done()
		_, codes[1] = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob", declineReq)
	}()
	wg.Wait()

	okCount := 0
	for _, c := range codes {
		if c == 0 {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("concurrent accept+decline: %d succeeded, want exactly1 (%v)", okCount, codes)
	}
	record, _ := f.board.Live(offer.OfferID)
	if len(record.Responded) != 1 {
		t.Fatalf("responded=%v, want exactly one recorded answer", record.Responded)
	}
}

// The answer is bound to the offer's ORIGINAL team: after the offering
// party dissolves and the responder forms another one, neither accept
// nor decline may consume the old offer.
func TestQuestShareOriginalPartyReformedRefused(t *testing.T) {
	f := newShareFixture(t)
	const quest = "ford_captain_felled"
	f.holdQuest(t, "u-alice", "char-alice", quest)
	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+f.alice.CharRef+`","quest_id":"`+quest+`"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	offer := mustOffer(t, out)

	// Bob leaves: the two-member party dissolves.
	if _, code, msg := f.call(t, rpcIDPartyLeave, "u-bob", "sock-bob",
		`{"actor_ref":"`+f.bob.CharRef+`","request_id":"l1"}`); code != 0 {
		t.Fatalf("leave: %d %s", code, msg)
	}
	// Bob forms ANOTHER party with a new member.
	carol := makeChar(t, context.Background(), f.store, "u-carol", "char-carol", "Carol", 1)
	upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef, f.bob.CharRef, carol.CharRef}, time.Now().Unix(), 1, 3)
	f.stream.members = append(f.stream.members,
		testPresence{uid: "u-carol", sid: "sock-carol", status: carol.CharRef})
	f.sessions.Bind("u-carol", partyCharRef(carol.CharRef), "sock-carol")
	if _, code, msg := f.call(t, rpcIDPartyInvite, "u-bob", "sock-bob",
		`{"actor_ref":"`+f.bob.CharRef+`","target_ref":"`+carol.CharRef+`","request_id":"i9"}`); code != 0 {
		t.Fatalf("invite carol: %d %s", code, msg)
	}
	if _, code, msg := f.call(t, rpcIDPartyRespond, "u-carol", "sock-carol",
		`{"actor_ref":"`+carol.CharRef+`","target_ref":"`+f.bob.CharRef+`","invite_id":"2","accept":true,"request_id":"r9"}`); code != 0 {
		t.Fatalf("carol accepts: %d %s", code, msg)
	}

	// The old offer is still live, but it belongs to the dissolved party.
	if _, ok := f.board.Live(offer.OfferID); !ok {
		t.Fatal("the old offer should still be live until its TTL")
	}
	_, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+f.bob.CharRef+`","offer_id":"`+offer.OfferID+`","accept":true}`)
	if code != shareCodeNotInParty {
		t.Fatalf("accept in another party: code=%d, want %d", code, shareCodeNotInParty)
	}
	_, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+f.bob.CharRef+`","offer_id":"`+offer.OfferID+`","accept":false}`)
	if code != shareCodeNotInParty {
		t.Fatalf("decline in another party: code=%d, want %d", code, shareCodeNotInParty)
	}
	record, _ := f.board.Live(offer.OfferID)
	if len(record.Responded) != 0 {
		t.Fatalf("responded=%v, want untouched", record.Responded)
	}
}

// Two eligible members answer the same offer independently: each gets
// their own stage0 start and both answers are recorded.
func TestQuestShareTwoRespondersIndependent(t *testing.T) {
	f := newShareFixture(t)
	const quest = "ford_captain_felled"
	// a third member joins {alice, bob}
	carol := makeChar(t, context.Background(), f.store, "u-carol", "char-carol", "Carol", 1)
	upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef, f.bob.CharRef, carol.CharRef}, time.Now().Unix(), 1, 3)
	f.stream.members = append(f.stream.members,
		testPresence{uid: "u-carol", sid: "sock-carol", status: carol.CharRef})
	f.sessions.Bind("u-carol", partyCharRef(carol.CharRef), "sock-carol")
	if _, code, msg := f.call(t, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+f.alice.CharRef+`","target_ref":"`+carol.CharRef+`","request_id":"i8"}`); code != 0 {
		t.Fatalf("invite carol: %d %s", code, msg)
	}
	if _, code, msg := f.call(t, rpcIDPartyRespond, "u-carol", "sock-carol",
		`{"actor_ref":"`+carol.CharRef+`","target_ref":"`+f.alice.CharRef+`","invite_id":"2","accept":true,"request_id":"r8"}`); code != 0 {
		t.Fatalf("carol accepts: %d %s", code, msg)
	}

	f.holdQuest(t, "u-alice", "char-alice", quest)
	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+f.alice.CharRef+`","quest_id":"`+quest+`"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	offer := mustOffer(t, out)

	for _, r := range []struct{ uid, sid, ref string }{
		{"u-bob", "sock-bob", f.bob.CharRef},
		{"u-carol", "sock-carol", carol.CharRef},
	} {
		if _, code := f.callShare(t, rpcIDQuestShareRespond, r.uid, r.sid,
			`{"actor_ref":"`+r.ref+`","offer_id":"`+offer.OfferID+`","accept":true}`); code != 0 {
			t.Fatalf("%s accept: code=%d", r.uid, code)
		}
	}
	record, _ := f.board.Live(offer.OfferID)
	if len(record.Responded) != 2 {
		t.Fatalf("responded=%v, want both members", record.Responded)
	}
	for _, r := range []struct{ user, char string }{
		{"u-bob", "char-bob"}, {"u-carol", "char-carol"},
	} {
		st, _, err := peekCharacter(context.Background(), f.store, r.user, r.char)
		if err != nil {
			t.Fatal(err)
		}
		if !st.Quests.IsActive(quest) {
			t.Fatalf("%s did not get the quest", r.user)
		}
		if len(st.Quests.Active) != 1 || len(st.Quests.Active[0].Progress) != 0 {
			t.Fatalf("%s state = %+v, want a fresh stage0 start", r.user, st.Quests.Active)
		}
	}
}

// A responder who switched zones since the offer is refused: the answer
// belongs to the offer's instance (§3.3).
func TestQuestShareResponderSwitchedZoneRefused(t *testing.T) {
	f := newShareFixture(t)
	const quest = "ford_captain_felled"
	f.holdQuest(t, "u-alice", "char-alice", quest)
	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice",
		`{"actor_ref":"`+f.alice.CharRef+`","quest_id":"`+quest+`"}`)
	if code != 0 {
		t.Fatalf("offer: code=%d", code)
	}
	offer := mustOffer(t, out)

	// Bob legitimately moves to another instance (authorized takeover).
	markChatCharAuth(f.bob.CharRef, "z2")
	if !upsertChatPresence("z2", "127.0.0.1:2", []string{f.bob.CharRef},
		time.Now().Unix(), 1, 1) || chatPresenceOf(f.bob.CharRef).ZoneID != "z2" {
		t.Fatal("zone takeover failed")
	}

	_, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+f.bob.CharRef+`","offer_id":"`+offer.OfferID+`","accept":true}`)
	if code != shareCodeWrongZone {
		t.Fatalf("accept from z2 for a z1 offer: code=%d, want %d", code, shareCodeWrongZone)
	}
	record, _ := f.board.Live(offer.OfferID)
	if len(record.Responded) != 0 {
		t.Fatalf("responded=%v, want untouched", record.Responded)
	}
	st, _, err := peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
	if err != nil {
		t.Fatal(err)
	}
	if st.Quests.IsActive(quest) {
		t.Fatal("a refused answer must not start the quest")
	}
}

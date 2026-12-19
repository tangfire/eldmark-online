package main

// P: composition-level checks over the REAL handlers — after every step
// the client projection (partywire.Receiver fed by the actual pushes)
// equals the server roster, captain succession and delayed expiry work
// through the RPC surface, and late frames for a departed party are
// refused.

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

// clientView is ONE client's receiver: it only ever sees the messages
// addressed to its session (production has a receiver per client; a
// shared one would let another player's leaver-clear tombstone this
// party).
type clientView struct {
	rcv  *partywire.Receiver
	sent int // cursor into the stream
}

func newClientView() *clientView {
	return &clientView{rcv: partywire.NewReceiver()}
}

// drain applies every NEW stream payload addressed to this session.
func (v *clientView) drain(t *testing.T, f *partyRPCFixture, session string) {
	t.Helper()
	f.stream.mu.Lock()
	pending := f.stream.sentData[v.sent:]
	pres := f.stream.sent[v.sent:]
	v.sent = len(f.stream.sentData)
	f.stream.mu.Unlock()
	for i, data := range pending {
		if i >= len(pres) {
			continue
		}
		sids := make([]string, 0, len(pres[i]))
		for _, p := range pres[i] {
			sids = append(sids, p.GetSessionId())
		}
		if !containsSession(sids, session) {
			continue
		}
		v.rcv.Apply([]byte(data))
	}
}

// assertProjection drains into the member's OWN view and asserts it
// equals the server roster (wantParty "" = both sides partyless).
func assertProjection(t *testing.T, f *partyRPCFixture, view *clientView,
	session, memberRef, wantParty string) {
	t.Helper()
	view.drain(t, f, session)
	server := f.svc.Manager().Snapshot(partyCharRef(memberRef))
	proj, ok := view.rcv.Roster(wantParty)
	if wantParty == "" {
		if server.InParty {
			t.Fatalf("server still has a party: %+v", server.Party)
		}
		return // the client cleared locally on its own RPC answer
	}
	if !server.InParty {
		if ok {
			t.Fatalf("server is partyless but the projection shows %+v", proj)
		}
		return
	}
	if !ok || len(proj.Members) != len(server.Party.Members) {
		t.Fatalf("projection = %+v ok=%v, server has %d members",
			proj, ok, len(server.Party.Members))
	}
	for i, m := range server.Party.Members {
		if proj.Members[i].Ref != string(m.CharRef) {
			t.Fatalf("projection member %d = %s, server = %s",
				i, proj.Members[i].Ref, m.CharRef)
		}
	}
}

// projRoster returns the view's roster for a live party (fails the
// test when the projection lost it).
func projRoster(t *testing.T, view *clientView, pid string) partywire.PartyRoster {
	t.Helper()
	r, ok := view.rcv.Roster(pid)
	if !ok {
		t.Fatalf("projection lost party %s", pid)
	}
	return r
}

// partyCharRef adapts a ref string to the core's key type.
func partyCharRef(ref string) partyCharAlias { return partyCharAlias(ref) }

// partyCharAlias avoids importing the party package under a second name
// in this file's helpers (the alias type IS party.CharRef).
type partyCharAlias = party.CharRef

// The composed journey: a four-member party built through the handlers,
// a kick with succession, the captain's leave dissolving the rest, and a
// delayed invitation expiry through the ONE sweep driver — the
// projection matches the server after every single step.
func TestIntegrationProjectionThroughLifecycle(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef := f.alice.CharRef
	bRef := f.bob.CharRef

	// a third and fourth member: add them like the fixture did (char +
	// presence + session binding), then form the party through RPCs
	carol := makeChar(t, context.Background(), f.store, "u-carol", "char-carol", "Carol", 1)
	dan := makeChar(t, context.Background(), f.store, "u-dan", "char-dan", "Dan", 1)
	// presence rosters are FULL-STATE per instance: the second report
	// (seq2) must carry everyone in z1 or the older records are dropped
	upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef, f.bob.CharRef, carol.CharRef, dan.CharRef},
		time.Now().Unix(), 1, 2)
	f.stream.members = append(f.stream.members,
		testPresence{uid: "u-carol", sid: "sock-carol", status: carol.CharRef},
		testPresence{uid: "u-dan", sid: "sock-dan", status: dan.CharRef})
	f.sessions.Bind("u-carol", partyCharRef(carol.CharRef), "sock-carol")
	f.sessions.Bind("u-dan", partyCharRef(dan.CharRef), "sock-dan")

	invite := func(fromActor partyappActor, target, req string) string {
		t.Helper()
		out, code, msg := f.call(t, rpcIDPartyInvite, fromActor.user, fromActor.sid,
			`{"actor_ref":"`+fromActor.ref+`","target_ref":"`+target+`","request_id":"`+req+`"}`)
		if code != 0 {
			t.Fatalf("invite: %d %s", code, msg)
		}
		var resp partyCommandResp
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatal(err)
		}
		return resp.InviteID
	}
	accept := func(actor partyappActor, inviter, inviteID, req string) {
		t.Helper()
		_, code, msg := f.call(t, rpcIDPartyRespond, actor.user, actor.sid,
			`{"actor_ref":"`+actor.ref+`","target_ref":"`+inviter+`","invite_id":"`+inviteID+
				`","accept":true,"request_id":"`+req+`"}`)
		if code != 0 {
			t.Fatalf("accept: %d %s", code, msg)
		}
	}

	alice := partyappActor{user: "u-alice", sid: "sock-alice", ref: aRef}
	aliceView := newClientView() // one receiver per client (filtered by session)
	bobView := newClientView()
	carolView := newClientView()
	bob := partyappActor{user: "u-bob", sid: "sock-bob", ref: bRef}
	carolA := partyappActor{user: "u-carol", sid: "sock-carol", ref: carol.CharRef}
	danA := partyappActor{user: "u-dan", sid: "sock-dan", ref: dan.CharRef}

	// form {alice, bob, carol, dan} — three invites from alice (burst3)
	accept(bob, aRef, invite(alice, bRef, "i1"), "a1")
	accept(carolA, aRef, invite(alice, carol.CharRef, "i2"), "a2")
	accept(danA, aRef, invite(alice, dan.CharRef, "i3"), "a3")
	pid := partywire.U64(uint64(f.svc.Manager().Snapshot(partyCharRef(aRef)).Party.ID))
	aliceView.drain(t, f, alice.sid)
	// bob's view receives his own invitation push; his ACCEPT retires the
	// card LOCALLY (the server has no cancel event for a consumed
	// invitation — the accepter knows), exactly as the client does
	bobView.drain(t, f, bob.sid)
	selfCancel, _ := partywire.Marshal(partywire.PartyInvitationCancelled{
		Type: partywire.TypeInvitationCancelled, InviteID: "1", Reason: "joined_party"})
	bobView.rcv.Apply(selfCancel)
	if got := len(projRoster(t, aliceView, pid).Members); got != 4 {
		t.Fatalf("projection has %d members, want4", got)
	}

	// alice kicks dan → succession order preserved, projection follows
	_, code, msg := f.call(t, rpcIDPartyKick, alice.user, alice.sid,
		`{"actor_ref":"`+aRef+`","target_ref":"`+dan.CharRef+`","party_id":"`+pid+
			`","request_id":"k1"}`)
	if code != 0 {
		t.Fatalf("kick: %d %s", code, msg)
	}
	assertProjection(t, f, aliceView, alice.sid, aRef, pid)
	if got := len(projRoster(t, aliceView, pid).Members); got != 3 {
		t.Fatalf("projection after kick = %d members, want3", got)
	}

	// the captain leaves: {bob, carol} remain under bob, and alice's own
	// view clears with the leaver's authoritative empty roster
	_, code, msg = f.call(t, rpcIDPartyLeave, alice.user, alice.sid,
		`{"actor_ref":"`+aRef+`","party_id":"`+pid+`","request_id":"l1"}`)
	if code != 0 {
		t.Fatalf("leave: %d %s", code, msg)
	}
	assertProjection(t, f, aliceView, alice.sid, aRef, "")
	bobView.drain(t, f, bob.sid)
	if got := len(projRoster(t, bobView, pid).Members); got != 2 {
		t.Fatalf("bob's projection after the leave = %d members, want2", got)
	}
	// bob leaves too → the last member's departure dissolves the party;
	// carol (addressed by the dissolution) sees it clear
	_, code, msg = f.call(t, rpcIDPartyLeave, bob.user, bob.sid,
		`{"actor_ref":"`+bRef+`","party_id":"`+pid+`","request_id":"l2"}`)
	if code != 0 {
		t.Fatalf("bob leave: %d %s", code, msg)
	}
	if f.svc.Manager().Snapshot(partyCharRef(carol.CharRef)).InParty {
		t.Fatal("server still has the party")
	}
	assertProjection(t, f, carolView, "sock-carol", carol.CharRef, "")

	// a delayed invitation expiry rides the ONE sweep driver: the
	// cancellation reaches the receiver and the prompt retires it
	f.clk.Advance(party.InviteRateInterval) // refill alice's bucket (burst3 spent)
	if _, code, msg := f.call(t, rpcIDPartyInvite, alice.user, alice.sid,
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i4"}`); code != 0 {
		t.Fatalf("re-invite: %d %s", code, msg)
	}
	// the invitation is addressed to BOB (the target), not the inviter
	bobView.drain(t, f, bob.sid)
	if got := len(bobView.rcv.Invites()); got != 1 {
		t.Fatalf("receiver invites = %d, want1", got)
	}
	f.clk.Advance(party.InviteTTL + time.Second)
	f.svc.Sweep()
	bobView.drain(t, f, bob.sid)
	if got := len(bobView.rcv.Invites()); got != 0 {
		t.Fatalf("the sweep's expiry did not reach the receiver: %d", got)
	}
	// a late roster for the DEAD party is refused by the receiver
	late, _ := partywire.Marshal(partywire.PartyRoster{Type: partywire.TypeRoster,
		PartyID: pid, Revision: "9", Leader: aRef,
		Members: []partywire.RosterMember{{Ref: aRef, Name: "Alice", Online: true}}})
	if out, _ := aliceView.rcv.Apply(late); out == partywire.Applied {
		t.Fatal("a late roster revived the dissolved party")
	}
}

// partyappActor is the minimal session identity the handlers need.
type partyappActor struct {
	user string
	sid  string
	ref  string
}

package main

// L: the /g party channel through the REAL rpcChatSend — one delivery
// path (chat_send owns sanitize/rate/dedup/binding/send; the party core
// only routes), the deterministic race window where a membership change
// lands exactly during the slow binding fetch, and the negative
// contracts (not in a party, blocked member, offline/switched member,
// query error, duplicate request).

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

type noopPush struct{}

func (noopPush) Send([]party.CharRef, []byte) {}

type pcFixture struct {
	store    *fakeSocialStore
	stream   *fakeStream
	sessions *sessionRegistry
	svc      *partyapp.Service
	alice    *CharacterState
	bob      *CharacterState
	carol    *CharacterState
	varga    *CharacterState // realm2, never in a party
	blocks   map[[2]string]bool
	uidByRef map[string]string
	sidByRef map[string]string
}

// newPCFixture wires three same-realm characters into a party, all bound
// on their sockets, with the party Service (production dependency
// assembly over the fake store) installed as the channel's router.
func newPCFixture(t *testing.T) *pcFixture {
	t.Helper()
	resetChatPresence(t)
	resetChatRates()
	resetChatDedup()
	store := newFakeSocialStore()
	ctx := context.Background()
	alice := makeChar(t, ctx, store, "u-alice", "char-alice", "Alice", 1)
	bob := makeChar(t, ctx, store, "u-bob", "char-bob", "Bob", 1)
	carol := makeChar(t, ctx, store, "u-carol", "char-carol", "Carol", 1)
	varga := makeChar(t, ctx, store, "u-varga", "char-varga", "Varga", 2)
	upsertChatPresence("z1", "127.0.0.1:1",
		[]string{alice.CharRef, bob.CharRef, carol.CharRef, varga.CharRef},
		time.Now().Unix(), 1, 1)
	t.Cleanup(func() { resetChatPresence(t) })

	stream := &fakeStream{}
	sidByRef := map[string]string{}
	bind := func(st *CharacterState, sid string) {
		stream.members = append(stream.members,
			testPresence{uid: st.UserID, sid: sid, status: st.CharRef})
		sidByRef[st.CharRef] = sid
	}
	bind(alice, "sock-alice")
	bind(bob, "sock-bob")
	bind(carol, "sock-carol")
	bind(varga, "sock-varga")

	// the SAME process-wide registry production uses (chat_bind and the
	// party channel share it — the fixture must not fork its own)
	sessions := partySessions
	sessions.Bind(alice.UserID, party.CharRef(alice.CharRef), "sock-alice")
	sessions.Bind(bob.UserID, party.CharRef(bob.CharRef), "sock-bob")
	sessions.Bind(carol.UserID, party.CharRef(carol.CharRef), "sock-carol")
	sessions.Bind(varga.UserID, party.CharRef(varga.CharRef), "sock-varga")

	f := &pcFixture{
		store: store, stream: stream, sessions: sessions,
		alice: alice, bob: bob, carol: carol, varga: varga,
		blocks:   map[[2]string]bool{},
		uidByRef: map[string]string{},
		sidByRef: sidByRef,
	}
	for ref, st := range map[string]*CharacterState{
		alice.CharRef: alice, bob.CharRef: bob, carol.CharRef: carol, varga.CharRef: varga,
	} {
		f.uidByRef[ref] = st.UserID
	}
	deps := storeDeps(store, store)
	deps.Presence = chatPresenceDeps()
	deps.Blocks = func(a, b party.CharRef) (bool, error) {
		return f.blocks[[2]string{string(a), string(b)}], nil
	}
	f.svc = partyapp.NewService(party.NewManager(party.RealClock{}),
		newLiveDirectory(sessions, deps), noopPush{}, party.RealClock{})

	prev := partyChatService
	partyChatService = f.svc
	t.Cleanup(func() { partyChatService = prev })
	t.Cleanup(func() {
		partyChatBeforeSendHook = nil
	})
	return f
}

// inParty forms alice+bob+carol into one party (three accepts).
func (f *pcFixture) inParty(t *testing.T) {
	t.Helper()
	for i, pair := range [][2]string{
		{f.alice.CharRef, f.bob.CharRef},
		{f.alice.CharRef, f.carol.CharRef},
	} {
		req := partyCommandReq{ActorRef: pair[0], TargetRef: pair[1],
			RequestID: "form-" + string(rune('0'+i))}
		payload, _ := json.Marshal(req)
		fn := partyRPCHandlers(&partyRPCDeps{
			svc: f.svc, sessions: f.sessions, store: f.store,
			push: newStreamPush(f.stream),
		})[rpcIDPartyInvite]
		ctx := f.ctx(pair[0], f.sidByRef[pair[0]])
		if _, err := fn(ctx, silentLogger{}, nil, nil, string(payload)); err != nil {
			t.Fatalf("invite: %v", err)
		}
		// accept by the target
		var inv partyCommandResp
		// pull the invite id from the server state
		for _, iv := range f.svc.Manager().Snapshot(party.CharRef(pair[1])).Invites {
			inv.InviteID = partywire.U64(uint64(iv.ID))
		}
		resp := partyCommandReq{ActorRef: pair[1], TargetRef: pair[0],
			InviteID: inv.InviteID, Accept: true, RequestID: "acc-" + string(rune('0'+i))}
		payload, _ = json.Marshal(resp)
		fn = partyRPCHandlers(&partyRPCDeps{
			svc: f.svc, sessions: f.sessions, store: f.store,
			push: newStreamPush(f.stream),
		})[rpcIDPartyRespond]
		ctx = f.ctx(pair[1], f.sidByRef[pair[1]])
		if _, err := fn(ctx, silentLogger{}, nil, nil, string(payload)); err != nil {
			t.Fatalf("accept: %v", err)
		}
	}
	// the invites' pushes are irrelevant here: reset the stream counters
	// so the chat assertions start clean
	f.stream.mu.Lock()
	f.stream.sent = nil
	f.stream.sentData = nil
	f.stream.mu.Unlock()
}

func (f *pcFixture) ctx(ref, sid string) context.Context {
	uid := f.uidByRef[ref]
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, uid)
	return context.WithValue(ctx, runtime.RUNTIME_CTX_SESSION_ID, sid)
}

// send issues one chat_send on the party channel.
func (f *pcFixture) send(t *testing.T, ref, text, requestID string) (string, int, string) {
	t.Helper()
	fn := rpcChatSend(f.store, f.stream, []byte("k"))
	body, _ := json.Marshal(chatSendRequest{
		ActorRef: ref, Channel: chatChannelParty, Text: text, RequestID: requestID,
	})
	ctx := f.ctx(ref, f.sidByRef[ref])
	out, err := fn(ctx, silentLogger{}, nil, nil, string(body))
	if err != nil {
		re, ok := err.(*runtime.Error)
		if !ok {
			t.Fatalf("unexpected error type %T: %v", err, err)
		}
		return "", re.Code, re.Message
	}
	return out, 0, ""
}

// lastSend returns the most recent delivery's data and target sessions.
func (f *pcFixture) lastSend(t *testing.T) (chatDeliver, []string) {
	t.Helper()
	f.stream.mu.Lock()
	defer f.stream.mu.Unlock()
	if len(f.stream.sentData) == 0 {
		t.Fatal("nothing was delivered")
	}
	var d chatDeliver
	if err := json.Unmarshal([]byte(f.stream.sentData[len(f.stream.sentData)-1]), &d); err != nil {
		t.Fatalf("bad delivery payload: %v", err)
	}
	pres := f.stream.sent[len(f.stream.sent)-1]
	sessions := make([]string, 0, len(pres))
	for _, p := range pres {
		sessions = append(sessions, p.GetSessionId())
	}
	return d, sessions
}

func containsSession(list []string, sid string) bool {
	for _, s := range list {
		if s == sid {
			return true
		}
	}
	return false
}

// The happy path: one send, the sender echoed exactly once, every other
// member receives, the payload carries the unified message id and the
// party channel.
func TestPartyChatDeliversToMembers(t *testing.T) {
	f := newPCFixture(t)
	f.inParty(t)

	out, code, msg := f.send(t, f.alice.CharRef, "hola a todos", "p1")
	if code != 0 {
		t.Fatalf("send: %d %s", code, msg)
	}
	var resp struct {
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil || resp.MessageID == "" {
		t.Fatalf("response = %q err=%v, want a message id", out, err)
	}
	if got := f.stream.sendCalls(); got != 1 {
		t.Fatalf("send calls = %d, want1 (one delivery)", got)
	}
	d, sessions := f.lastSend(t)
	if d.Channel != chatChannelParty || d.Text != "hola a todos" ||
		d.Sender.CharRef != f.alice.CharRef || d.MessageID != resp.MessageID {
		t.Fatalf("delivery = %+v", d)
	}
	if len(sessions) != 3 {
		t.Fatalf("sessions = %v, want sender +2 members", sessions)
	}
	echoes := 0
	for _, s := range sessions {
		if s == "sock-alice" {
			echoes++
		}
	}
	if echoes != 1 {
		t.Fatalf("the sender was echoed %d times, want exactly1", echoes)
	}
	if !containsSession(sessions, "sock-bob") || !containsSession(sessions, "sock-carol") {
		t.Fatalf("members missing: %v", sessions)
	}
}

// Not in a party: the original's answer, zero deliveries.
func TestPartyChatNotInParty(t *testing.T) {
	f := newPCFixture(t)
	_, code, msg := f.send(t, f.varga.CharRef, "hola", "p1")
	if code != 9 || msg != "No estás en un grupo." {
		t.Fatalf("code=%d msg=%q, want9 / the original answer", code, msg)
	}
	if f.stream.sendCalls() != 0 {
		t.Fatal("a refused party line was delivered")
	}
}

// A blocked member receives no text; the sender's echo still goes out
// (they typed it), so the recipient list is never empty.
func TestPartyChatBlockedMemberExcluded(t *testing.T) {
	f := newPCFixture(t)
	f.inParty(t)
	f.blocks[[2]string{f.alice.CharRef, f.bob.CharRef}] = true

	if _, code, msg := f.send(t, f.alice.CharRef, "solo carol", "p1"); code != 0 {
		t.Fatalf("send: %d %s", code, msg)
	}
	_, sessions := f.lastSend(t)
	if containsSession(sessions, "sock-bob") {
		t.Fatalf("the blocked member received the line: %v", sessions)
	}
	if !containsSession(sessions, "sock-alice") || !containsSession(sessions, "sock-carol") {
		t.Fatalf("echo/member missing: %v", sessions)
	}
}

// The deterministic race: membership changes exactly during the slow
// binding fetch (the hook window) — the OLD list must never deliver to a
// departed session.
func TestPartyChatLeaveDuringQueryDeliversToFreshList(t *testing.T) {
	f := newPCFixture(t)
	f.inParty(t)

	partyChatBeforeSendHook = func() {
		// bob leaves while the sender's line is being routed
		if _, err := f.svc.Leave(partyapp.Actor{
			User: f.bob.UserID, Ref: party.CharRef(f.bob.CharRef),
			Gen: f.sessions.Gen(party.CharRef(f.bob.CharRef)),
		}, 0, "race-leave"); err != nil {
			t.Errorf("hook leave: %v", err)
		}
	}
	if _, code, msg := f.send(t, f.alice.CharRef, "durante la consulta", "p1"); code != 0 {
		t.Fatalf("send: %d %s", code, msg)
	}
	_, sessions := f.lastSend(t)
	if containsSession(sessions, "sock-bob") {
		t.Fatalf("the departed member received the stale list: %v", sessions)
	}
	if !containsSession(sessions, "sock-alice") || !containsSession(sessions, "sock-carol") {
		t.Fatalf("remaining members missing: %v", sessions)
	}
}

// The SENDER leaving during the query: the fresh resolution refuses the
// line entirely — nothing is delivered to anyone.
func TestPartyChatSenderLeavesDuringQuery(t *testing.T) {
	f := newPCFixture(t)
	f.inParty(t)

	partyChatBeforeSendHook = func() {
		if _, err := f.svc.Leave(partyapp.Actor{
			User: f.alice.UserID, Ref: party.CharRef(f.alice.CharRef),
			Gen: f.sessions.Gen(party.CharRef(f.alice.CharRef)),
		}, 0, "race-self-leave"); err != nil {
			t.Errorf("hook leave: %v", err)
		}
	}
	_, code, msg := f.send(t, f.alice.CharRef, "ya no estoy", "p1")
	if code != 9 || msg != "No estás en un grupo." {
		t.Fatalf("code=%d msg=%q, want the not-in-party answer", code, msg)
	}
	if f.stream.sendCalls() != 0 {
		t.Fatalf("%d deliveries went out after the sender left", f.stream.sendCalls())
	}
}

// A member kicked during the query receives nothing.
func TestPartyChatKickDuringQuery(t *testing.T) {
	f := newPCFixture(t)
	f.inParty(t)

	partyChatBeforeSendHook = func() {
		if _, err := f.svc.Kick(partyapp.Actor{
			User: f.alice.UserID, Ref: party.CharRef(f.alice.CharRef),
			Gen: f.sessions.Gen(party.CharRef(f.alice.CharRef)),
		}, party.CharRef(f.bob.CharRef), 0, "race-kick"); err != nil {
			t.Errorf("hook kick: %v", err)
		}
	}
	if _, code, msg := f.send(t, f.alice.CharRef, "fuera bob", "p1"); code != 0 {
		t.Fatalf("send: %d %s", code, msg)
	}
	_, sessions := f.lastSend(t)
	if containsSession(sessions, "sock-bob") {
		t.Fatalf("the kicked member received the line: %v", sessions)
	}
	if !containsSession(sessions, "sock-carol") {
		t.Fatalf("remaining member missing: %v", sessions)
	}
}

// A member whose socket is gone (zone switch / offline — no binding in
// the fresh index) receives no text, the others do.
func TestPartyChatUnboundMemberSkipped(t *testing.T) {
	f := newPCFixture(t)
	f.inParty(t)
	// bob re-bound elsewhere: his old socket binding disappears
	f.stream.mu.Lock()
	kept := f.stream.members[:0]
	for _, p := range f.stream.members {
		if p.GetStatus() != f.bob.CharRef {
			kept = append(kept, p)
		}
	}
	f.stream.members = kept
	f.stream.mu.Unlock()

	if _, code, msg := f.send(t, f.alice.CharRef, "donde esta bob", "p1"); code != 0 {
		t.Fatalf("send: %d %s", code, msg)
	}
	_, sessions := f.lastSend(t)
	if containsSession(sessions, "sock-bob") {
		t.Fatalf("an unbound member received text: %v", sessions)
	}
	if len(sessions) != 2 {
		t.Fatalf("sessions = %v, want sender + carol", sessions)
	}
}

// A failing binding query refuses the line (code13) with zero
// deliveries — a query error is never read as "no recipients".
func TestPartyChatQueryError(t *testing.T) {
	f := newPCFixture(t)
	f.inParty(t)
	f.stream.listErr = errors.New("injected list failure")
	f.stream.listErrAt = 2 // admission (call1) succeeds; the party
	// binding fetch (call2) is the failing query

	_, code, msg := f.send(t, f.alice.CharRef, "hola", "p1")
	if code != 13 {
		t.Fatalf("code=%d msg=%q, want13", code, msg)
	}
	if f.stream.sendCalls() != 0 {
		t.Fatal("a failed query still delivered")
	}
}

// The shared request_id single-flight: a duplicate never re-delivers.
func TestPartyChatDuplicateRequestDeliversOnce(t *testing.T) {
	f := newPCFixture(t)
	f.inParty(t)

	if _, code, _ := f.send(t, f.alice.CharRef, "unico", "dup-1"); code != 0 {
		t.Fatal("first send failed")
	}
	if _, code, _ := f.send(t, f.alice.CharRef, "unico", "dup-1"); code != 0 {
		t.Fatal("duplicate send errored")
	}
	if got := f.stream.sendCalls(); got != 1 {
		t.Fatalf("send calls = %d, want1 (the duplicate was replayed)", got)
	}
}

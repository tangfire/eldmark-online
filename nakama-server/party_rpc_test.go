package main

// K: the six registered handlers end to end — request decode → session
// auth → resolveOwnRef → the session-issued generation guard → the real
// Service → JSON response — with every pushed payload fed into a
// partywire.Receiver, proving the CLIENT projection equals the SERVER
// roster. Also: stale-connection refusal through the real session ids,
// push failures observable + snapshot recovery, the single expiry
// ticker (double-start refused, stop ends it), and the empty-recipient
// no-broadcast rule.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

type partyRPCFixture struct {
	store    *fakeSocialStore
	stream   *fakeStream
	sessions *sessionRegistry
	push     *streamPush
	svc      *partyapp.Service
	handlers map[string]nakamaRpcFunc
	alice    *CharacterState
	bob      *CharacterState
	rcv      *partywire.Receiver
	drained  int     // cursor into stream.sentData
	clk      *jClock // the Service's injectable clock (expiry tests)
}

func newPartyRPCFixture(t *testing.T) *partyRPCFixture {
	t.Helper()
	resetChatPresence(t)
	store := newFakeSocialStore()
	ctx := context.Background()
	alice := makeChar(t, ctx, store, "u-alice", "char-alice", "Alice", 1)
	bob := makeChar(t, ctx, store, "u-bob", "char-bob", "Bob", 1)
	upsertChatPresence("z1", "127.0.0.1:1",
		[]string{alice.CharRef, bob.CharRef}, time.Now().Unix(), 1, 1)
	t.Cleanup(func() { resetChatPresence(t) })

	stream := &fakeStream{}
	stream.members = append(stream.members,
		testPresence{uid: "u-alice", sid: "sock-alice", status: alice.CharRef},
		testPresence{uid: "u-bob", sid: "sock-bob", status: bob.CharRef})

	sessions := newSessionRegistry()
	// the socket binds (what rpcChatBind does in production)
	sessions.Bind("u-alice", party.CharRef(alice.CharRef), "sock-alice")
	sessions.Bind("u-bob", party.CharRef(bob.CharRef), "sock-bob")

	push := newStreamPush(stream)
	// the PRODUCTION dependency assembly over the fake store; the clock is
	// injectable so expiry paths can be driven without real time
	clk := &jClock{t: time.Unix(1700000000, 0)}
	deps := storeDeps(store, store)
	deps.Presence = chatPresenceDeps()
	svc := partyapp.NewService(party.NewManager(clk),
		newLiveDirectory(sessions, deps), push, clk)
	f := &partyRPCFixture{
		store: store, stream: stream, sessions: sessions, push: push,
		svc: svc, alice: alice, bob: bob, rcv: partywire.NewReceiver(),
		clk: clk,
	}
	f.handlers = partyRPCHandlers(&partyRPCDeps{
		svc: svc, sessions: sessions, store: store, push: push,
	})
	return f
}

// call invokes a registered handler with a full session context (the
// same shape Nakama builds for a realtime RPC).
func (f *partyRPCFixture) call(t *testing.T, id, uid, sessionID, payload string) (string, int, string) {
	t.Helper()
	fn, ok := f.handlers[id]
	if !ok {
		t.Fatalf("rpc %s not registered", id)
	}
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, uid)
	if sessionID != "" {
		ctx = context.WithValue(ctx, runtime.RUNTIME_CTX_SESSION_ID, sessionID)
	}
	out, err := fn(ctx, silentLogger{}, nil, nil, payload)
	if err != nil {
		re, ok := err.(*runtime.Error)
		if !ok {
			t.Fatalf("%s: unexpected error type %T: %v", id, err, err)
		}
		return "", re.Code, re.Message
	}
	return out, 0, ""
}

func mustRPC(t *testing.T, f *partyRPCFixture, id, uid, sessionID, payload string) partyCommandResp {
	t.Helper()
	out, code, msg := f.call(t, id, uid, sessionID, payload)
	if code != 0 {
		t.Fatalf("%s: error %d %s", id, code, msg)
	}
	var resp partyCommandResp
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("%s: bad response %q: %v", id, out, err)
	}
	if !resp.OK {
		t.Fatalf("%s: response not ok: %+v", id, resp)
	}
	return resp
}

// drain feeds every not-yet-seen stream payload into the receiver (the
// client projection) and returns how many were applied.
func (f *partyRPCFixture) drain(t *testing.T) int {
	t.Helper()
	f.stream.mu.Lock()
	pending := append([]string(nil), f.stream.sentData[f.drained:]...)
	f.drained = len(f.stream.sentData)
	f.stream.mu.Unlock()
	n := 0
	for _, data := range pending {
		if out, _ := f.rcv.Apply([]byte(data)); out == partywire.Applied {
			n++
		}
	}
	return n
}

// rosterRefs renders the receiver's projection of one party for
// comparison with the server snapshot.
func rosterRefs(rcv *partywire.Receiver, pid string) []string {
	r, ok := rcv.Roster(pid)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(r.Members))
	for _, m := range r.Members {
		out = append(out, m.Ref)
	}
	return out
}

func serverRefs(svc *partyapp.Service, ref party.CharRef) []string {
	snap := svc.Manager().Snapshot(ref)
	if !snap.InParty {
		return nil
	}
	out := make([]string, 0, len(snap.Party.Members))
	for _, m := range snap.Party.Members {
		out = append(out, string(m.CharRef))
	}
	return out
}

// The full journey through the registered functions: invite → accept →
// leave, every step projected through the wire into the Receiver, with
// the receiver's roster always equal to the server's.
func TestPartyRPCFlowMatchesReceiver(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef

	// invite (ids travel as strings)
	out, code, msg := f.call(t, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)
	if code != 0 {
		t.Fatalf("invite: %d %s", code, msg)
	}
	var inv partyCommandResp
	if err := json.Unmarshal([]byte(out), &inv); err != nil || !inv.OK || inv.InviteID == "" {
		t.Fatalf("invite response: %q err=%v", out, err)
	}
	f.drain(t)
	if got := f.rcv.Invites(); len(got) != 1 || got[0].InviteID != inv.InviteID {
		t.Fatalf("receiver invites = %+v, want %s", got, inv.InviteID)
	}

	// accept (the invite_id round-trip is mandatory)
	mustRPC(t, f, rpcIDPartyRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","target_ref":"`+aRef+`","invite_id":"`+inv.InviteID+
			`","accept":true,"request_id":"r1"}`)
	f.drain(t)
	pid := f.svc.Manager().Snapshot(party.CharRef(aRef)).Party.ID
	got := rosterRefs(f.rcv, partywire.U64(uint64(pid)))
	want := serverRefs(f.svc, party.CharRef(aRef))
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("receiver roster = %v, server = %v", got, want)
	}

	// the captain leaves with the bound party id: the leaver's clear
	// message must apply on the receiver (revision-0 empty roster)
	mustRPC(t, f, rpcIDPartyLeave, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","party_id":"`+partywire.U64(uint64(pid))+
			`","request_id":"l1"}`)
	f.drain(t)
	if _, ok := f.rcv.Roster(partywire.U64(uint64(pid))); ok {
		t.Fatalf("the leaver still projects a roster: %+v", rosterRefs(f.rcv, partywire.U64(uint64(pid))))
	}
	if f.svc.Manager().Snapshot(party.CharRef(aRef)).InParty {
		t.Fatal("server still has the party")
	}
}

// A stale CONNECTION (an old socket id after a takeover) is refused with
// the wrong-session code — the generation comes from the session
// registry's issue map, never from the payload.
func TestPartyRPCStaleConnectionRefused(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef

	mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)

	// the account's character is re-bound on a NEW socket (takeover)
	f.sessions.Bind("u-alice", party.CharRef(aRef), "sock-alice-2")

	// the OLD socket's request is refused: code42, nothing changes
	_, code, _ := f.call(t, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i2"}`)
	if code != partyCodeWrongSession {
		t.Fatalf("old socket invite: code=%d, want %d", code, partyCodeWrongSession)
	}
	if got := len(f.svc.Manager().Snapshot(party.CharRef(bRef)).Invites); got != 1 {
		t.Fatalf("the refused invite changed pending=%d", got)
	}
	// the NEW socket works (positive control): bob consumes the pending
	// invitation, then the new socket issues a fresh command successfully
	mustRPC(t, f, rpcIDPartyRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","target_ref":"`+aRef+`","invite_id":"1","accept":true,"request_id":"r1"}`)
	mustRPC(t, f, rpcIDPartyLeave, "u-alice", "sock-alice-2",
		`{"actor_ref":"`+aRef+`","request_id":"l1"}`)
}

// Auth and payload negatives: a foreign character, a missing session and
// a respond without an invite_id are all refused with stable codes.
func TestPartyRPCAuthAndPayloadNegatives(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef

	// acting as someone else's character: the SESSION AUTH layer rejects
	// it first (resolveOwnRef → ErrForbiddenUser → PERMISSION_DENIED7);
	// partyCodeNotOwned(40) is the partyapp-level backstop for the
	// ownership check inside the Service.
	_, code, _ := f.call(t, rpcIDPartyLeave, "u-alice", "sock-alice",
		`{"actor_ref":"`+bRef+`","request_id":"x"}`)
	if code != 7 {
		t.Fatalf("foreign actor: code=%d, want7 (PERMISSION_DENIED)", code)
	}
	// no session user in the context → the sessionUser error (3)
	fn := f.handlers[rpcIDPartyLeave]
	if _, err := fn(context.Background(), silentLogger{}, nil, nil,
		`{"actor_ref":"`+aRef+`"}`); err == nil {
		t.Fatal("missing session user accepted")
	}
	// respond without an invite_id →59 (the id is mandatory, M6-2C1A B)
	_, code, _ = f.call(t, rpcIDPartyRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","target_ref":"`+aRef+`","accept":true,"request_id":"r"}`)
	if code != partyCodeNoInvitation {
		t.Fatalf("respond without invite_id: code=%d, want %d", code, partyCodeNoInvitation)
	}
	// malformed payload →13
	_, code, _ = f.call(t, rpcIDPartyInvite, "u-alice", "sock-alice", `{not json`)
	if code != 13 {
		t.Fatalf("malformed: code=%d, want13", code)
	}
}

// A push failure never rolls back the committed command: the state stays,
// the failure is observable, and the snapshot (the recovery path) still
// returns the authoritative roster.
func TestPartyRPCPushFailureObservableAndSnapshotRecovers(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef

	f.stream.sendErr = errors.New("injected stream failure") // every send fails
	mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)
	// bob's invitation push failed… but the invitation exists server-side
	if got := len(f.svc.Manager().Snapshot(party.CharRef(bRef)).Invites); got != 1 {
		t.Fatalf("server invitation = %d, want1 (state committed)", got)
	}
	mustRPC(t, f, rpcIDPartyRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","target_ref":"`+aRef+`","invite_id":"1","accept":true,"request_id":"r1"}`)
	if f.push.FailureCount() == 0 {
		t.Fatal("push failures were not observed")
	}
	// recovery: the snapshot RPC returns the authoritative state even
	// though no push got through
	out, code, msg := f.call(t, rpcIDPartySnapshot, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`"}`)
	if code != 0 {
		t.Fatalf("snapshot: %d %s", code, msg)
	}
	var snap partywire.PartySnapshot
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatalf("snapshot payload: %v", err)
	}
	if snap.Type != partywire.TypeSnapshot || snap.PartyID == "" ||
		snap.PartyID == partywire.NoPartyID || len(snap.Members) != 2 {
		t.Fatalf("snapshot = %+v, want a live two-member roster", snap)
	}
}

// An empty recipient list never reaches the stream (no broadcast), and a
// partyless snapshot carries the explicit NoPartyID sentinel with the
// pending invitations — never a zero-value message.
func TestPartyRPCNoBroadcastAndPartlessSnapshot(t *testing.T) {
	f := newPartyRPCFixture(t)
	before := f.stream.sendCalls()
	f.push.Send(nil, []byte(`{"type":"party_status"}`))
	f.push.Send([]party.CharRef{}, []byte(`{"type":"party_status"}`))
	if f.stream.sendCalls() != before {
		t.Fatal("an empty recipient list reached the stream")
	}

	// a character with a pending invitation but no party pulls a
	// snapshot: explicit partless message, invitation preserved
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)
	out, code, _ := f.call(t, rpcIDPartySnapshot, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`"}`)
	if code != 0 {
		t.Fatalf("snapshot: %d", code)
	}
	var snap partywire.PartySnapshot
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Type != partywire.TypeSnapshot || snap.PartyID != partywire.NoPartyID {
		t.Fatalf("partless snapshot = %+v", snap)
	}
	if len(snap.Invites) != 1 || snap.Invites[0].InviteID == "" {
		t.Fatalf("pending invitation lost: %+v", snap.Invites)
	}
	// and the receiver applies it (dropping any stale roster)
	if out2, _ := f.rcv.Apply([]byte(out)); out2 != partywire.Applied {
		t.Fatalf("receiver rejected the partless snapshot: %v", out2)
	}
}

// The single expiry ticker: one instance only, ticks drive Sweep through
// the same delivery path, stop ends it.
func TestPartyExpiryTickerLifecycle(t *testing.T) {
	f := newPartyRPCFixture(t)
	var ticks atomic.Int64
	partyExpiryMu.Lock()
	prevHook := partyExpiryTickHook
	partyExpiryTickHook = func() { ticks.Add(1) }
	partyExpiryMu.Unlock()
	defer func() {
		partyExpiryMu.Lock()
		partyExpiryTickHook = prevHook
		partyExpiryMu.Unlock()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, started := startPartyExpiry(ctx, f.svc, 20*time.Millisecond)
	if !started {
		t.Fatal("first start refused")
	}
	defer stop() // ends the goroutine even if a later assertion fails
	// duplicate start is refused while one runs
	if _, started2 := startPartyExpiry(ctx, f.svc, 20*time.Millisecond); started2 {
		t.Fatal("duplicate start accepted")
	}
	deadline := time.Now().Add(2 * time.Second)
	for ticks.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if ticks.Load() == 0 {
		t.Fatal("the ticker never fired")
	}
	stop()
	stop() // idempotent
	settled := ticks.Load()
	time.Sleep(60 * time.Millisecond) // three intervals
	if ticks.Load() != settled {
		t.Fatalf("ticks continued after stop: %d → %d", settled, ticks.Load())
	}
}

// chat_bind is the single activation choke point: a successful bind
// advances the process-wide registry generation (the wiring the RPC
// Actor derivation depends on).
func TestChatBindAdvancesSessionGeneration(t *testing.T) {
	resetChatPresence(t)
	store := newFakeSocialStore()
	st := makeChar(t, context.Background(), store, "u-bind", "char-bind", "Binder", 1)
	upsertChatPresence("z1", "127.0.0.1:1", []string{st.CharRef}, time.Now().Unix(), 1, 1)
	t.Cleanup(func() { resetChatPresence(t) })

	stream := &fakeStream{}
	stream.members = append(stream.members,
		testPresence{uid: "u-bind", sid: "sock-x", status: st.CharRef})
	before := partySessions.Gen(party.CharRef(st.CharRef))

	fn := rpcChatBind(store, stream)
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, "u-bind")
	ctx = context.WithValue(ctx, runtime.RUNTIME_CTX_SESSION_ID, "sock-x")
	payload := `{"char_ref":"` + st.CharRef + `"}`
	if _, err := fn(ctx, silentLogger{}, nil, nil, payload); err != nil {
		t.Fatalf("chat_bind: %v", err)
	}
	after := partySessions.Gen(party.CharRef(st.CharRef))
	if after != before+1 {
		t.Fatalf("generation %d → %d, want +1 (the bind is the activation point)", before, after)
	}
	if got := partySessions.ActorGen(party.CharRef(st.CharRef), "sock-x"); got != after {
		t.Fatalf("issued to sock-x = %d, want %d", got, after)
	}
	// an older socket maps to nothing anymore
	if got := partySessions.ActorGen(party.CharRef(st.CharRef), "sock-gone"); got != 0 {
		t.Fatalf("an unknown session maps to %d, want0 (stale)", got)
	}
}

// The /invitar path: a unique display name resolves server-side under
// the whisper rules (the client never guesses refs); an unknown name is
// the unified unavailable refusal.
func TestPartyRPCInviteByName(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef := f.alice.CharRef

	// unique live name → resolves to Bob's CharRef
	out, code, msg := f.call(t, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_name":"Bob","request_id":"n1"}`)
	if code != 0 {
		t.Fatalf("invite by name: %d %s", code, msg)
	}
	var resp partyCommandResp
	if err := json.Unmarshal([]byte(out), &resp); err != nil || !resp.OK {
		t.Fatalf("response %q: %v", out, err)
	}
	if got := len(f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef)).Invites); got != 1 {
		t.Fatalf("the resolved invitation landed on %d targets, want bob's", got)
	}

	// an unknown name: unified unavailable (code52), nothing created
	_, code, _ = f.call(t, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_name":"Nobody","request_id":"n2"}`)
	if code != partyCodeUnavailable {
		t.Fatalf("unknown name: code=%d, want %d", code, partyCodeUnavailable)
	}
}

// T: the full disconnect→reconnect seat lifecycle over the PRODUCTION
// chain — presence expiry offlines the seat (J's hook), a fresh
// chat_bind (the single activation point) restores it through the
// reconnect hook InitModule registers. Without the wiring, the seat
// stayed Active forever after a disconnect and never came back after a
// reconnect (both acceptance step6 behaviours).
func TestChatBindRestoresOfflineSeat(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef

	// form {alice, bob} through the real handlers
	mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)
	mustRPC(t, f, rpcIDPartyRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","target_ref":"`+aRef+`","invite_id":"1","accept":true,"request_id":"r1"}`)

	// Bob's zone session dies: the sweeper's hook offlines the seat
	dropChatPresence(bRef)
	newPresenceExpiryHook(f.svc, f.sessions)([]string{bRef})
	snap := f.svc.Manager().Snapshot(party.CharRef(bRef))
	if !snap.InParty || snap.Party.Members[1].Online {
		t.Fatalf("after expiry: inParty=%v online=%v, want an offlined seat",
			snap.InParty, snap.Party.Members[1].Online)
	}

	// InitModule's reconnect wiring, installed exactly as main.go does
	prev := partyReconnectHook
	partyReconnectHook = func(user, ref, sessionID string, gen uint64) {
		_, _ = f.svc.Reconnect(partyapp.Actor{User: user, Ref: party.CharRef(ref),
			Gen: gen}, "bind:"+sessionID+":"+strconv.FormatUint(gen, 10))
	}
	t.Cleanup(func() { partyReconnectHook = prev })

	// Bob comes back: presence reappears, his socket rebinds
	seedChatPresence(t, bRef, "z1")
	fn := rpcChatBind(f.store, f.stream)
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, "u-bob")
	ctx = context.WithValue(ctx, runtime.RUNTIME_CTX_SESSION_ID, "sock-bob")
	payload := `{"char_ref":"` + bRef + `"}`
	if _, err := fn(ctx, silentLogger{}, nil, nil, payload); err != nil {
		t.Fatalf("chat_bind: %v", err)
	}

	snap = f.svc.Manager().Snapshot(party.CharRef(bRef))
	if !snap.InParty || !snap.Party.Members[1].Online {
		t.Fatalf("after rebind: inParty=%v online=%v, want the seat restored",
			snap.InParty, snap.Party.Members[1].Online)
	}
	if got := f.svc.Manager().Stats().Reconnected; got != 1 {
		t.Fatalf("Reconnected = %d, want1 (the bind drove the restore)", got)
	}
	// No immediate push by design: MemberReconnected rides the2 Hz status
	// frame's online flag (partywire.Event's documented default) — the
	// other member sees Bob within one frame, covered by the M suite.
}

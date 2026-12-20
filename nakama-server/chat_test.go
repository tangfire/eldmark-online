package main

// M6-2B — chat control plane unit tests: the HMAC canonicals are pinned
// against go-zone-server/internal/control (golden vectors, both repos),
// the presence table's late-leave/stale-report/TTL semantics, the
// StreamSend empty-set guard, the re-bind kick, and the chat_bind RPC
// contract (socket session context + confirmed in-world zone).

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// --- golden vectors (MUST match go-zone-server/internal/control) ---------------

func TestChatGoldenVectors(t *testing.T) {
	key := []byte("golden-chat-key-0123456789")
	// Unsorted input on purpose: the canonical sorts the roster.
	got := SignChatPresence("vado_gris", "127.0.0.1:24701",
		[]string{"cr_Bravo", "cr_Alpha"}, 1700000000, 1700000000000, 42, key)
	const wantPresence = "Uzi0mSItpsfg8FHwev3R0nKy9suw7-fMzSV0vVrIdh4"
	if got != wantPresence {
		t.Fatalf("presence sig = %q, want %q", got, wantPresence)
	}
	gotPeers := SignChatPeersQuery("cr_Sender", 0, 1700000000, key)
	const wantPeers = "PE7rfiASxA8unU8oZmOJazwjilNzoJfH2IWzwcacIas"
	if gotPeers != wantPeers {
		t.Fatalf("chatpeers sig = %q, want %q", gotPeers, wantPeers)
	}
}

// --- presence table -------------------------------------------------------------

func resetChatPresence(t *testing.T) {
	t.Helper()
	chatPresenceMu.Lock()
	chatPresence = map[string]*chatPresenceRecord{}
	chatZoneInsts = map[string]chatZoneInst{}
	chatCharAuth = map[string]chatCharAuthEntry{}
	chatPresenceMu.Unlock()
	t.Cleanup(func() {
		chatPresenceMu.Lock()
		chatPresence = map[string]*chatPresenceRecord{}
		chatZoneInsts = map[string]chatZoneInst{}
		chatCharAuth = map[string]chatCharAuthEntry{}
		chatPresenceMu.Unlock()
	})
}

func TestChatPresenceTableSemantics(t *testing.T) {
	resetChatPresence(t)

	// A roster upserts its own zone's characters (gen1, seq1).
	upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{"cr_A", "cr_B"}, 100, 1, 1)
	if rec := chatPresenceOf("cr_A"); rec == nil || rec.ZoneID != "vado_gris_a" {
		t.Fatalf("cr_A record = %+v", rec)
	}

	// Another zone's UNAUTHORIZED takeover must not steal the record
	// (no join_zone intent for B — M6-2B.1 §2.2), whatever its ts.
	upsertChatPresence("vado_gris_b", "127.0.0.1:24703", []string{"cr_A"}, 50, 1, 1)
	if rec := chatPresenceOf("cr_A"); rec == nil || rec.ZoneID != "vado_gris_a" {
		t.Fatalf("unauthorized takeover stole the record: %+v", rec)
	}
	// The AUTHORIZED takeover wins (join_zone issued B's ticket — the
	// formal takeover happens when B's roster first claims him).
	markChatCharAuth("cr_A", "vado_gris_b")
	upsertChatPresence("vado_gris_b", "127.0.0.1:24703", []string{"cr_A"}, 200, 1, 2)
	if rec := chatPresenceOf("cr_A"); rec == nil || rec.ZoneID != "vado_gris_b" {
		t.Fatalf("authorized takeover did not win: %+v", rec)
	}

	// A late LEAVE (roster without the character) from the OLD zone can
	// only remove the OLD zone's records — cr_A now belongs to B (and a
	// late report cannot steal it back: B holds the authorization).
	upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{"cr_B"}, 100, 1, 2)
	if rec := chatPresenceOf("cr_A"); rec == nil || rec.ZoneID != "vado_gris_b" {
		t.Fatalf("late leave from the old zone revoked the new binding: %+v", rec)
	}
	if rec := chatPresenceOf("cr_B"); rec == nil {
		t.Fatal("cr_B (still in A's roster) missing")
	}
	// A's OWN missing character IS dropped (cr_C never in the roster —
	// add then leave within A).
	upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{"cr_B", "cr_C"}, 101, 1, 3)
	upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{"cr_B"}, 102, 1, 4)
	if chatPresenceOf("cr_C") != nil {
		t.Fatal("character missing from its own zone's roster must be dropped")
	}

	// Renewal: an old record goes stale (expired) until refreshed.
	chatPresenceMu.Lock()
	chatPresence["cr_B"].Renewed = time.Now().Add(-chatPresenceTTL - time.Second)
	chatPresenceMu.Unlock()
	if chatPresenceOf("cr_B") != nil {
		t.Fatal("expired record must not read as in-world")
	}
	upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{"cr_B"}, 103, 1, 5)
	if chatPresenceOf("cr_B") == nil {
		t.Fatal("renewal must restore the record")
	}

	// M6-2B.1 §2.2 ordering: a duplicate/out-of-order report is rejected
	// as a WHOLE (nothing added, deleted or renewed), and an old
	// INSTANCE (process restart with a smaller gen) never applies.
	if upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{"cr_C"}, 104, 1, 5) {
		t.Fatal("duplicate sequence must be rejected")
	}
	if upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{}, 105, 1, 3) {
		t.Fatal("out-of-order (older seq) empty roster must be rejected")
	}
	if chatPresenceOf("cr_B") == nil {
		t.Fatal("stale empty roster deleted the fresh record")
	}
	if upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{"cr_D"}, 106, 0, 99) {
		t.Fatal("an older instance (smaller gen) must be rejected")
	}
}

// --- stream helpers -------------------------------------------------------------

type testPresence struct {
	uid, sid, status string
}

func (p testPresence) GetHidden() bool                   { return false }
func (p testPresence) GetPersistence() bool              { return false }
func (p testPresence) GetUsername() string               { return "" }
func (p testPresence) GetStatus() string                 { return p.status }
func (p testPresence) GetReason() runtime.PresenceReason { return 0 }
func (p testPresence) GetUserId() string                 { return p.uid }
func (p testPresence) GetSessionId() string              { return p.sid }
func (p testPresence) GetNodeId() string                 { return "" }

// fakeStream is guarded by mu: the M6-2B.1 concurrency tests drive
// rpcChatSend from several goroutines at once. onSend is a test hook
// invoked OUTSIDE the lock with the1-based call index (it may block —
// the delivery-coordination channel of the consistency suite).
type fakeStream struct {
	mu        sync.Mutex
	calls     int32
	members   []runtime.Presence
	kicked    []string
	sent      [][]runtime.Presence
	sentData  []string
	sentAt    []time.Time // push wall-time per sentData entry (frame timing)
	sendErr   error
	listErr   error // scripted StreamUserList failure (party chat query error)
	listErrAt int32 // fail from this call number onward (0 = every call)
	onSend    func(call int)
	lists     int32 // StreamUserList calls (M6-2B.1 §2.3 measurement)
}

// sendCalls reports how many StreamSends reached the stream.
func (f *fakeStream) sendCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// listCalls reports how many full binding-list scans happened.
func (f *fakeStream) listCalls() int {
	return int(atomic.LoadInt32(&f.lists))
}
func (f *fakeStream) StreamUserList(mode uint8, subject, subcontext, label string, _, _ bool) ([]runtime.Presence, error) {
	call := atomic.AddInt32(&f.lists, 1)
	f.mu.Lock()
	listErr, listErrAt := f.listErr, f.listErrAt
	f.mu.Unlock()
	if listErr != nil && (listErrAt == 0 || call >= listErrAt) {
		return nil, listErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runtime.Presence(nil), f.members...), nil
}

func (f *fakeStream) StreamUserJoin(mode uint8, subject, subcontext, label, userID, sessionID string, _, _ bool, status string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.members = append(f.members, testPresence{uid: userID, sid: sessionID, status: status})
	return true, nil
}

func (f *fakeStream) StreamUserUpdate(mode uint8, subject, subcontext, label, userID, sessionID string, _, _ bool, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, m := range f.members {
		if m.GetSessionId() == sessionID {
			f.members[i] = testPresence{uid: userID, sid: sessionID, status: status}
			return nil
		}
	}
	return errors.New("presence not found")
}

func (f *fakeStream) StreamUserKick(mode uint8, subject, subcontext, label string, p runtime.Presence) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kicked = append(f.kicked, p.GetSessionId())
	for i, m := range f.members {
		if m.GetSessionId() == p.GetSessionId() {
			f.members = append(f.members[:i], f.members[i+1:]...)
			break
		}
	}
	return nil
}

func (f *fakeStream) StreamSend(mode uint8, subject, subcontext, label, data string, presences []runtime.Presence, _ bool) error {
	f.mu.Lock()
	sendErr := f.sendErr
	hook := f.onSend
	f.mu.Unlock()
	call := int(atomic.AddInt32(&f.calls, 1))
	if hook != nil {
		hook(call) // may block; never under the lock
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if sendErr != nil {
		return sendErr
	}
	f.sent = append(f.sent, presences)
	f.sentData = append(f.sentData, data)
	f.sentAt = append(f.sentAt, time.Now())
	return nil
}

func TestChatStreamSendNeverBroadcasts(t *testing.T) {
	f := &fakeStream{}
	// The framework trap: an empty presence list would mean "everyone".
	if err := chatStreamSend(f, "hello", nil); !errors.Is(err, errChatNoRecipients) {
		t.Fatalf("empty recipient set: %v, want errChatNoRecipients", err)
	}
	if len(f.sent) != 0 {
		t.Fatal("empty list must NOT reach StreamSend")
	}
	target := []runtime.Presence{testPresence{sid: "s1", status: "cr_A"}}
	if err := chatStreamSend(f, "hello", target); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || len(f.sent[0]) != 1 || f.sent[0][0].GetSessionId() != "s1" {
		t.Fatalf("sent = %+v", f.sent)
	}
}

func TestChatBindSessionKicksTheOldConnection(t *testing.T) {
	f := &fakeStream{members: []runtime.Presence{
		testPresence{uid: "u1", sid: "old-session", status: "cr_A"},
		testPresence{uid: "u2", sid: "other-char", status: "cr_B"},
	}}
	if err := chatBindSession(f, "u1", "new-session", "cr_A"); err != nil {
		t.Fatal(err)
	}
	if len(f.kicked) != 1 || f.kicked[0] != "old-session" {
		t.Fatalf("kicked = %v, want the old session only", f.kicked)
	}
	if len(f.members) != 2 {
		t.Fatalf("members = %d, want2 (old replaced, other untouched)", len(f.members))
	}
	bound, err := chatBindingFor(f, "cr_A")
	if err != nil || bound == nil || bound.GetSessionId() != "new-session" {
		t.Fatalf("binding after rebind: %v %v", bound, err)
	}
}

// --- RPC contracts ---------------------------------------------------------------

func TestChatBindRPCAdmitsOnlyConfirmedInWorldSockets(t *testing.T) {
	resetChatPresence(t)
	store := newFakeSocialStore()
	ana := makeChar(t, context.Background(), store, "u-ana", "char-ana", "Ana", 1)
	fn := rpcChatBind(store, &fakeStream{})

	// No socket session in the context → refused (the probe proves what
	// Nakama actually provides; without it bind cannot be trusted).
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, "u-ana")
	if _, err := fn(ctx, silentLogger{}, nil, nil,
		`{"char_ref":"`+ana.CharRef+`","zone_id":"vado_gris_a"}`); err == nil {
		t.Fatal("bind without a socket session must fail")
	}

	sockCtx := context.WithValue(ctx, runtime.RUNTIME_CTX_SESSION_ID, "sock-1")
	// Not in the world yet → FAILED_PRECONDITION.
	if _, err := fn(sockCtx, silentLogger{}, nil, nil,
		`{"char_ref":"`+ana.CharRef+`","zone_id":"vado_gris_a"}`); err == nil {
		t.Fatal("bind outside the world must fail")
	}

	// Confirmed by the zone's roster, but for ANOTHER zone (switch in
	// progress) → refused; the bind payload's zone must match.
	upsertChatPresence("vado_gris_b", "127.0.0.1:24703", []string{ana.CharRef}, time.Now().Unix(), 1, 1)
	if _, err := fn(sockCtx, silentLogger{}, nil, nil,
		`{"char_ref":"`+ana.CharRef+`","zone_id":"vado_gris_a"}`); err == nil {
		t.Fatal("bind with a mismatched zone must fail (switch unconfirmed)")
	}

	// Matching zone → ok, and the stream binding exists.
	out, err := fn(sockCtx, silentLogger{}, nil, nil,
		`{"char_ref":"`+ana.CharRef+`","zone_id":"vado_gris_b"}`)
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["ok"] != true {
		t.Fatalf("bind response: %v", resp)
	}
}

func TestChatPresenceRPCRejectsStaleAndUnsignedRosters(t *testing.T) {
	resetChatPresence(t)
	key := []byte("golden-chat-key-0123456789")
	fn := rpcChatPresence(key)

	sign := func(zone, addr string, refs []string, ts int64) string {
		body, _ := json.Marshal(chatPresencePayload{
			ZoneID: zone, QueryAddr: addr, CharRefs: refs, TS: ts,
			Gen: 1, Seq: 1,
			Sig: SignChatPresence(zone, addr, refs, ts, 1, 1, key),
		})
		return string(body)
	}
	if _, err := fn(context.Background(), silentLogger{}, nil, nil,
		sign("vado_gris_a", "127.0.0.1:24701", []string{"cr_X"}, time.Now().Unix())); err != nil {
		t.Fatalf("valid roster: %v", err)
	}
	if chatPresenceOf("cr_X") == nil {
		t.Fatal("valid roster not applied")
	}
	// Bad signature → UNAUTHENTICATED.
	if _, err := fn(context.Background(), silentLogger{}, nil, nil,
		`{"zone_id":"vado_gris_a","query_addr":"127.0.0.1:24701","char_refs":["cr_Y"],"ts":`+
			itoaNow()+`,"sig":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`); err == nil {
		t.Fatal("unsigned roster must fail")
	}
	// Stale timestamp (outside ±60 s) → refused even when signed.
	stale := sign("vado_gris_a", "127.0.0.1:24701", []string{"cr_Z"},
		time.Now().Unix()-int64((2*time.Minute).Seconds()))
	if _, err := fn(context.Background(), silentLogger{}, nil, nil, stale); err == nil {
		t.Fatal("stale roster timestamp must fail")
	}
	if chatPresenceOf("cr_Z") != nil {
		t.Fatal("stale roster must not be applied")
	}
}

func itoaNow() string {
	b, _ := json.Marshal(time.Now().Unix())
	return string(b)
}

// M6-2C-04 B: the per-zone sequence contract a presence RENEW must
// obey — the same gen with seq <= applied is rejected WHOLESALE (a
// renew that reuses seq=1 is dropped right after the first report, so
// the record expires15 s later), a higher seq applies, a gen bump opens
// a fresh sequence space, an old instance stays stale, and each zone's
// space is independent (returning to a zone continues ITS counter, it
// never borrows the other zone's).
func TestPresencePerZoneSequenceOrdering(t *testing.T) {
	resetChatPresence(t)
	report := func(zone string, gen, seq uint64, ref string) bool {
		return upsertChatPresence(zone, "127.0.0.1:1", []string{ref},
			time.Now().Unix(), gen, seq)
	}

	// the first report applies
	if !report("vado_gris_a", 5, 1, "cr_a") {
		t.Fatal("first report refused")
	}
	// a renew REUSING seq=1 (the probe's old bug) is rejected wholesale
	if report("vado_gris_a", 5, 1, "cr_a") {
		t.Fatal("a renew reusing seq=1 was accepted")
	}
	// a rising seq applies — renewals work
	if !report("vado_gris_a", 5, 2, "cr_a") {
		t.Fatal("the rising renew was refused")
	}
	// a reordered (older) report loses, even after a newer one landed
	if report("vado_gris_a", 5, 1, "cr_a") {
		t.Fatal("a reordered older seq was accepted")
	}
	// the OTHER zone has an independent sequence space
	if !report("vado_gris_b", 9, 1, "cr_b") {
		t.Fatal("the other zone's fresh space was refused")
	}
	// returning to zone A continues A's SAME instance: the seq must
	// exceed A's last applied (2) with the same gen
	if report("vado_gris_a", 5, 2, "cr_a") {
		t.Fatal("a replayed seq was accepted on return to the zone")
	}
	if !report("vado_gris_a", 5, 3, "cr_a") {
		t.Fatal("the continuation on return was refused")
	}
	// a gen bump (a new zone instance) opens a fresh sequence space
	if !report("vado_gris_a", 6, 1, "cr_a") {
		t.Fatal("the new instance's seq=1 was refused")
	}
	// a LATE report from the old instance stays stale
	if report("vado_gris_a", 5, 9, "cr_a") {
		t.Fatal("an old instance's report was accepted")
	}
}

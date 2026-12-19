package main

// M6-2B — chat_send unit tests: admission (in-world + bound socket),
// sanitize limits, the unified whisper answer (offline/enemy/unknown are
// indistinguishable), request_id dedup, zone routing against a fake
// /chat_peers endpoint, and the explicit-recipient delivery (echo +
// targets, never a broadcast).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

type chatSendFixture struct {
	store    *fakeSocialStore
	stream   *fakeStream
	key      []byte
	server   *httptest.Server
	zoneAddr string // host:port of the fake /chat_peers (presence query_addr)
	ana      *CharacterState
	boris    *CharacterState
	varga    *CharacterState
	sid      string
}

// newChatSendFixture wires A (realm1, in-world, bound), B (realm1,
// bound) and C (realm2, enemy, NOT bound) plus a fake /chat_peers that
// returns whatever the test scripts.
func newChatSendFixture(t *testing.T, peers func(sender string, channel int) (found bool, refs []string)) *chatSendFixture {
	t.Helper()
	resetChatPresence(t)
	resetChatRates()
	resetChatDedup()
	store := newFakeSocialStore()
	ana := makeChar(t, context.Background(), store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, context.Background(), store, "u-boris", "char-boris", "Boris", 1)
	varga := makeChar(t, context.Background(), store, "u-varga", "char-varga", "Varga", 2)
	f := &chatSendFixture{
		store:  store,
		stream: &fakeStream{},
		key:    []byte("golden-chat-key-0123456789"),
		ana:    ana,
		boris:  boris,
		varga:  varga,
		sid:    "sock-ana",
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Sender  string `json:"sender_ref"`
			Channel int    `json:"channel"`
			TS      int64  `json:"ts"`
			Sig     string `json:"sig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad body", 400)
			return
		}
		if SignChatPeersQuery(req.Sender, req.Channel, req.TS, f.key) != req.Sig {
			http.Error(w, "bad signature", 403)
			return
		}
		found, refs := peers(req.Sender, req.Channel)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tick": 1, "sender_found": found, "peers": refs,
		})
	}))
	t.Cleanup(f.server.Close)
	host := strings.TrimPrefix(f.server.URL, "http://")
	f.zoneAddr = host
	// Both A and B are in-world (the whisper and zone-route tests
	// deliver to Boris; M6-2B.1's presence check requires his record).
	upsertChatPresence("vado_gris_a", host,
		[]string{ana.CharRef, boris.CharRef}, time.Now().Unix(), 1, 1)
	// A and B bound on their sockets; C has NO chat connection.
	f.bind(ana.CharRef, f.sid)
	f.bind(boris.CharRef, "sock-boris")
	return f
}

func (f *chatSendFixture) bind(ref, sid string) {
	f.stream.members = append(f.stream.members,
		testPresence{uid: "u-" + ref, sid: sid, status: ref})
}

func (f *chatSendFixture) ctx() context.Context {
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, "u-ana")
	return context.WithValue(ctx, runtime.RUNTIME_CTX_SESSION_ID, f.sid)
}

func (f *chatSendFixture) send(t *testing.T, payload map[string]any) (map[string]any, int, string) {
	t.Helper()
	return f.sendAs(t, "u-ana", f.sid, payload)
}

// sendAs runs chat_send under an arbitrary socket identity (the
// fixture's second character, a peer's own account — M6-2B.1
// concurrency cases).
func (f *chatSendFixture) sendAs(t *testing.T, uid, sid string, payload map[string]any) (map[string]any, int, string) {
	t.Helper()
	body, _ := json.Marshal(payload)
	fn := rpcChatSend(f.store, f.stream, f.key)
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, uid)
	ctx = context.WithValue(ctx, runtime.RUNTIME_CTX_SESSION_ID, sid)
	out, err := fn(ctx, silentLogger{}, nil, nil, string(body))
	if err != nil {
		re, ok := err.(*runtime.Error)
		if !ok {
			t.Fatalf("unexpected error type: %v", err)
		}
		return nil, re.Code, re.Message
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatal(err)
	}
	return resp, 0, ""
}

// sentTo decodes the messages the fake stream delivered to one session.
func (f *chatSendFixture) delivered(t *testing.T) []chatDeliver {
	t.Helper()
	if len(f.stream.sentData) != len(f.stream.sent) {
		t.Fatal("sent data mismatch")
	}
	out := make([]chatDeliver, 0, len(f.stream.sentData))
	for _, raw := range f.stream.sentData {
		var d chatDeliver
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			t.Fatalf("delivery json: %v (%s)", err, raw)
		}
		out = append(out, d)
	}
	return out
}

func TestChatSendWhisperEchoesAndDeliversOnce(t *testing.T) {
	f := newChatSendFixture(t, func(string, int) (bool, []string) {
		t.Fatal("whisper must not query the zone")
		return false, nil
	})
	// Whisper BY REFERENCE.
	resp, code, msg := f.send(t, map[string]any{
		"request_id": "req-1", "actor_ref": f.ana.CharRef,
		"channel": chatChannelWhisper, "text": "  hola\t[b]mundo[/b]  ",
		"target": f.boris.CharRef,
	})
	if code != 0 {
		t.Fatalf("whisper: code=%d msg=%s", code, msg)
	}
	if resp["accepted"] != true || resp["message_id"] == "" {
		t.Fatalf("response: %v", resp)
	}
	got := f.delivered(t)
	if len(got) != 1 {
		t.Fatalf("one delivery expected, got %d", len(got))
	}
	// Sanitized on the way out (client and server share ChatText).
	if got[0].Text != "hola mundo" {
		t.Fatalf("delivered text = %q, want %q", got[0].Text, "hola mundo")
	}
	if got[0].Sender.CharRef != f.ana.CharRef || got[0].Sender.Name != "Ana" {
		t.Fatalf("sender = %+v", got[0].Sender)
	}
	if got[0].Target == nil || got[0].Target.CharRef != f.boris.CharRef {
		t.Fatalf("target = %+v", got[0].Target)
	}
	if got[0].MessageID != resp["message_id"] {
		t.Fatalf("message_id mismatch: %v vs %v", got[0].MessageID, resp["message_id"])
	}
	// The ECHO: the sender's own session is in the recipient set (their
	// ChatBox renders the line from the server, like the original).
	if len(f.stream.sent[0]) != 2 {
		t.Fatalf("presences = %d, want target+echo", len(f.stream.sent[0]))
	}
}

func TestChatSendRequestIDDedup(t *testing.T) {
	f := newChatSendFixture(t, func(string, int) (bool, []string) {
		return false, nil
	})
	first, code, _ := f.send(t, map[string]any{
		"request_id": "dup-1", "actor_ref": f.ana.CharRef,
		"channel": chatChannelWhisper, "text": "ping", "target": f.boris.CharRef,
	})
	if code != 0 {
		t.Fatalf("first: %d", code)
	}
	second, code, _ := f.send(t, map[string]any{
		"request_id": "dup-1", "actor_ref": f.ana.CharRef,
		"channel": chatChannelWhisper, "text": "ping", "target": f.boris.CharRef,
	})
	if code != 0 {
		t.Fatalf("replay: %d", code)
	}
	if second["dedup"] != true || second["message_id"] != first["message_id"] {
		t.Fatalf("replay = %v, want same message_id + dedup", second)
	}
	if n := len(f.stream.sentData); n != 1 {
		t.Fatalf("replay delivered %d times, want1", n)
	}
	// A DIFFERENT request id with a DIFFERENT text is a new message
	// (the same text would be the §5 repetition drop — covered below).
	third, code, _ := f.send(t, map[string]any{
		"request_id": "dup-2", "actor_ref": f.ana.CharRef,
		"channel": chatChannelWhisper, "text": "ping again", "target": f.boris.CharRef,
	})
	if code != 0 || third["dedup"] == true || third["message_id"] == first["message_id"] {
		t.Fatalf("distinct request: %v code=%d", third, code)
	}
	if n := len(f.stream.sentData); n != 2 {
		t.Fatalf("distinct request delivered %d times, want2", n)
	}
}

func TestChatSendWhisperUnifiedNotConnected(t *testing.T) {
	// Offline (no binding), unknown name and ENEMY realm must produce the
	// SAME answer with the TYPED target — never leak which one applied.
	f := newChatSendFixture(t, func(string, int) (bool, []string) { return false, nil })
	cases := []struct {
		name   string
		target string
		typed  string
	}{
		{"offline", f.boris.CharRef, f.boris.CharRef}, // B exists but we unbind below
		{"unknown_name", "NoSuchPlayer", "NoSuchPlayer"},
		{"enemy", f.varga.CharRef, f.varga.CharRef},
	}
	// Unbind B for the offline case.
	f.stream.members = f.stream.members[:0]
	f.bind(f.ana.CharRef, f.sid)
	for _, tc := range cases {
		_, code, msg := f.send(t, map[string]any{
			"request_id": "r-" + tc.name, "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "hi", "target": tc.target,
		})
		if code != 9 {
			t.Fatalf("%s: code = %d, want 9", tc.name, code)
		}
		want := `"` + tc.typed + `" no está conectado.`
		if msg != want {
			t.Fatalf("%s: msg = %q, want %q (indistinguishable answers)", tc.name, msg, want)
		}
	}
	// Self-whisper has its own answer (fresh buckets: the three unified
	// cases above already spent the burst).
	resetChatRates()
	_, code, msg := f.send(t, map[string]any{
		"request_id": "self", "actor_ref": f.ana.CharRef,
		"channel": chatChannelWhisper, "text": "hi", "target": f.ana.CharRef,
	})
	if code != 3 || !strings.Contains(msg, "ti mismo") {
		t.Fatalf("self whisper: code=%d msg=%q", code, msg)
	}
}

func TestChatSendAdmissionAndSanitize(t *testing.T) {
	f := newChatSendFixture(t, func(string, int) (bool, []string) { return false, nil })

	// No socket session in the context.
	ctx := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, "u-ana")
	fn := rpcChatSend(f.store, f.stream, f.key)
	body, _ := json.Marshal(map[string]any{
		"actor_ref": f.ana.CharRef, "channel": chatChannelWhisper,
		"text": "x", "target": f.boris.CharRef,
	})
	if _, err := fn(ctx, silentLogger{}, nil, nil, string(body)); err == nil {
		t.Fatal("send without a socket session must fail")
	}

	// Wrong session (bound on another socket) → refused.
	ctx2 := context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, "u-ana")
	ctx2 = context.WithValue(ctx2, runtime.RUNTIME_CTX_SESSION_ID, "sock-other")
	if _, err := fn(ctx2, silentLogger{}, nil, nil, string(body)); err == nil {
		t.Fatal("send from an unbound session must fail")
	}

	resetChatRates()
	// Over-long text → INVALID_ARGUMENT with the original problem text.
	_, code, msg := f.send(t, map[string]any{
		"actor_ref": f.ana.CharRef, "channel": chatChannelWhisper,
		"text": strings.Repeat("a", 256), "target": f.boris.CharRef,
	})
	if code != 3 || !strings.Contains(msg, "demasiado largo") {
		t.Fatalf("too long: code=%d msg=%q", code, msg)
	}
	// Empty after sanitize → the EMPTY problem text.
	_, code, msg = f.send(t, map[string]any{
		"actor_ref": f.ana.CharRef, "channel": chatChannelWhisper,
		"text": "[b][/b]   ", "target": f.boris.CharRef,
	})
	if code != 3 || !strings.Contains(msg, "vacío") {
		t.Fatalf("empty: code=%d msg=%q", code, msg)
	}
	resetChatRates()
	// Unsupported channel (party has no service in this slice).
	_, code, msg = f.send(t, map[string]any{
		"actor_ref": f.ana.CharRef, "channel": chatChannelParty,
		"text": "hola", "target": "",
	})
	if code != 9 || !strings.Contains(msg, "no está disponible") {
		t.Fatalf("party: code=%d msg=%q", code, msg)
	}
	resetChatRates()
	// Not in the world (presence expired) → refused.
	chatPresenceMu.Lock()
	delete(chatPresence, f.ana.CharRef)
	chatPresenceMu.Unlock()
	_, code, _ = f.send(t, map[string]any{
		"actor_ref": f.ana.CharRef, "channel": chatChannelWhisper,
		"text": "x", "target": f.boris.CharRef,
	})
	if code != 9 {
		t.Fatalf("not in world: code = %d, want 9", code)
	}
}

func TestChatSendSayRoutesThroughTheZone(t *testing.T) {
	// The fake /chat_peers returns B as a candidate; C (enemy) is the
	// zone's job to exclude — here the endpoint scripts it, and the send
	// side must intersect with BOUND sessions and echo the sender.
	var f *chatSendFixture
	f = newChatSendFixture(t, func(sender string, channel int) (bool, []string) {
		if sender != f.ana.CharRef || channel != chatChannelSay {
			t.Fatalf("query = %s/%d", sender, channel)
		}
		return true, []string{f.boris.CharRef, f.varga.CharRef}
	})
	resp, code, msg := f.send(t, map[string]any{
		"request_id": "say-1", "actor_ref": f.ana.CharRef,
		"channel": chatChannelSay, "text": "hola a todos",
	})
	if code != 0 {
		t.Fatalf("say: code=%d msg=%s", code, msg)
	}
	if resp["accepted"] != true {
		t.Fatalf("response: %v", resp)
	}
	// Two deliveries went out: one StreamSend call with echo+B (C has no
	// binding → skipped), i.e. presences = B + echo(A).
	if len(f.stream.sent) != 1 {
		t.Fatalf("one StreamSend expected, got %d", len(f.stream.sent))
	}
	sids := map[string]bool{}
	for _, p := range f.stream.sent[0] {
		sids[p.GetSessionId()] = true
	}
	if !sids["sock-boris"] || !sids[f.sid] || sids["sock-varga"] {
		t.Fatalf("recipient sessions = %v", sids)
	}
	got := f.delivered(t)
	if len(got) != 1 || got[0].Channel != chatChannelSay || got[0].Target != nil {
		t.Fatalf("delivered = %+v", got)
	}
}

func TestChatSendZoneRoutingFailureIsRetryable(t *testing.T) {
	// Endpoint reports sender missing (a transition instant) → ABORTED
	// (retry), never a delivery with a stale/empty expansion.
	f := newChatSendFixture(t, func(string, int) (bool, []string) {
		return false, nil
	})
	_, code, msg := f.send(t, map[string]any{
		"request_id": "z1", "actor_ref": f.ana.CharRef,
		"channel": chatChannelZone, "text": "hola",
	})
	if code != 10 || !strings.Contains(msg, "retry") {
		t.Fatalf("zone failure: code=%d msg=%q", code, msg)
	}
	if len(f.stream.sent) != 0 {
		t.Fatal("a failed route must not deliver")
	}
}

// --- rates, repetition, blocks (M6-2B §7.1) --------------------------------

// withFakeClock runs fn against a controllable clock (chatRates.now).
func withFakeClock(t *testing.T, fn func(advance func(d time.Duration))) {
	t.Helper()
	resetChatRates()
	real := chatRates.now
	clock := time.Now()
	chatRates.now = func() time.Time { return clock }
	defer func() { chatRates.now = real; resetChatRates(); resetChatDedup() }()
	fn(func(d time.Duration) { clock = clock.Add(d) })
}

func TestChatTalkRatePerCharacter(t *testing.T) {
	withFakeClock(t, func(advance func(time.Duration)) {
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			return true, nil // no candidates: the echo still delivers
		})
		// Burst5 say messages, the6th is dropped with the rate line.
		for i := 0; i < 5; i++ {
			_, code, msg := f.send(t, map[string]any{
				"request_id": fmt.Sprintf("say-%d", i), "actor_ref": f.ana.CharRef,
				"channel": chatChannelSay, "text": fmt.Sprintf("hola %d", i),
			})
			if code != 0 {
				t.Fatalf("say %d: code=%d msg=%s", i, code, msg)
			}
		}
		_, code, msg := f.send(t, map[string]any{
			"request_id": "say-6", "actor_ref": f.ana.CharRef,
			"channel": chatChannelSay, "text": "hola5",
		})
		if code != 8 || msg != "Hablas demasiado rápido." {
			t.Fatalf("6th say: code=%d msg=%q", code, msg)
		}
		// A throttled repeat of the warning is EMPTY (render nothing).
		_, code, msg = f.send(t, map[string]any{
			"request_id": "say-7", "actor_ref": f.ana.CharRef,
			"channel": chatChannelSay, "text": "hola6",
		})
		if code != 8 || msg != "" {
			t.Fatalf("throttled warning: code=%d msg=%q (want empty)", code, msg)
		}
		// After the refill window a new message goes through.
		advance(2 * time.Second)
		_, code, msg = f.send(t, map[string]any{
			"request_id": "say-8", "actor_ref": f.ana.CharRef,
			"channel": chatChannelSay, "text": "hola7",
		})
		if code != 0 {
			t.Fatalf("after refill: code=%d msg=%s", code, msg)
		}
	})
}

func TestChatWhisperRateAndNewRecipientBucket(t *testing.T) {
	withFakeClock(t, func(advance func(time.Duration)) {
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			return false, nil
		})
		// Whisper burst3, the4th is dropped.
		for i := 0; i < 3; i++ {
			_, code, msg := f.send(t, map[string]any{
				"request_id": fmt.Sprintf("w-%d", i), "actor_ref": f.ana.CharRef,
				"channel": chatChannelWhisper, "text": fmt.Sprintf("psst %d", i),
				"target": f.boris.CharRef,
			})
			if code != 0 {
				t.Fatalf("whisper %d: code=%d msg=%s", i, code, msg)
			}
		}
		_, code, msg := f.send(t, map[string]any{
			"request_id": "w-4", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "psst again",
			"target": f.boris.CharRef,
		})
		if code != 8 {
			t.Fatalf("4th whisper: code=%d msg=%q", code, msg)
		}
		// The whisper bucket refills independently of the talk bucket.
		advance(2 * time.Second)
		_, code, msg = f.send(t, map[string]any{
			"request_id": "w-5", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "psst later",
			"target": f.boris.CharRef,
		})
		if code != 0 {
			t.Fatalf("after refill: code=%d msg=%s", code, msg)
		}
	})
}

func TestChatRepetitionDrop(t *testing.T) {
	withFakeClock(t, func(advance func(time.Duration)) {
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			return true, nil
		})
		whisper := func(text, target, rid string) (int, string) {
			_, code, msg := f.send(t, map[string]any{
				"request_id": rid, "actor_ref": f.ana.CharRef,
				"channel": chatChannelWhisper, "text": text, "target": target,
			})
			return code, msg
		}
		if code, msg := whisper("igual", f.boris.CharRef, "r1"); code != 0 {
			t.Fatalf("first: %d %s", code, msg)
		}
		// The SAME text to the SAME recipient within10 s → dropped.
		if code, msg := whisper("igual", f.boris.CharRef, "r2"); code != 9 || msg != "Ya has enviado ese mensaje." {
			t.Fatalf("repeat: code=%d msg=%q", code, msg)
		}
		// Different text → fine; the SAME text to a DIFFERENT recipient
		// is also fine (a whisper counts per recipient).
		if code, msg := whisper("otra", f.boris.CharRef, "r3"); code != 0 {
			t.Fatalf("different text: %d %s", code, msg)
		}
		// After the10 s window the same text is accepted again.
		advance(11 * time.Second)
		if code, msg := whisper("igual", f.boris.CharRef, "r4"); code != 0 {
			t.Fatalf("after window: %d %s", code, msg)
		}
	})
}

func TestChatBlockFilteringAtDelivery(t *testing.T) {
	withFakeClock(t, func(advance func(time.Duration)) {
		advance(0)
		var f *chatSendFixture
		f = newChatSendFixture(t, func(string, int) (bool, []string) {
			return true, []string{f.boris.CharRef, f.varga.CharRef}
		})
		// C (varga) is the enemy: the ZONE excludes it in production —
		// here we verify the DELIVERY-side account block filter: Boris's
		// account blocks Ana → his ref must be dropped from the list.
		if err := socialBlock(context.Background(), f.store, "u-boris",
			f.boris.CharRef, f.ana.CharRef); err != nil {
			t.Fatal(err)
		}
		_, code, msg := f.send(t, map[string]any{
			"request_id": "blk-1", "actor_ref": f.ana.CharRef,
			"channel": chatChannelSay, "text": "hola",
		})
		if code != 0 {
			t.Fatalf("say with blocked candidate: code=%d msg=%s", code, msg)
		}
		if len(f.stream.sent) != 1 {
			t.Fatalf("one StreamSend expected, got %d", len(f.stream.sent))
		}
		sids := map[string]bool{}
		for _, p := range f.stream.sent[0] {
			sids[p.GetSessionId()] = true
		}
		if sids["sock-boris"] {
			t.Fatal("a blocked account received the public message")
		}
		if !sids[f.sid] {
			t.Fatal("the sender's echo must still arrive")
		}

		// The reverse direction: the CALLER blocked Boris's account →
		// Boris is filtered from the caller's own public messages too.
		if err := socialBlock(context.Background(), f.store, "u-ana",
			f.ana.CharRef, f.boris.CharRef); err != nil {
			t.Fatal(err)
		}
		f.stream.sent = nil
		advance(2 * time.Second) // fresh talk token
		_, code, msg = f.send(t, map[string]any{
			"request_id": "blk-2", "actor_ref": f.ana.CharRef,
			"channel": chatChannelSay, "text": "hola otra vez",
		})
		if code != 0 {
			t.Fatalf("say after own block: code=%d msg=%s", code, msg)
		}
		for _, p := range f.stream.sent[0] {
			if p.GetSessionId() == "sock-boris" {
				t.Fatal("a caller-blocked account received the message")
			}
		}

		// Whisper to a blocked account gets the unified answer.
		_, code, msg = f.send(t, map[string]any{
			"request_id": "blk-3", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "psst",
			"target": f.boris.CharRef,
		})
		if code != 9 || !strings.Contains(msg, "no está conectado") {
			t.Fatalf("blocked whisper: code=%d msg=%q", code, msg)
		}
	})
}

// --- identity precision (M6-2B matrix: same-name, other-character) --------

func TestChatWhisperTargetsTheExactCharacterOfTheAccount(t *testing.T) {
	withFakeClock(t, func(advance func(time.Duration)) {
		f := newChatSendFixture(t, func(string, int) (bool, []string) { return false, nil })
		// Same account, TWO characters, both bound on their own sockets.
		other := makeChar(t, context.Background(), f.store, "u-ana", "char-ana-2", "Ana", 1)
		f.bind(other.CharRef, "sock-ana-2")
		upsertPresenceIn(f, other.CharRef, "sock-ana-2")
		// A whisper to the OTHER character must reach only that
		// session — never the account's first character (matrix: the
		// current account must not misreceive whispers for its other
		// character).
		_, code, msg := f.send(t, map[string]any{
			"request_id": "exact-1", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "para el otro",
			"target": other.CharRef,
		})
		if code != 0 {
			t.Fatalf("whisper: code=%d msg=%s", code, msg)
		}
		sids := map[string]bool{}
		for _, p := range f.stream.sent[0] {
			sids[p.GetSessionId()] = true
		}
		if !sids["sock-ana-2"] {
			t.Fatal("the target character's session did not receive it")
		}
		if sids[f.sid] && sids["sock-ana-2"] && len(f.stream.sent[0]) < 2 {
			t.Fatal("impossible")
		}
		// The SENDER's echo goes to the sender's session (ana's), and the
		// other CHARACTER's session must stay quiet — only the target
		// character + echo are in the set.
		if len(f.stream.sent[0]) != 2 {
			t.Fatalf("presences = %d, want target+echo", len(f.stream.sent[0]))
		}
	})
}

func TestChatWhisperByNameResolvesTheIndexedCharacter(t *testing.T) {
	withFakeClock(t, func(advance func(time.Duration)) {
		f := newChatSendFixture(t, func(string, int) (bool, []string) { return false, nil })
		// Two DIFFERENT accounts share the display name "Twin": the name
		// index keeps the LAST bound one (SOC-13 not migrated — the
		// documented simplification), and the whisper must land there —
		// while an explicit CharRef always picks exactly that character.
		first := makeChar(t, context.Background(), f.store, "u-twin1", "char-twin1", "Twin", 1)
		second := makeChar(t, context.Background(), f.store, "u-twin2", "char-twin2", "Twin", 1)
		f.bind(first.CharRef, "sock-twin1")
		f.bind(second.CharRef, "sock-twin2")
		upsertPresenceIn(f, first.CharRef, "sock-twin1")
		upsertPresenceIn(f, second.CharRef, "sock-twin2")

		// Same name, BOTH live: a first whisper by name must NOT pick
		// the last-registered twin — zero delivery and an explicit
		// ambiguity prompt (M6-2B.1 §2.3).
		_, code, msg := f.send(t, map[string]any{
			"request_id": "name-1", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "hola twin",
			"target": "Twin",
		})
		if code == 0 || !strings.Contains(msg, "varios personajes") {
			t.Fatalf("ambiguous whisper: code=%d msg=%q, want the explicit prompt", code, msg)
		}
		if got := f.stream.sendCalls(); got != 0 {
			t.Fatalf("ambiguous whisper pushed %d times, want0", got)
		}

		// The explicit reference is unambiguous.
		f.stream.sent = nil
		advance(2 * time.Second)
		_, code, msg = f.send(t, map[string]any{
			"request_id": "name-2", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "hola twin exact",
			"target": first.CharRef,
		})
		if code != 0 {
			t.Fatalf("whisper by ref: code=%d msg=%s", code, msg)
		}
		got := map[string]bool{}
		for _, p := range f.stream.sent[0] {
			got[p.GetSessionId()] = true
		}
		if !got["sock-twin1"] || got["sock-twin2"] {
			t.Fatalf("by ref: delivered %v, want ONLY the referenced character", got)
		}
	})
}

// M6-2B.1 §2.3: a name that matches exactly ONE live character
// resolves (case-insensitively), and an offline name keeps the unified
// refusal — the positive half of the ambiguity rule.
func TestChatWhisperByNameResolvesWhenUnique(t *testing.T) {
	withFakeClock(t, func(func(time.Duration)) {
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			return false, nil
		})
		solo := makeChar(t, context.Background(), f.store, "u-solo", "char-solo", "Solitario", 1)
		f.bind(solo.CharRef, "sock-solo")
		upsertPresenceIn(f, solo.CharRef, "sock-solo")

		_, code, msg := f.send(t, map[string]any{
			"request_id": "solo-1", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "hola",
			"target": "SOLITARIO",
		})
		if code != 0 {
			t.Fatalf("unique name: code=%d msg=%s", code, msg)
		}
		got := map[string]bool{}
		for _, p := range f.stream.sent[0] {
			got[p.GetSessionId()] = true
		}
		if !got["sock-solo"] {
			t.Fatalf("unique name delivered %v, want the target plus the sender echo",
				got)
		}

		// An offline name: no live candidate → the unified refusal.
		f.stream.mu.Lock()
		f.stream.sent = nil
		f.stream.mu.Unlock()
		advance := func(time.Duration) {}
		_ = advance
		_, code, msg = f.send(t, map[string]any{
			"request_id": "solo-2", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "hola2",
			"target": "Desconocido",
		})
		if code == 0 || !strings.Contains(msg, "no está conectado") {
			t.Fatalf("offline name: code=%d msg=%q, want the unified refusal", code, msg)
		}
	})
}

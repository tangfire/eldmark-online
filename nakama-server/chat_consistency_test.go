package main

// M6-2B.1 §1 — the four isolated reproductions as PERMANENT tests.
// Each one fails against the M6-2B baseline (the "old result" column of
// M6-2B1-CHAT-CONSISTENCY.md §1) and passes after the fix:
//
//  1. concurrent same-request_id retries double-send (two accepted
//     results, two message ids, two StreamSends — and a retry paused in
//     queryChatPeers gets wrongly judged as repetition);
//  2. a stale roster report from the previous zone steals the character
//     back, and a stale EMPTY roster deletes the new zone's record;
//  3. a whisper reaches a character that left the world while keeping
//     the chat socket;
//  4. the public-channel link filter never runs in the real RPC.
//
// Coordination is channel-based (no sleeps): the enter hook fires for
// EVERY chat_send call (so it exists before and after the fix), the
// stream hook blocks the FIRST delivery only, and the peers handler can
// pause individual queries. The second request is released only after it
// has entered — waiting for its RETURN would deadlock the fixed
// implementation (M6-2B1 §1).

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// presenceTestSeq feeds the helper roster sequences (the instance
// gate rejects duplicates, so every helper call must advance).
var presenceTestSeq atomic.Int64

// enterCounter installs a deterministic "chat_send has entered" signal.
// It returns a channel that receives once per call.
func enterCounter(t *testing.T) chan struct{} {
	t.Helper()
	ch := make(chan struct{}, 16)
	prev := chatSendEnterHook
	chatSendEnterHook = func() {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	t.Cleanup(func() { chatSendEnterHook = prev })
	return ch
}

// windowCounter installs the "inside the serialized section" signal:
// every call that passed the request_id check fires it (the baseline's
// racing retry, and the fixed implementation's owner AND waiter).
func windowCounter(t *testing.T) chan struct{} {
	t.Helper()
	ch := make(chan struct{}, 16)
	prev := chatSendWindowHook
	chatSendWindowHook = func() {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	t.Cleanup(func() { chatSendWindowHook = prev })
	return ch
}

// --- problem1: concurrent same-request_id ------------------------------------

func TestChatSendConcurrentSameRequestIDDeliversOnce(t *testing.T) {
	withFakeClock(t, func(func(time.Duration)) {
		entered := enterCounter(t)
		window := windowCounter(t)
		sendEntered := make(chan struct{})
		release := make(chan struct{})
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			return true, nil // say: echo only
		})
		var once sync.Once
		f.stream.onSend = func(call int) {
			if call == 1 {
				once.Do(func() {
					close(sendEntered)
					<-release
				})
			}
		}

		payload := map[string]any{
			"request_id": "dup-1", "actor_ref": f.ana.CharRef,
			"channel": chatChannelSay, "text": "hola a todos", "target": "",
		}
		results := make([]map[string]any, 2)
		codes := make([]int, 2)
		msgs := make([]string, 2)
		var wg sync.WaitGroup
		run := func(i int) {
			defer wg.Done()
			results[i], codes[i], msgs[i] = f.send(t, payload)
		}

		wg.Add(1)
		go run(0)
		<-entered     // call1 has entered
		<-window      // call1 passed the request_id check
		<-sendEntered // ...and is blocked inside StreamSend
		wg.Add(1)
		go run(1) // the retry, while call1 is inside delivery
		<-window  // call2 is past the request_id check (racing or waiting)
		close(release)
		wg.Wait()

		if codes[0] != 0 {
			t.Fatalf("first call: code=%d msg=%s", codes[0], msgs[0])
		}
		if codes[1] != 0 {
			t.Fatalf("retry: code=%d msg=%s (want the first result reused)", codes[1], msgs[1])
		}
		id0, _ := results[0]["message_id"].(string)
		id1, _ := results[1]["message_id"].(string)
		if id0 == "" || id0 != id1 {
			t.Fatalf("message ids differ: %q vs %q (want the same delivery)", id0, id1)
		}
		if got := f.stream.sendCalls(); got != 1 {
			t.Fatalf("StreamSend called %d times, want exactly1", got)
		}
		// The token is spent ONCE for the shared intent.
		if tok := chatRates.forCharacter(f.ana.CharRef).talk.tok; tok != 4 {
			t.Fatalf("talk tokens after one intent = %v, want4 (one spend)", tok)
		}
	})
}

func TestChatSendRetryDuringZoneQueryReusesFirstResult(t *testing.T) {
	withFakeClock(t, func(func(time.Duration)) {
		entered := enterCounter(t)
		query1Entered := make(chan struct{})
		query2Entered := make(chan struct{})
		release1 := make(chan struct{})
		release2 := make(chan struct{})
		var queries int32
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			n := atomic.AddInt32(&queries, 1)
			switch n {
			case 1:
				close(query1Entered)
				<-release1
			case 2:
				close(query2Entered)
				<-release2
			}
			return true, nil
		})

		payload := map[string]any{
			"request_id": "dup-2", "actor_ref": f.ana.CharRef,
			"channel": chatChannelSay, "text": "hola otra vez", "target": "",
		}
		results := make([]map[string]any, 2)
		codes := make([]int, 2)
		msgs := make([]string, 2)
		done1 := make(chan struct{})
		var wg sync.WaitGroup
		run := func(i int) {
			defer wg.Done()
			results[i], codes[i], msgs[i] = f.send(t, payload)
			if i == 0 {
				close(done1)
			}
		}

		wg.Add(1)
		go run(0)
		<-query1Entered // call1 is paused inside queryChatPeers
		wg.Add(1)
		go run(1)
		<-entered // call2 has entered
		close(release1)
		<-done1 // the first attempt finished (its result is stored)
		// Only NOW let a second query proceed: in the old implementation
		// call2 reaches isRepeat after call1 stored the text and dies
		// with "Ya has enviado ese mensaje."; the fixed implementation
		// never reaches the query (it waited on call1's result).
		close(release2)
		wg.Wait()

		if codes[0] != 0 {
			t.Fatalf("first call: code=%d msg=%s", codes[0], msgs[0])
		}
		if codes[1] != 0 {
			t.Fatalf("retry: code=%d msg=%s (want reuse, not a repetition drop)", codes[1], msgs[1])
		}
		id0, _ := results[0]["message_id"].(string)
		id1, _ := results[1]["message_id"].(string)
		if id0 == "" || id0 != id1 {
			t.Fatalf("message ids differ: %q vs %q", id0, id1)
		}
		if got := f.stream.sendCalls(); got != 1 {
			t.Fatalf("StreamSend called %d times, want exactly1", got)
		}
	})
}

// --- problem2: stale roster reports ------------------------------------------

func TestChatPresenceLateReportFromOldZoneCannotStealBack(t *testing.T) {
	resetChatPresence(t)
	now := time.Now().Unix()

	// Zone A's roster carries the character (gen1 seq1).
	upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{"cr_P"}, now-1, 1, 1)
	if rec := chatPresenceOf("cr_P"); rec == nil || rec.ZoneID != "vado_gris_a" {
		t.Fatalf("seed: %+v", rec)
	}
	// Zone B has taken the character over (join_zone issued B's ticket
	// — the authorization — then B's roster claims him, gen1 seq1).
	markChatCharAuth("cr_P", "vado_gris_b")
	upsertChatPresence("vado_gris_b", "127.0.0.1:24703", []string{"cr_P"}, now, 1, 1)
	if rec := chatPresenceOf("cr_P"); rec == nil || rec.ZoneID != "vado_gris_b" {
		t.Fatalf("takeover: %+v", rec)
	}
	// Zone A's STALE report built at the same second arrives late and
	// still contains the character: the committed new zone must stick
	// (A's own sequence advances, but the takeover needs B's
	// authorization — A no longer holds it).
	upsertChatPresence("vado_gris_a", "127.0.0.1:24701", []string{"cr_P"}, now, 1, 2)
	rec := chatPresenceOf("cr_P")
	if rec == nil || rec.ZoneID != "vado_gris_b" {
		t.Fatalf("late report from the old zone stole the record back: %+v", rec)
	}
}

func TestChatPresenceStaleEmptyRosterCannotDelete(t *testing.T) {
	resetChatPresence(t)
	now := time.Now().Unix()

	// Zone B's fresh roster carries the character (gen1 seq2 — the
	// report AFTER the empty one in send order).
	upsertChatPresence("vado_gris_b", "127.0.0.1:24703", []string{"cr_P"}, now+1, 1, 2)
	if rec := chatPresenceOf("cr_P"); rec == nil || rec.ZoneID != "vado_gris_b" {
		t.Fatalf("seed: %+v", rec)
	}
	// Zone B's OLD empty roster (sent first, seq1) arrives OUT OF
	// ORDER: rejected as a whole — it must neither delete, add nor
	// renew anything.
	stale := upsertChatPresence("vado_gris_b", "127.0.0.1:24703", []string{}, now-2, 1, 1)
	if stale {
		t.Fatal("stale out-of-order empty roster must be rejected")
	}
	rec := chatPresenceOf("cr_P")
	if rec == nil || rec.ZoneID != "vado_gris_b" {
		t.Fatalf("stale empty roster deleted the fresh record: %+v", rec)
	}
}

// --- problem3: whisper to a departed world with a live socket ----------------

func TestChatWhisperRefusedWhenTargetLeftTheWorld(t *testing.T) {
	withFakeClock(t, func(func(time.Duration)) {
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			return true, nil
		})
		// Boris is in-world (the fixture seeded him) and his socket
		// stays bound for the whole test.
		if chatPresenceOf(f.boris.CharRef) == nil {
			t.Fatal("seed: Boris not in world")
		}
		// His zone's NEXT roster (a NEWER sequence) no longer carries
		// him: he left the world; the chat socket is still connected.
		leave := upsertChatPresence("vado_gris_a", f.zoneAddr,
			[]string{f.ana.CharRef}, time.Now().Unix(), 1, 2)
		if !leave {
			t.Fatal("the legitimate leave roster must be applied")
		}
		if chatPresenceOf(f.boris.CharRef) != nil {
			t.Fatal("seed: Boris should be out of world")
		}

		_, code, msg := f.send(t, map[string]any{
			"request_id": "w-left", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "hola boris",
			"target": f.boris.CharRef,
		})
		if code == 0 || !strings.Contains(msg, "no está conectado") {
			t.Fatalf("whisper to a departed target: code=%d msg=%q, want the unified refusal", code, msg)
		}
		if got := f.stream.sendCalls(); got != 0 {
			t.Fatalf("body pushed %d times to a target outside the world, want0", got)
		}
	})
}

// --- problem4: the public-channel link filter in the real RPC ----------------

func TestChatSendPublicChannelsRefuseLinks(t *testing.T) {
	withFakeClock(t, func(func(time.Duration)) {
		var f *chatSendFixture
		f = newChatSendFixture(t, func(string, int) (bool, []string) {
			return true, []string{f.boris.CharRef}
		})
		const link = "mira https://example.org ahora"

		for _, ch := range []int{chatChannelSay, chatChannelZone} {
			_, code, msg := f.send(t, map[string]any{
				"request_id": fmtID(ch), "actor_ref": f.ana.CharRef,
				"channel": ch, "text": link, "target": "",
			})
			if code == 0 || strings.TrimSpace(msg) == "" {
				t.Fatalf("channel %d accepted a link: code=%d msg=%q", ch, code, msg)
			}
			if got := f.stream.sendCalls(); got != 0 {
				t.Fatalf("channel %d pushed a link %d times (sender or receivers must see nothing)", ch, got)
			}
		}

		// Positive control: the same text in a WHISPER is allowed
		// (original rules — SOC-27 only covers public channels).
		_, code, msg := f.send(t, map[string]any{
			"request_id": "link-w", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": link,
			"target": f.boris.CharRef,
		})
		if code != 0 {
			t.Fatalf("whisper with a link refused: code=%d msg=%s", code, msg)
		}
		if got := f.stream.sendCalls(); got != 1 {
			t.Fatalf("whisper deliveries = %d, want1 (positive control)", got)
		}
	})
}

func fmtID(ch int) string { return "link-" + string(rune('0'+ch)) }

// --- concurrency extras (§3: different ids, bidirectional whispers) -----------

func TestChatSendDifferentCharactersConcurrent(t *testing.T) {
	withFakeClock(t, func(func(time.Duration)) {
		entered := enterCounter(t)
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			return true, nil
		})
		// Boris needs his own context (uid+socket) to send as himself.
		borisPresence := upsertPresenceIn(f, f.boris.CharRef, "sock-boris")

		payloadA := map[string]any{
			"request_id": "par-a", "actor_ref": f.ana.CharRef,
			"channel": chatChannelSay, "text": "desde ana", "target": "",
		}
		payloadB := map[string]any{
			"request_id": "par-b", "actor_ref": f.boris.CharRef,
			"channel": chatChannelSay, "text": "desde boris", "target": "",
		}
		codes := make([]int, 2)
		msgs := make([]string, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, codes[0], msgs[0] = f.sendAs(t, "u-boris", "sock-boris", payloadB)
		}()
		go func() {
			defer wg.Done()
			_, codes[1], msgs[1] = f.send(t, payloadA)
		}()
		<-entered
		<-entered
		wg.Wait()
		_ = borisPresence
		for i := range codes {
			if codes[i] != 0 {
				t.Fatalf("parallel send %d: code=%d msg=%s", i, codes[i], msgs[i])
			}
		}
		if got := f.stream.sendCalls(); got != 2 {
			t.Fatalf("StreamSend = %d, want2 (distinct intents)", got)
		}
	})
}

// TestChatWhispersBidirectionalHighConcurrency is the -race workhorse:
// both directions hammer the shared rate/recent/interlocutor state
// (chatTalkState) plus the registry and the dedup map. Delivery count
// is not asserted (the rate limiter legitimately drops most of them) —
// the invariant is: every ACCEPTED send produced exactly one push, and
// no response is a non-chat error.
func TestChatWhispersBidirectionalHighConcurrency(t *testing.T) {
	withFakeClock(t, func(func(time.Duration)) {
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			return true, nil
		})
		upsertPresenceIn(f, f.boris.CharRef, "sock-boris")

		const perSide = 12
		var wg sync.WaitGroup
		accepted := int64(0)
		onePushEach := int64(0)
		launch := func(actorUID, actorSID string, actorRef string, otherRef string, prefix string) {
			for i := 0; i < perSide; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					resp, code, _ := f.sendAs(t, actorUID, actorSID, map[string]any{
						"request_id": fmt.Sprintf("%s-%d", prefix, i),
						"actor_ref":  actorRef,
						"channel":    chatChannelWhisper,
						"text":       fmt.Sprintf("%s-%d", prefix, i),
						"target":     otherRef,
					})
					if code == 0 {
						atomic.AddInt64(&accepted, 1)
						if _, ok := resp["message_id"].(string); ok {
							atomic.AddInt64(&onePushEach, 1)
						}
					}
				}(i)
			}
		}
		launch("u-ana", "sock-ana", f.ana.CharRef, f.boris.CharRef, "a2b")
		launch("u-boris", "sock-boris", f.boris.CharRef, f.ana.CharRef, "b2a")
		wg.Wait()

		if got := atomic.LoadInt64(&onePushEach); got != atomic.LoadInt64(&accepted) {
			t.Fatalf("accepted=%d but %d carried a message_id", accepted, got)
		}
		// Every accepted intent pushed exactly once: pushes == accepted.
		if got := int64(f.stream.sendCalls()); got != atomic.LoadInt64(&accepted) {
			t.Fatalf("pushes=%d, accepted=%d (a double-delivery or a lost one)", got, accepted)
		}
	})
}

// upsertPresenceIn seeds a character's in-world record in the fixture's
// zone WITH the fixture's routable query address (the socket binding
// already exists via f.bind).
func upsertPresenceIn(f *chatSendFixture, ref, sid string) bool {
	_ = sid
	// The zone's FULL roster: a report replaces the whole list,
	// so adding one character must not delete the others (the
	// upsert drops everything not listed).
	chatPresenceMu.RLock()
	roster := make([]string, 0, len(chatPresence)+1)
	has := false
	for r, rec := range chatPresence {
		if rec.ZoneID == "vado_gris_a" {
			roster = append(roster, r)
			if r == ref {
				has = true
			}
		}
	}
	chatPresenceMu.RUnlock()
	if !has {
		roster = append(roster, ref)
	}
	// A globally increasing sequence: the instance gate requires
	// every report to advance past the fixture's explicit claims.
	upsertChatPresence("vado_gris_a", f.zoneAddr, roster, time.Now().Unix(),
		1, uint64(100+presenceTestSeq.Add(1)))
	return chatPresenceOf(ref) != nil
}

// TestChatPruneRacesConcurrentSends is the -race partner of M6-2B.1
// §2.1: the rate-state pruner runs WHILE both directions hammer the
// same two characters (registry → state lock order; no state method
// ever takes the registry lock). Delivery counts are not asserted —
// the frozen clock legitimately rate-limits most sends — the point is
// that pruning concurrent with sends and with the cross-character
// touchInterlocutor writes is memory-safe, and the storm leaves a
// well-formed state behind.
func TestChatPruneRacesConcurrentSends(t *testing.T) {
	withFakeClock(t, func(func(time.Duration)) {
		f := newChatSendFixture(t, func(string, int) (bool, []string) {
			return false, nil
		})
		upsertPresenceIn(f, f.boris.CharRef, "sock-boris")

		stop := make(chan struct{})
		var pruner sync.WaitGroup
		pruner.Add(1)
		go func() {
			defer pruner.Done()
			for {
				select {
				case <-stop:
					return
				default:
					chatPruneRates()
				}
			}
		}()

		perSide := 20
		var senders sync.WaitGroup
		launch := func(uid, sid, actor, other, prefix string) {
			for i := 0; i < perSide; i++ {
				senders.Add(1)
				go func(i int) {
					defer senders.Done()
					_, _, _ = f.sendAs(t, uid, sid, map[string]any{
						"request_id": fmt.Sprintf("%s-%d", prefix, i),
						"actor_ref":  actor,
						"channel":    chatChannelWhisper,
						"text":       fmt.Sprintf("%s-%d", prefix, i),
						"target":     other,
					})
				}(i)
			}
		}
		launch("u-ana", "sock-ana", f.ana.CharRef, f.boris.CharRef, "p-a")
		launch("u-boris", "sock-boris", f.boris.CharRef, f.ana.CharRef, "p-b")
		senders.Wait()
		close(stop)
		pruner.Wait()

		// The storm left a coherent registry: a fresh send still gets a
		// well-formed answer (success or a rate rejection — never a
		// panic or a malformed response).
		_, code, msg := f.send(t, map[string]any{
			"request_id": "after-storm", "actor_ref": f.ana.CharRef,
			"channel": chatChannelWhisper, "text": "still here",
			"target": f.boris.CharRef,
		})
		if code != 0 && code != 8 {
			t.Fatalf("post-storm send: code=%d msg=%s (want0 or the rate code8)", code, msg)
		}
	})
}

// TestChatSendRecipientScaling is the M6-2B.1 §2.3 measurement: a say
// with1 /16 /64 candidates must cost ONE block-read batch and at most
// TWO binding-list scans (the pre-query admission check + the single
// post-query index), exactly one push; the elapsed time is logged for
// the record. The60 Hz zone tick is not involved — the zone side only
// serves /chat_peers from its atomic snapshot.
func TestChatSendRecipientScaling(t *testing.T) {
	withFakeClock(t, func(func(time.Duration)) {
		for _, n := range []int{1, 16, 64} {
			var peerRefs []string
			f := newChatSendFixture(t, func(string, int) (bool, []string) {
				return true, peerRefs // the closure reads it at call time
			})
			refs := make([]string, 0, n)
			for i := 0; i < n; i++ {
				c := makeChar(t, context.Background(), f.store,
					fmt.Sprintf("u-cand-%d", i), fmt.Sprintf("char-cand-%d", i),
					fmt.Sprintf("Candidato%d", i), 1)
				f.bind(c.CharRef, fmt.Sprintf("sock-cand-%d", i))
				refs = append(refs, c.CharRef)
			}
			peerRefs = refs
			// every candidate must be in-world too (presence ∩ binding)
			for _, r := range refs {
				upsertPresenceIn(f, r, "sock-x")
			}
			f.store.socialReads = 0
			f.stream.lists = 0
			start := time.Now()
			_, code, msg := f.send(t, map[string]any{
				"request_id": fmt.Sprintf("scale-%d", n), "actor_ref": f.ana.CharRef,
				"channel": chatChannelSay, "text": fmt.Sprintf("para %d", n), "target": "",
			})
			elapsed := time.Since(start)
			if code != 0 {
				t.Fatalf("n=%d send: code=%d msg=%s", n, code, msg)
			}
			lists := f.stream.listCalls()
			reads := int(f.store.socialReads)
			pushes := f.stream.sendCalls()
			t.Logf("candidates=%d block_reads=%d binding_lists=%d pushes=%d elapsed=%s",
				n, reads, lists, pushes, elapsed)
			if reads != 1 {
				t.Fatalf("n=%d: %d block reads, want ONE batch", n, reads)
			}
			if lists > 2 {
				t.Fatalf("n=%d: %d binding-list scans, want at most2", n, lists)
			}
			if pushes != 1 {
				t.Fatalf("n=%d: %d pushes, want1", n, pushes)
			}
		}
	})
}
